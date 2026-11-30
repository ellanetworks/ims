package pcscf

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/transaction"
)

type dialogKey struct {
	callID    string
	ueTag     string
	remoteTag string
}

func keyFromUE(req *sip.Request) dialogKey {
	return dialogKey{callID: req.Header.CallID(), ueTag: fromTag(req), remoteTag: toTag(req)}
}

func keyToUE(req *sip.Request) dialogKey {
	return dialogKey{callID: req.Header.CallID(), ueTag: toTag(req), remoteTag: fromTag(req)}
}

type eventDialog struct {
	id     int64
	key    dialogKey
	impi   string
	token  string
	route  []sip.Address
	target sip.URI
	icid   string
	usages map[string]time.Time
	timer  transaction.Timer
}

func (ev *eventDialog) expires() time.Time {
	var last time.Time

	for _, t := range ev.usages {
		if t.After(last) {
			last = t
		}
	}

	return last
}

type subscriber struct {
	impi  string
	token string
	icid  string
	usage string
	until time.Time
}

const inviteUsage = "INVITE"

type eventDialogs struct {
	p *PCSCF

	mu      sync.Mutex
	closed  bool
	byKey   map[dialogKey]*eventDialog
	pending map[[2]string]subscriber
}

func newEventDialogs(p *PCSCF) *eventDialogs {
	return &eventDialogs{p: p, byKey: make(map[dialogKey]*eventDialog), pending: make(map[[2]string]subscriber)}
}

// RFC 6665 section 4.1.2.4
func (es *eventDialogs) timerN() time.Duration {
	t1 := transaction.DefaultT1
	if es.p.cfg.Layer != nil {
		t1 = es.p.cfg.Layer.T1()
	}

	return 64 * t1
}

func (es *eventDialogs) restore(ctx context.Context) error {
	store := es.p.cfg.Registrations
	if store == nil {
		return nil
	}

	recs, err := store.ListPCSCFDialogs(ctx)
	if err != nil {
		return err
	}

	now := es.p.clock.Now()

	var kept []*eventDialog

	for _, rec := range recs {
		ev, err := eventDialogOf(rec)
		_, registered := es.p.regs.flow(rec.FlowToken)

		if err != nil || !rec.ExpiresAt.After(now) || !registered {
			if err := store.DeletePCSCFDialog(ctx, rec.ID); err != nil && !errors.Is(err, db.ErrNotFound) {
				return err
			}

			continue
		}

		kept = append(kept, ev)
	}

	es.mu.Lock()
	defer es.mu.Unlock()

	for _, ev := range kept {
		es.byKey[ev.key] = ev
		es.armLocked(ev)
	}

	return nil
}

func eventDialogOf(rec db.PCSCFDialog) (*eventDialog, error) {
	ev := &eventDialog{
		id:     rec.ID,
		key:    dialogKey{callID: rec.CallID, ueTag: rec.UETag, remoteTag: rec.RemoteTag},
		impi:   rec.IMPI,
		token:  rec.FlowToken,
		icid:   rec.ICID,
		usages: rec.Usages,
	}

	if ev.usages == nil {
		ev.usages = make(map[string]time.Time)
	}

	for _, r := range rec.Route {
		u, err := sip.ParseURI(r)
		if err != nil {
			return nil, err
		}

		ev.route = append(ev.route, sip.Address{URI: u})
	}

	if rec.RemoteTarget != "" {
		u, err := sip.ParseURI(rec.RemoteTarget)
		if err != nil {
			return nil, err
		}

		ev.target = u
	}

	return ev, nil
}

func (es *eventDialogs) close() {
	es.mu.Lock()
	defer es.mu.Unlock()

	es.closed = true

	for _, ev := range es.byKey {
		if ev.timer != nil {
			ev.timer.Stop()
		}
	}
}

// TS 24.229 clause 5.2.6.3.3
// RFC 6665 section 4.1.2.4
func (es *eventDialogs) subscribing(out *sip.Request, impi, token, icid string) {
	now := es.p.clock.Now()

	es.mu.Lock()
	defer es.mu.Unlock()

	for k, s := range es.pending {
		if !s.until.After(now) {
			delete(es.pending, k)
		}
	}

	es.pending[[2]string{out.Header.CallID(), fromTag(out)}] = subscriber{
		impi: impi, token: token, icid: icid, usage: initialUsage(out), until: now.Add(es.timerN()),
	}
}

// TS 24.229 clause 5.2.6.3.4
// RFC 6665 section 4.1.2.1
// RFC 4488 section 4
func (es *eventDialogs) answered(ctx context.Context, out *sip.Request, res *sip.Response) {
	if res.StatusCode < 200 {
		return
	}

	pk := [2]string{out.Header.CallID(), fromTag(out)}

	es.mu.Lock()
	defer es.mu.Unlock()

	s, ok := es.pending[pk]
	if !ok {
		return
	}

	if !res.IsSuccess() || out.Method == "REFER" && withoutReferSub(res) {
		delete(es.pending, pk)
		return
	}

	rr, _ := res.Header.RecordRoutes()
	rr = slices.Clone(rr)
	slices.Reverse(rr)

	target, _ := firstContactURI(res.Header)
	k := dialogKey{callID: pk[0], ueTag: pk[1], remoteTag: toTagOf(res)}

	ev := es.establishLocked(k, s, es.p.beyondSelf(rr), target)
	es.useLocked(ctx, ev, s.usage, es.initialExpiry(out.Method, res))
}

// TS 24.229 clause 5.2.6.4.3
// TS 24.229 clause 5.2.6.4.4
// RFC 4488 section 4
func (es *eventDialogs) accepted(ctx context.Context, req *sip.Request, res *sip.Response, impi, token, icid string) {
	if !res.IsSuccess() || req.Method == "REFER" && withoutReferSub(res) {
		return
	}

	rr, _ := req.Header.RecordRoutes()
	target, _ := firstContactURI(req.Header)
	k := dialogKey{callID: req.Header.CallID(), ueTag: toTagOf(res), remoteTag: fromTag(req)}
	s := subscriber{impi: impi, token: token, icid: icid}

	es.mu.Lock()
	defer es.mu.Unlock()

	ev := es.establishLocked(k, s, es.p.beyondSelf(rr), target)
	es.useLocked(ctx, ev, initialUsage(req), es.initialExpiry(req.Method, res))
}

// RFC 6665 section 8.2.1
// RFC 3515 section 2.4.6
func initialUsage(req *sip.Request) string {
	if req.Method == "REFER" {
		return referUsage(req)
	}

	e, _, _ := req.Header.Event()

	return eventUsage(e)
}

func eventUsage(e sip.Event) string {
	if e.ID == "" {
		return strings.ToLower(e.Package)
	}

	return strings.ToLower(e.Package) + ";id=" + e.ID
}

// RFC 3515 section 2.4.6
func referUsage(req *sip.Request) string {
	cseq, _ := req.Header.CSeq()
	return "refer;id=" + strconv.FormatUint(uint64(cseq.Seq), 10)
}

// RFC 3515 section 2.4.6
func (ev *eventDialog) usageOf(req *sip.Request) string {
	e, _, _ := req.Header.Event()
	if !strings.EqualFold(e.Package, "refer") || e.ID != "" {
		return eventUsage(e)
	}

	first, low := "", uint64(math.MaxUint64)

	for k := range ev.usages {
		id, ok := strings.CutPrefix(k, "refer;id=")
		if !ok {
			continue
		}

		if n, err := strconv.ParseUint(id, 10, 32); err == nil && n < low {
			first, low = k, n
		}
	}

	if first == "" {
		return "refer"
	}

	return first
}

// RFC 6665 section 4.1.2.1
// RFC 3515 section 2.4.4
func (es *eventDialogs) initialExpiry(method string, res *sip.Response) time.Time {
	now := es.p.clock.Now()

	if n, err := res.Header.Expires(); method == "SUBSCRIBE" && err == nil && n > 0 {
		return now.Add(time.Duration(n) * time.Second)
	}

	return now.Add(es.timerN())
}

// RFC 4488 section 4
func withoutReferSub(res *sip.Response) bool {
	v, _, _ := strings.Cut(res.Header.Get("Refer-Sub"), ";")
	return strings.EqualFold(strings.TrimSpace(v), "false")
}

func (es *eventDialogs) establishLocked(k dialogKey, s subscriber, route []sip.Address, target sip.URI) *eventDialog {
	if ev, ok := es.byKey[k]; ok {
		return ev
	}

	ev := &eventDialog{
		key: k, impi: s.impi, token: s.token, route: route, target: target, icid: s.icid, usages: make(map[string]time.Time),
	}
	es.byKey[k] = ev

	return ev
}

func (es *eventDialogs) useLocked(ctx context.Context, ev *eventDialog, usage string, until time.Time) {
	ev.usages[usage] = until
	es.settleLocked(ctx, ev)
}

func (es *eventDialogs) settleLocked(ctx context.Context, ev *eventDialog) {
	now := es.p.clock.Now()

	for k, t := range ev.usages {
		if !t.After(now) {
			delete(ev.usages, k)
		}
	}

	if len(ev.usages) == 0 {
		es.removeLocked(ctx, ev)
		return
	}

	es.saveLocked(ctx, ev)
	es.armLocked(ev)
}

// RFC 6665 section 4.1.2.2
// RFC 6665 section 4.1.3
// RFC 6665 section 4.4.1
// RFC 5057 section 5.1
// RFC 5057 section 5.4
func (es *eventDialogs) completed(ctx context.Context, k dialogKey, req *sip.Request, res *sip.Response, towardUE bool) {
	if res.StatusCode < 200 {
		return
	}

	now := es.p.clock.Now()

	es.mu.Lock()
	defer es.mu.Unlock()

	ev := es.byKey[k]
	if ev == nil {
		s, ok := es.pending[[2]string{k.callID, k.ueTag}]
		if !towardUE || req.Method != "NOTIFY" || !res.IsSuccess() || !ok || !s.until.After(now) {
			return
		}

		rr, _ := req.Header.RecordRoutes()
		target, _ := firstContactURI(req.Header)
		ev = es.establishLocked(k, s, es.p.beyondSelf(rr), target)

		if e, _, _ := req.Header.Event(); strings.EqualFold(e.Package, "refer") && e.ID == "" {
			ev.usages[s.usage] = now.Add(es.timerN())
		}
	}

	if res.IsSuccess() && targetRefresh(req.Method) {
		h := res.Header
		if towardUE {
			h = req.Header
		}

		if c, ok := firstContactURI(h); ok {
			ev.target = c
		}
	}

	switch req.Method {
	case "NOTIFY":
		es.notifiedLocked(ev, req, res, now)
	case "SUBSCRIBE":
		es.refreshedLocked(ev, req, res, now)
	case "REFER":
		if res.IsSuccess() && !withoutReferSub(res) {
			ev.usages[referUsage(req)] = now.Add(es.timerN())
		}
	case "INVITE", "UPDATE":
		_, active := ev.usages[inviteUsage]

		switch {
		case res.StatusCode == 481:
			delete(ev.usages, inviteUsage)
		case res.IsSuccess() && (active || req.Method == "INVITE"):
			ev.usages[inviteUsage] = now.Add(proxy.DefaultDialogLifetime)
		}
	case "BYE":
		delete(ev.usages, inviteUsage)
	}

	es.settleLocked(ctx, ev)
}

// RFC 6665 section 4.1.3
// RFC 6665 section 4.4.1
func (es *eventDialogs) notifiedLocked(ev *eventDialog, req *sip.Request, res *sip.Response, now time.Time) {
	usage := ev.usageOf(req)

	if res.StatusCode == 481 {
		delete(ev.usages, usage)
		return
	}

	if !res.IsSuccess() {
		return
	}

	state, ok, err := req.Header.SubscriptionState()

	switch {
	case !ok || err != nil:
	case strings.EqualFold(state.State, "terminated"):
		delete(ev.usages, usage)
	case state.Expires != nil:
		ev.usages[usage] = now.Add(time.Duration(*state.Expires) * time.Second)
	default:
		if _, ok := ev.usages[usage]; !ok {
			ev.usages[usage] = now.Add(es.timerN())
		}
	}
}

// RFC 6665 section 4.1.2.2
// RFC 6665 section 4.1.2.3
func (es *eventDialogs) refreshedLocked(ev *eventDialog, req *sip.Request, res *sip.Response, now time.Time) {
	usage := ev.usageOf(req)

	if !res.IsSuccess() {
		if refreshEndsSubscription(res.StatusCode) {
			delete(ev.usages, usage)
		}

		return
	}

	switch n, err := res.Header.Expires(); {
	case err != nil:
		if _, ok := ev.usages[usage]; !ok {
			ev.usages[usage] = now.Add(es.timerN())
		}
	case n == 0:
		if t, ok := ev.usages[usage]; ok && t.After(now.Add(es.timerN())) {
			ev.usages[usage] = now.Add(es.timerN())
		}
	default:
		ev.usages[usage] = now.Add(time.Duration(n) * time.Second)
	}
}

// RFC 3261 section 12.2
// RFC 6665 section 3.1
// RFC 6665 section 3.2
// RFC 5057 section 5.4
func targetRefresh(method string) bool {
	switch method {
	case "INVITE", "UPDATE", "SUBSCRIBE", "NOTIFY":
		return true
	}

	return false
}

// RFC 6665 section 4.1.2.2
func refreshEndsSubscription(code int) bool {
	switch code {
	case 404, 405, 410, 416, 489, 501, 604:
		return true
	}

	return code >= 480 && code <= 485
}

type inDialogPath struct {
	route  []sip.Address
	target sip.URI
	icid   string
}

// TS 24.229 clause 5.2.6.3.5
// TS 24.229 clause 5.2.6.3.9
func (es *eventDialogs) fromUE(req *sip.Request, token string) (inDialogPath, bool) {
	k := keyFromUE(req)

	es.mu.Lock()
	defer es.mu.Unlock()

	ev, ok := es.byKey[k]
	if !ok || ev.token != token || !ev.expires().After(es.p.clock.Now()) {
		return inDialogPath{}, false
	}

	return inDialogPath{route: slices.Clone(ev.route), target: ev.target, icid: ev.icid}, true
}

func (es *eventDialogs) dropFlow(ctx context.Context, token string) {
	es.mu.Lock()
	defer es.mu.Unlock()

	for _, ev := range es.byKey {
		if ev.token == token {
			es.removeLocked(ctx, ev)
		}
	}

	for k, s := range es.pending {
		if s.token == token {
			delete(es.pending, k)
		}
	}
}

func (es *eventDialogs) armLocked(ev *eventDialog) {
	if ev.timer != nil {
		ev.timer.Stop()
	}

	if es.closed {
		return
	}

	ev.timer = es.p.clock.AfterFunc(ev.expires().Sub(es.p.clock.Now()), func() { es.expire(ev) })
}

func (es *eventDialogs) expire(ev *eventDialog) {
	es.mu.Lock()
	defer es.mu.Unlock()

	if es.closed || es.byKey[ev.key] != ev {
		return
	}

	es.settleLocked(es.p.ctx, ev)
}

func (es *eventDialogs) removeLocked(ctx context.Context, ev *eventDialog) {
	if es.byKey[ev.key] != ev {
		return
	}

	delete(es.byKey, ev.key)

	if ev.timer != nil {
		ev.timer.Stop()
	}

	store := es.p.cfg.Registrations
	if store == nil || ev.id == 0 {
		return
	}

	sctx, cancel := storeContext(es.p.ctx, ctx)
	defer cancel()

	if err := store.DeletePCSCFDialog(sctx, ev.id); err != nil && !errors.Is(err, db.ErrNotFound) {
		es.p.log.ErrorContext(ctx, "deleting the dialog failed", slog.String("impi", ev.impi), slog.Any("error", err))
	}
}

func (es *eventDialogs) saveLocked(ctx context.Context, ev *eventDialog) {
	store := es.p.cfg.Registrations
	if store == nil {
		return
	}

	route := make([]string, len(ev.route))
	for i, r := range ev.route {
		route[i] = r.URI.String()
	}

	var target string
	if ev.target.Host != "" {
		target = ev.target.String()
	}

	sctx, cancel := storeContext(es.p.ctx, ctx)
	defer cancel()

	saved, err := store.SavePCSCFDialog(sctx, db.PCSCFDialog{
		IMPI: ev.impi, FlowToken: ev.token, CallID: ev.key.callID, UETag: ev.key.ueTag, RemoteTag: ev.key.remoteTag,
		Route: route, RemoteTarget: target, Usages: maps.Clone(ev.usages), ICID: ev.icid, ExpiresAt: ev.expires(),
	})
	if err != nil {
		es.p.log.ErrorContext(ctx, "saving the dialog failed", slog.String("impi", ev.impi), slog.Any("error", err))
		return
	}

	ev.id = saved.ID
}

// TS 24.229 clause 5.2.6.3.5
// TS 24.229 clause 5.2.6.3.9
func (p *PCSCF) beyondSelf(route []sip.Address) []sip.Address {
	i := 0
	for i < len(route) && p.cfg.Proxy.IsLocal(route[i].URI) {
		i++
	}

	return slices.Clone(route[i:])
}

func firstContactURI(h sip.Header) (sip.URI, bool) {
	contacts, err := h.Contacts()
	if err != nil || len(contacts) == 0 {
		return sip.URI{}, false
	}

	return contacts[0].URI, true
}

func toTagOf(res *sip.Response) string {
	to, err := res.Header.To()
	if err != nil {
		return ""
	}

	return to.Tag()
}
