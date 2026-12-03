package pcscf

import (
	"context"
	"crypto/rand"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/tracing"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/transaction"
	"go.opentelemetry.io/otel/trace"
)

type RegistrationStore interface {
	SavePCSCFRegistration(context.Context, db.PCSCFRegistration) (db.PCSCFRegistration, error)
	DeletePCSCFRegistration(context.Context, int64) error
	ListPCSCFRegistrations(context.Context) ([]db.PCSCFRegistration, error)
	SavePCSCFSubscription(context.Context, db.PCSCFSubscription) (db.PCSCFSubscription, error)
	DeletePCSCFSubscription(context.Context, string) error
	ListPCSCFSubscriptions(context.Context) ([]db.PCSCFSubscription, error)
	SavePCSCFDialog(context.Context, db.PCSCFDialog) (db.PCSCFDialog, error)
	DeletePCSCFDialog(context.Context, int64) error
	ListPCSCFDialogs(context.Context) ([]db.PCSCFDialog, error)
}

// RFC 5626 section 4.2
// TS 24.229 clause 5.1.6.2
type flowID struct {
	instance  string
	regID     int64
	emergency bool
}

func (f flowID) outbound() bool {
	return f.regID != 0
}

func flowIDOf(r *db.PCSCFRegistration) flowID {
	return flowID{r.Instance, r.RegID, r.Emergency}
}

// TS 24.229 clause 5.2.2.1
// TS 33.203 clause 6.1
type regKey struct {
	impi string
	ue   netip.Addr
	flow flowID
}

func (rs *registrations) cause(k regKey) trace.SpanContext {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	return rs.causes[k]
}

func regKeyOf(r *db.PCSCFRegistration) regKey {
	return regKey{r.IMPI, r.UEAddress.Addr().Unmap(), flowIDOf(r)}
}

type flow struct {
	impi      string
	id        flowID
	transport sip.Transport
	protected bool
	ue        netip.AddrPort
	local     netip.Addr
}

type retired struct {
	f       flow
	token   string
	expires time.Time
}

const pendingToken = DefaultAwaitAuth

type registrations struct {
	ctx      context.Context
	store    RegistrationStore
	log      *slog.Logger
	clock    Clock
	grace    time.Duration
	detached tracing.Detached

	expired func(context.Context, db.PCSCFRegistration)
	dropped func(context.Context, string)

	lost atomic.Int64

	mu       sync.Mutex
	closed   bool
	byKey    map[regKey]*db.PCSCFRegistration
	byToken  map[string]*db.PCSCFRegistration
	bySource map[netip.AddrPort]map[*db.PCSCFRegistration]struct{}
	byIMPI   map[string]map[*db.PCSCFRegistration]struct{}
	timers   map[regKey]transaction.Timer
	causes   map[regKey]trace.SpanContext
	retired  map[string]retired
	pending  map[regKey]retired
	lent     map[string]flow
}

func newRegistrations(ctx context.Context, store RegistrationStore, clock Clock, grace time.Duration, logger *slog.Logger,
	detached tracing.Detached,
) *registrations {
	return &registrations{
		ctx:      ctx,
		store:    store,
		log:      logger,
		clock:    clock,
		grace:    grace,
		detached: detached,
		byKey:    make(map[regKey]*db.PCSCFRegistration),
		byToken:  make(map[string]*db.PCSCFRegistration),
		bySource: make(map[netip.AddrPort]map[*db.PCSCFRegistration]struct{}),
		byIMPI:   make(map[string]map[*db.PCSCFRegistration]struct{}),
		timers:   make(map[regKey]transaction.Timer),
		causes:   make(map[regKey]trace.SpanContext),
		retired:  make(map[string]retired),
		pending:  make(map[regKey]retired),
		lent:     make(map[string]flow),
	}
}

// TS 24.229 clause 5.2.6.4.1
func (rs *registrations) restore(ctx context.Context, usable func(*db.PCSCFRegistration) bool,
) (expired, lost []db.PCSCFRegistration, err error) {
	if rs.store == nil {
		return nil, nil, nil
	}

	regs, err := rs.store.ListPCSCFRegistrations(ctx)
	if err != nil {
		return nil, nil, err
	}

	rs.mu.Lock()
	defer rs.mu.Unlock()

	now := rs.clock.Now()

	for _, r := range regs {
		switch {
		case !r.ExpiresAt.After(now):
			expired = append(expired, r)
		case usable != nil && !usable(&r):
			lost = append(lost, r)
		default:
			rs.add(&r)
			continue
		}

		if err := rs.store.DeletePCSCFRegistration(ctx, r.ID); err != nil {
			return nil, nil, err
		}
	}

	return expired, lost, nil
}

func clone(r *db.PCSCFRegistration) db.PCSCFRegistration {
	c := *r
	c.Contacts = slices.Clone(r.Contacts)
	c.AssociatedURIs = slices.Clone(r.AssociatedURIs)
	c.ServiceRoute = slices.Clone(r.ServiceRoute)

	if r.Sets != nil {
		c.Sets = make(map[string][]string, len(r.Sets))
		for k, v := range r.Sets {
			c.Sets[k] = slices.Clone(v)
		}
	}

	return c
}

func (rs *registrations) add(r *db.PCSCFRegistration) {
	k := regKeyOf(r)

	var was bool
	if old, ok := rs.byKey[k]; ok {
		was = old.SignallingLost
		rs.unindex(old)
	}

	rs.countLost(was, r.SignallingLost)
	rs.index(r)

	delete(rs.pending, k)
	rs.byKey[k] = r
	rs.byToken[r.FlowToken] = r
	delete(rs.retired, r.FlowToken)
	rs.armLocked(k, r.ExpiresAt)
}

func (rs *registrations) index(r *db.PCSCFRegistration) {
	byIMPI, ok := rs.byIMPI[r.IMPI]
	if !ok {
		byIMPI = make(map[*db.PCSCFRegistration]struct{})
		rs.byIMPI[r.IMPI] = byIMPI
	}

	byIMPI[r] = struct{}{}

	if r.Protected {
		return
	}

	m, ok := rs.bySource[r.UEAddress]
	if !ok {
		m = make(map[*db.PCSCFRegistration]struct{})
		rs.bySource[r.UEAddress] = m
	}

	m[r] = struct{}{}
}

func (rs *registrations) unindex(r *db.PCSCFRegistration) {
	delete(rs.byIMPI[r.IMPI], r)

	if len(rs.byIMPI[r.IMPI]) == 0 {
		delete(rs.byIMPI, r.IMPI)
	}

	m := rs.bySource[r.UEAddress]
	delete(m, r)

	if len(m) == 0 {
		delete(rs.bySource, r.UEAddress)
	}
}

func (rs *registrations) countLost(was, is bool) {
	switch {
	case is && !was:
		rs.lost.Add(1)
	case was && !is:
		rs.lost.Add(-1)
	}
}

func (rs *registrations) armLocked(k regKey, at time.Time) {
	if t, ok := rs.timers[k]; ok {
		t.Stop()
	}

	if rs.closed {
		return
	}

	rs.timers[k] = rs.clock.AfterFunc(at.Sub(rs.clock.Now()), func() { rs.expire(k) })
}

func (rs *registrations) expire(k regKey) {
	rs.mu.Lock()

	r, ok := rs.byKey[k]
	if rs.closed || !ok {
		rs.mu.Unlock()
		return
	}

	if r.ExpiresAt.After(rs.clock.Now()) {
		rs.armLocked(k, r.ExpiresAt)
		rs.mu.Unlock()

		return
	}

	ctx, span := rs.detached.Start(rs.ctx, "registration expiry", rs.causes[k])
	defer span.End()

	old, _ := rs.removeLocked(ctx, k)
	rs.mu.Unlock()

	rs.log.DebugContext(ctx, "registration expired", slog.String("impi", k.impi), slog.String("ue", k.ue.String()))

	if rs.expired != nil {
		rs.expired(ctx, old)
	}
}

func (rs *registrations) all() []db.PCSCFRegistration {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	out := make([]db.PCSCFRegistration, 0, len(rs.byKey))
	for _, r := range rs.byKey {
		out = append(out, *r)
	}

	return out
}

func (rs *registrations) close() {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	rs.closed = true

	for k, t := range rs.timers {
		t.Stop()
		delete(rs.timers, k)
	}
}

// TS 24.229 clause 5.2.2.1
func (rs *registrations) token(k regKey) string {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	if r, ok := rs.byKey[k]; ok {
		return r.FlowToken
	}

	now := rs.clock.Now()

	for pk, p := range rs.pending {
		if !p.expires.After(now) {
			delete(rs.pending, pk)
		}
	}

	if p, ok := rs.pending[k]; ok {
		return p.token
	}

	token := strings.ToLower(rand.Text())
	rs.pending[k] = retired{token: token, expires: now.Add(pendingToken)}

	return token
}

func (rs *registrations) save(ctx context.Context, r db.PCSCFRegistration) {
	r = clone(&r)
	r.UEAddress = netip.AddrPortFrom(r.UEAddress.Addr().Unmap(), r.UEAddress.Port())

	rs.mu.Lock()
	defer rs.mu.Unlock()

	if old, ok := rs.byKey[regKeyOf(&r)]; ok {
		r.ID = old.ID
		r.Policy, r.SignallingLost = old.Policy, old.SignallingLost

		if old.FlowToken != r.FlowToken {
			delete(rs.byToken, old.FlowToken)
		}
	} else {
		r.Policy, r.SignallingLost = db.PolicySession{}, false
	}

	if rs.store != nil {
		sctx, cancel := storeContext(rs.ctx, ctx)
		saved, err := rs.store.SavePCSCFRegistration(sctx, r)

		cancel()

		if err != nil {
			rs.log.ErrorContext(ctx, "saving the registration failed", slog.String("impi", r.IMPI), slog.Any("error", err))
		} else {
			r = saved
		}
	}

	rs.causes[regKeyOf(&r)] = trace.SpanContextFromContext(ctx)
	rs.add(&r)
}

func (rs *registrations) remove(ctx context.Context, k regKey) (db.PCSCFRegistration, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	return rs.removeLocked(ctx, k)
}

func (rs *registrations) removeLocked(ctx context.Context, k regKey) (db.PCSCFRegistration, bool) {
	r, ok := rs.byKey[k]
	if !ok {
		return db.PCSCFRegistration{}, false
	}

	delete(rs.byKey, k)
	delete(rs.byToken, r.FlowToken)
	rs.unindex(r)
	rs.countLost(r.SignallingLost, false)

	if t, ok := rs.timers[k]; ok {
		t.Stop()
		delete(rs.timers, k)
	}

	delete(rs.causes, k)

	rs.retired[r.FlowToken] = retired{f: flowOf(r), expires: rs.clock.Now().Add(rs.grace)}

	if rs.dropped != nil {
		rs.dropped(ctx, r.FlowToken)
	}

	if rs.store != nil && r.ID != 0 {
		sctx, cancel := storeContext(rs.ctx, ctx)
		if err := rs.store.DeletePCSCFRegistration(sctx, r.ID); err != nil {
			rs.log.ErrorContext(ctx, "deleting the registration failed", slog.String("impi", r.IMPI), slog.Any("error", err))
		}

		cancel()
	}

	return clone(r), true
}

func (rs *registrations) update(ctx context.Context, impi string, f func(r *db.PCSCFRegistration) bool) []db.PCSCFRegistration {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	var removed []db.PCSCFRegistration

	for _, r := range slices.Collect(maps.Keys(rs.byIMPI[impi])) {
		k := regKeyOf(r)
		c := clone(r)

		if !f(&c) {
			if old, ok := rs.removeLocked(ctx, k); ok {
				removed = append(removed, old)
			}

			continue
		}

		if !c.ExpiresAt.Equal(r.ExpiresAt) {
			rs.causes[k] = trace.SpanContextFromContext(ctx)
			rs.armLocked(k, c.ExpiresAt)
		}

		rs.countLost(r.SignallingLost, c.SignallingLost)
		rs.unindex(r)
		*r = c
		rs.index(r)
		rs.storeLocked(ctx, r)
	}

	return removed
}

func (rs *registrations) edit(ctx context.Context, k regKey, f func(r *db.PCSCFRegistration) bool) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	r, ok := rs.byKey[k]
	if !ok {
		return false
	}

	was := r.SignallingLost

	if !f(r) {
		return false
	}

	rs.countLost(was, r.SignallingLost)
	rs.storeLocked(ctx, r)

	return true
}

func (rs *registrations) restoreSignalling(ctx context.Context, k regKey) bool {
	if rs.lost.Load() == 0 {
		return false
	}

	return rs.edit(ctx, k, func(r *db.PCSCFRegistration) bool {
		if !r.SignallingLost {
			return false
		}

		r.SignallingLost = false

		return true
	})
}

func (rs *registrations) storeLocked(ctx context.Context, r *db.PCSCFRegistration) {
	if rs.store == nil {
		return
	}

	sctx, cancel := storeContext(rs.ctx, ctx)
	defer cancel()

	if _, err := rs.store.SavePCSCFRegistration(sctx, *r); err != nil {
		rs.log.ErrorContext(ctx, "saving the registration failed", slog.String("impi", r.IMPI), slog.Any("error", err))
	}
}

func (rs *registrations) get(k regKey) (db.PCSCFRegistration, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	r, ok := rs.byKey[k]
	if !ok || !r.ExpiresAt.After(rs.clock.Now()) {
		return db.PCSCFRegistration{}, false
	}

	return clone(r), true
}

func (rs *registrations) signallingLost(token string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	r, ok := rs.byToken[token]

	return ok && r.SignallingLost
}

func (rs *registrations) withoutPolicy(k regKey) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	r, ok := rs.byKey[k]

	return ok && r.Policy.ID == ""
}

func (rs *registrations) fromSource(src netip.AddrPort) (db.PCSCFRegistration, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	if r := rs.fromSourceLocked(src); r != nil {
		return clone(r), true
	}

	return db.PCSCFRegistration{}, false
}

func (rs *registrations) sourceKey(src netip.AddrPort) (regKey, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	if r := rs.fromSourceLocked(src); r != nil {
		return regKeyOf(r), true
	}

	return regKey{}, false
}

func (rs *registrations) fromSourceLocked(src netip.AddrPort) *db.PCSCFRegistration {
	src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
	now := rs.clock.Now()

	for r := range rs.bySource[src] {
		if r.ExpiresAt.After(now) {
			return r
		}
	}

	return nil
}

// TS 24.229 clause 5.2.10.1
func (rs *registrations) forIMPI(impi string) (db.PCSCFRegistration, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	var best *db.PCSCFRegistration

	for r := range rs.byIMPI[impi] {
		if !r.Emergency && r.ExpiresAt.After(rs.clock.Now()) && (best == nil || r.ExpiresAt.After(best.ExpiresAt)) {
			best = r
		}
	}

	if best == nil {
		return db.PCSCFRegistration{}, false
	}

	return clone(best), true
}

func (rs *registrations) flow(token string) (flow, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	if f, ok := rs.lent[token]; ok {
		return f, true
	}

	if r, ok := rs.byToken[token]; ok && r.ExpiresAt.Add(rs.grace).After(rs.clock.Now()) {
		return flowOf(r), true
	}

	ret, ok := rs.retired[token]
	if !ok {
		return flow{}, false
	}

	if !ret.expires.After(rs.clock.Now()) {
		delete(rs.retired, token)
		return flow{}, false
	}

	return ret.f, true
}

// TS 24.229 clause 5.2.10.2
func (rs *registrations) lend(f flow) string {
	token := strings.ToLower(rand.Text())

	rs.mu.Lock()
	rs.lent[token] = f
	rs.mu.Unlock()

	return token
}

func (rs *registrations) giveBack(token string) {
	rs.mu.Lock()
	delete(rs.lent, token)
	rs.mu.Unlock()
}

func (f flow) key() regKey {
	return regKey{f.impi, f.ue.Addr().Unmap(), f.id}
}

func flowOf(r *db.PCSCFRegistration) flow {
	return flow{
		impi: r.IMPI, id: flowIDOf(r), transport: sip.Transport(r.Transport), protected: r.Protected,
		ue: r.UEAddress, local: r.PCSCFAddress,
	}
}

func defaultIdentity(associated []string) string {
	if len(associated) == 0 {
		return ""
	}

	return associated[0]
}
