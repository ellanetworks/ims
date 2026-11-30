package scscf

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/core/diameter/cx"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/reginfo"
	"go.opentelemetry.io/otel/trace"
)

const autsLen = 14

type registerRequest struct {
	req       *sip.Request
	protected bool
	impu      string
	impuKey   string
	impi      string
	creds     *credentials
	contacts  []contactRequest
	star      bool
	callID    string
	cseq      uint32
	path      string
	out       []*outgoing

	regID, outbound bool

	emergency bool

	authFailed bool

	hss     db.HSS
	initial bool

	event *registration
}

type contactRequest struct {
	addr    sip.Address
	expires time.Duration

	instance  string
	regID     int64
	emergency bool
}

// RFC 5626 section 6
// RFC 3261 section 10.3
// TS 24.229 clause 5.4.8.2
func (c contactRequest) binds(b db.Binding) bool {
	if c.emergency != b.Emergency {
		return false
	}

	stored := b.Contact

	if c.regID != 0 {
		return stored.RegID == c.regID && stored.Instance == c.instance
	}

	if stored.Flow() {
		return false
	}

	u, err := sip.ParseURI(stored.URI)

	return err == nil && u.Equivalent(c.addr.URI)
}

func (rr *registerRequest) authKey() authKey {
	for _, c := range rr.contacts {
		if c.regID != 0 {
			return authKey{impi: rr.impi, impu: rr.impuKey, instance: c.instance, regID: c.regID}
		}
	}

	return authKey{impi: rr.impi}
}

// RFC 5626 section 6
func (rr *registerRequest) flows() bool {
	return slices.ContainsFunc(rr.contacts, func(c contactRequest) bool { return c.regID != 0 })
}

// RFC 5626 section 6
// TS 24.229 clause 5.4.1.2.2
func (rr *registerRequest) firstHopLacksOutbound() bool {
	return rr.regID && rr.outbound && !outbound(rr.path)
}

func (rr *registerRequest) deregister() bool {
	if rr.star {
		return true
	}

	for _, c := range rr.contacts {
		if c.expires != 0 {
			return false
		}
	}

	return true
}

func (r *Registrar) register(ctx context.Context, req *sip.Request, responded <-chan struct{}) (*sip.Response, []*outgoing) {
	rr, res := r.parse(req)
	if res != nil {
		r.cfg.RegistrationAttempts.Answered(req, res, false)
		return res, nil
	}

	res = r.handleRegister(ctx, rr, responded)
	r.cfg.RegistrationAttempts.Answered(req, res, rr.authFailed)

	return res, rr.out
}

func (r *Registrar) handleRegister(ctx context.Context, rr *registerRequest, responded <-chan struct{}) *sip.Response {
	req := rr.req

	if res := emergencyDeregistration(rr); res != nil {
		r.log.InfoContext(ctx, "emergency deregistration refused", slog.String("impi", rr.impi), slog.String("impu", rr.impu))
		return res
	}

	for _, c := range rr.contacts {
		if c.expires != 0 && c.expires < r.cfg.MinExpires {
			res := sip.NewResponse(req, 423, "")
			res.Header.Add("Min-Expires", strconv.Itoa(int(r.cfg.MinExpires/time.Second)))

			return res
		}
	}

	if err := r.lock(ctx, rr.impi); err != nil {
		return retryLater(req)
	}

	defer r.unlock(rr.impi)

	res := r.handleLocked(ctx, rr)

	if res.StatusCode == 200 && rr.event != nil && !rr.emergency {
		rr.event.res = res
		r.notifyASs(ctx, *rr.event, responded)
	}

	return res
}

func (r *Registrar) handleLocked(ctx context.Context, rr *registerRequest) *sip.Response {
	if res := r.flowLimit(ctx, rr); res != nil {
		return res
	}

	if ch := r.pendingChallenge(rr.authKey()); rr.creds.answers(ch) {
		return r.answer(ctx, rr, rr.authKey(), ch)
	}

	if k, ch := r.challengeOf(rr.impi, rr.creds); ch != nil {
		return r.answer(ctx, rr, k, ch)
	}

	if !rr.protected || r.reauthDue(rr) {
		return r.challenge(ctx, rr, nil, 0, r.knownHSS(ctx, rr))
	}

	return r.refresh(ctx, rr)
}

// TS 24.229 clause 5.4.8.5
func (r *Registrar) reauthDue(rr *registerRequest) bool {
	if rr.deregister() || rr.emergency {
		return false
	}

	r.mu.Lock()
	last, ok := r.authAt[rr.authKey()]
	requested := r.reauth[rr.impi]
	r.mu.Unlock()

	if last.reauth < requested {
		return true
	}

	return r.cfg.ReauthInterval > 0 && (!ok || r.clock.Now().Sub(last.at) >= r.cfg.ReauthInterval)
}

func (r *Registrar) parse(req *sip.Request) (*registerRequest, *sip.Response) {
	to, err := req.Header.To()
	if err != nil || !to.URI.IsSIP() {
		return nil, sip.NewResponse(req, 400, "Bad To")
	}

	cseq, err := req.Header.CSeq()
	if err != nil {
		return nil, sip.NewResponse(req, 400, "Bad CSeq")
	}

	contacts, err := req.Header.Contacts()
	if err != nil && !errors.Is(err, sip.ErrMissingHeader) {
		return nil, sip.NewResponse(req, 400, "Bad Contact")
	}

	expires := uint32(r.cfg.MaxExpires / time.Second)

	expiresHeader, hasExpires := uint32(0), req.Header.Has("Expires")
	if hasExpires {
		if expiresHeader, err = req.Header.Expires(); err != nil {
			return nil, sip.NewResponse(req, 400, "Bad Expires")
		}

		expires = expiresHeader
	}

	rr := &registerRequest{
		req:       req,
		impu:      receivedIdentity(to.URI),
		impuKey:   identityKey(to.URI),
		callID:    req.Header.CallID(),
		cseq:      cseq.Seq,
		path:      strings.Join(req.Header.Values("Path"), ", "),
		outbound:  req.Header.HasOptionTag("Supported", sip.OptionTagOutbound),
		emergency: emergency.IsRegistration(req),
	}

	maxExpires := r.cfg.MaxExpires
	if rr.emergency {
		maxExpires = r.emergencyExpires()
	}

	star := false
	for _, c := range contacts {
		star = star || c.Star
	}

	switch {
	case len(contacts) == 0:
		return nil, sip.NewResponse(req, 400, "Missing Contact")
	case star && (len(contacts) > 1 || !hasExpires || expiresHeader != 0):
		return nil, sip.NewResponse(req, 400, "Invalid Contact *")
	case star:
		rr.star = true
	default:
		registering, flowing := 0, false

		for _, c := range contacts {
			if v, ok := c.Params.Get("q"); ok {
				if _, err := sip.ParseQValue(v); err != nil {
					return nil, sip.NewResponse(req, 400, "Bad Contact q-value")
				}
			}

			rr.regID = rr.regID || c.Params.Has("reg-id")

			if contactExpires(c, expires) != 0 {
				registering++
				flowing = flowing || c.Params.Has("reg-id")
			}
		}

		if flowing && registering > 1 {
			return nil, sip.NewResponse(req, 400, "Several Contacts With reg-id")
		}

		for _, c := range selectContacts(contacts) {
			granted := contactExpires(c, expires)

			cr := contactRequest{
				addr: c, expires: min(time.Duration(granted)*time.Second, maxExpires), emergency: rr.emergency,
			}
			if res := cr.flow(req, rr.path); res != nil {
				return nil, res
			}

			rr.contacts = append(rr.contacts, cr)
		}
	}

	if rr.creds, err = parseAuthorization(req.Header, r.cfg.Home); errors.Is(err, errIdentities) {
		return nil, sip.NewResponse(req, 403, "")
	} else if err != nil {
		return nil, sip.NewResponse(req, 400, "Bad Authorization")
	}

	if rr.creds != nil {
		rr.impi = rr.creds.username
		rr.protected = strings.EqualFold(rr.creds.integrityProtected, integrityProtectedYes)
	} else {
		rr.impi = privateIdentity(to.URI)
	}

	return rr, nil
}

// RFC 5626 section 6
// TS 24.229 clause 5.4.1.2.2
func (c *contactRequest) flow(req *sip.Request, path string) *sip.Response {
	if v, ok := c.addr.Params.Get("+sip.instance"); ok {
		c.instance = strings.TrimSuffix(strings.TrimPrefix(sip.Unquote(v), "<"), ">")
	}

	v, ok := c.addr.Params.Get("reg-id")
	if !ok {
		return nil
	}

	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n < 1 {
		return sip.NewResponse(req, 400, "Bad reg-id")
	}

	if c.instance != "" && outbound(path) {
		c.regID = n
	}

	return nil
}

// RFC 5626 section 5.1
func outbound(path string) bool {
	hops, err := sip.ParseAddressList(path)

	return err == nil && len(hops) > 0 && hops[0].URI.Params.Has("ob")
}

// RFC 3261 section 10.2.1.1
func contactExpires(c sip.Address, expires uint32) uint32 {
	if v, ok := c.Params.Get("expires"); ok {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			return uint32(n)
		}
	}

	return expires
}

func selectContacts(contacts []sip.Address) []sip.Address {
	var unique []sip.Address

	for _, c := range contacts {
		if !slicesContainsURI(unique, c.URI) {
			unique = append(unique, c)
		}
	}

	sameAddress := true

	for _, c := range unique[1:] {
		if !strings.EqualFold(c.URI.Host, unique[0].URI.Host) || c.URI.Port != unique[0].URI.Port {
			sameAddress = false
			break
		}
	}

	if sameAddress {
		return unique
	}

	best := 0

	for i, c := range unique {
		if QValue(c.Params) > QValue(unique[best].Params) {
			best = i
		}
	}

	return unique[best : best+1]
}

func slicesContainsURI(addrs []sip.Address, u sip.URI) bool {
	for _, a := range addrs {
		if a.URI.Equivalent(u) {
			return true
		}
	}

	return false
}

// TS 29.229 clause 5.5
func (r *Registrar) knownHSS(ctx context.Context, rr *registerRequest) db.HSS {
	st, err := r.load(ctx, rr.impi)
	if err != nil {
		r.log.WarnContext(ctx, "failed to read the registrations", slog.String("impi", rr.impi), slog.Any("error", err))
		return db.HSS{}
	}

	if set := st.set(rr.impuKey); set != nil {
		return set.HSS
	}

	return db.HSS{}
}

func (r *Registrar) challenge(ctx context.Context, rr *registerRequest, resync *cx.Resync, resyncs int, to db.HSS) *sip.Response {
	v, from, err := r.multimediaAuth(ctx, to, rr.impi, rr.impu, resync)
	if err != nil {
		return r.cxFailure(ctx, rr, err)
	}

	nonce := akaNonce(v)

	realm := r.cfg.Home.Primary()

	r.putChallenge(rr.authKey(), &challenge{
		realm:   realm,
		callID:  rr.callID,
		impu:    rr.impu,
		impuKey: rr.impuKey,
		nonce:   nonce,
		vector:  v,
		resyncs: resyncs,
		hss:     from,
		initial: !rr.protected,
		cause:   trace.SpanContextFromContext(ctx),
	})

	r.log.DebugContext(ctx, "challenged REGISTER", slog.String("impi", rr.impi), slog.String("impu", rr.impu),
		slog.Bool("resync", resync != nil))

	res := sip.NewResponse(rr.req, 401, "")
	res.Header.Add("WWW-Authenticate", wwwAuthenticate(realm, nonce, v))

	if rr.flows() && rr.outbound {
		res.Header.Add("Require", "outbound")
	}

	return res
}

func (r *Registrar) answer(ctx context.Context, rr *registerRequest, k authKey, ch *challenge) *sip.Response {
	c := rr.creds

	switch {
	case c.auts == "" && c.response != "" && !rr.protected:
		return r.challenge(ctx, rr, nil, 0, ch.hss)
	case rr.callID != ch.callID || rr.impuKey != ch.impuKey || !strings.EqualFold(c.algorithm, algorithmAKAv1):
		return r.authFailed(ctx, rr, k, ch)
	case c.auts != "":
		auts, err := base64.StdEncoding.DecodeString(c.auts)
		if err != nil || len(auts) != autsLen || ch.resyncs >= maxResyncs {
			return r.authFailed(ctx, rr, k, ch)
		}

		r.dropChallenge(k, ch)

		return r.challenge(ctx, rr, &cx.Resync{RAND: ch.vector.rand, AUTS: auts}, ch.resyncs+1, ch.hss)
	case c.response == "":
		return r.authFailed(ctx, rr, k, ch)
	case !verify(c, rr.req.Method, ch.nonce, ch.vector.xres):
		return r.authFailed(ctx, rr, k, ch)
	}

	r.dropChallenge(k, ch)

	r.mu.Lock()
	r.authAt[k] = authenticated{at: r.clock.Now(), reauth: r.reauth[rr.impi]}
	r.mu.Unlock()

	rr.hss, rr.initial = ch.hss, ch.initial

	return r.authenticated(ctx, rr)
}

func (r *Registrar) authFailed(ctx context.Context, rr *registerRequest, k authKey, ch *challenge) *sip.Response {
	r.dropChallenge(k, ch)

	rr.authFailed = true

	r.log.InfoContext(ctx, "REGISTER failed authentication", slog.String("impi", rr.impi), slog.String("impu", rr.impu))

	if _, _, err := r.serverAssignment(ctx, ch.hss, rr.impi, []string{ch.impu}, assignAuthenticationFailure, false); err != nil {
		r.log.WarnContext(ctx, "failed to tell the HSS of an authentication failure", slog.String("impi", rr.impi), slog.Any("error", err))
	}

	return sip.NewResponse(rr.req, 403, "")
}

func (r *Registrar) authenticated(ctx context.Context, rr *registerRequest) *sip.Response {
	st, err := r.load(ctx, rr.impi)
	if err != nil {
		r.log.WarnContext(ctx, "failed to read the registrations", slog.String("impi", rr.impi), slog.Any("error", err))
		return retryLater(rr.req)
	}

	set := st.set(rr.impuKey)

	if rr.deregister() {
		if !st.normallyRegistered(set) {
			return noBinding(rr)
		}

		return r.unbind(ctx, rr, st, set)
	}

	if rr.firstHopLacksOutbound() {
		return firstHopLacksOutbound(rr)
	}

	return r.assign(ctx, rr, st, set, !rr.flows())
}

func (r *Registrar) refresh(ctx context.Context, rr *registerRequest) *sip.Response {
	st, err := r.load(ctx, rr.impi)
	if err != nil {
		r.log.WarnContext(ctx, "failed to read the registrations", slog.String("impi", rr.impi), slog.Any("error", err))
		return retryLater(rr.req)
	}

	if !st.any() {
		r.log.DebugContext(ctx, "protected REGISTER from an unregistered user", slog.String("impi", rr.impi), slog.String("impu", rr.impu))
		return sip.NewResponse(rr.req, 500, "")
	}

	set := st.set(rr.impuKey)

	if rr.deregister() {
		if !st.normallyRegistered(set) {
			return noBinding(rr)
		}

		return r.unbind(ctx, rr, st, set)
	}

	if rr.firstHopLacksOutbound() {
		return firstHopLacksOutbound(rr)
	}

	for _, c := range rr.contacts {
		if _, ok := st.contact(c); c.expires != 0 && c.regID == 0 && !ok {
			r.log.DebugContext(ctx, "protected REGISTER from an unregistered contact", slog.String("impi", rr.impi),
				slog.String("contact", c.addr.URI.String()))

			return sip.NewResponse(rr.req, 403, "")
		}
	}

	return r.assign(ctx, rr, st, set, false)
}

// TS 24.229 clause 5.4.8.2
// TS 29.228 annex G
func (r *Registrar) assign(ctx context.Context, rr *registerRequest, st *state, set *db.Registration, replace bool) (res *sip.Response) {
	registered := st.normallyRegistered(set)
	held := rr.emergency && (registered || st.emergencyRegistered(set))

	t := assignRegistration

	switch {
	case rr.emergency:
		t = cx.AssignmentUnregisteredUser
	case registered:
		t = assignReRegistration
	}

	to := rr.hss
	if to.Host == "" && set != nil {
		to = set.HSS
	}

	available := registered && len(set.UserData) > 0 && to.Host != "" && strings.EqualFold(to.Host, set.HSS.Host)

	var (
		saa  cx.ServerAssignment
		from db.HSS
		err  error
	)

	if held {
		from = set.HSS
	} else {
		saa, from, err = r.serverAssignment(ctx, to, rr.impi, []string{rr.impu}, t, available)
	}

	switch {
	case err == nil:
	case registered && !refused(err) && !permanent(err):
		r.log.WarnContext(ctx, "HSS unreachable on re-registration: the profile held is kept", slog.String("impi", rr.impi),
			slog.String("impu", rr.impu), slog.Any("error", err))

		saa, from = cx.ServerAssignment{}, set.HSS
	default:
		return r.cxFailure(ctx, rr, err)
	}

	reg := db.Registration{IMPI: rr.impi}
	if set != nil {
		reg = *set
	}

	undo := assignAdministrative

	if !registered && !held {
		defer func() {
			switch {
			case res.StatusCode == 200, st.registeredAny(reg.Identities, st.normallyRegistered):
			case st.registeredAny(reg.Identities, st.emergencyRegistered):
				r.deregisterAtHSS(ctx, from, rr.impi, rr.impu, cx.AssignmentUnregisteredUser)
			default:
				r.deregisterAtHSS(ctx, from, rr.impi, rr.impu, undo)
			}
		}()
	}

	var ch change

	if expired := without(reg.Bindings, st.live(reg.Bindings)); len(expired) > 0 {
		ch.removed = append(ch.removed, removal{reg: reg, bindings: expired, event: reginfo.Expired})
	}

	reg.Bindings = st.live(reg.Bindings)

	var sub *cx.IMSSubscription

	switch {
	case len(saa.UserData) > 0:
		s, err := cx.ParseUserData(saa.UserData)
		if err != nil {
			r.log.WarnContext(ctx, "invalid User-Data from the HSS", slog.String("impi", rr.impi), slog.Any("error", err))

			undo = assignTooMuchData

			return sip.NewResponse(rr.req, 480, "")
		}

		sub = &s
		reg.Identities = implicitSet(s)

		if foreign, ok := r.foreignIdentity(s); rr.initial && ok {
			r.log.WarnContext(ctx, "the HSS returned a public identity outside the home domains: the home domain may not match the HSS",
				slog.String("impi", rr.impi), slog.String("impu", foreign), slog.Any("home_domains", []string(r.cfg.Home)))
		}
	case !registered && !held:
		r.log.WarnContext(ctx, "SAA without User-Data", slog.String("impi", rr.impi))
		return sip.NewResponse(rr.req, 500, "")
	}

	if !holds(reg.Identities, rr.impuKey) || !rr.emergency && !hasUnbarred(reg.Identities) {
		r.log.DebugContext(ctx, "REGISTER of an IMPU outside its set, or of a set that is all barred",
			slog.String("impi", rr.impi), slog.String("impu", rr.impu))

		return sip.NewResponse(rr.req, 403, "")
	}

	if err := r.lockProfiles(ctx); err != nil {
		return retryLater(rr.req)
	}

	pc, err := r.assignedSet(ctx, reg, sub, saa.UserData, from)
	if err != nil {
		r.unlockProfiles()
		r.log.WarnContext(ctx, "failed to read the implicit set", slog.String("impi", rr.impi), slog.Any("error", err))

		return retryLater(rr.req)
	}

	reg.Identities, reg.UserData, reg.HSS = pc.set.Identities, pc.set.UserData, pc.set.HSS
	stale := st.overlapping(reg)

	moves, err := r.moves(ctx, pc.set, stale)
	if err != nil {
		r.unlockProfiles()
		r.log.WarnContext(ctx, "failed to read the implicit sets", slog.String("impi", rr.impi), slog.Any("error", err))

		return retryLater(rr.req)
	}

	losing := make([]db.ImplicitSet, 0, len(moves))
	for _, m := range moves {
		losing = append(losing, m.pc.set)
	}

	replace = replace || rr.emergency

	if replace {
		kept := keptOnReplace(reg.Bindings, rr)

		if dropped := without(reg.Bindings, kept); len(dropped) > 0 {
			ch.removed = append(ch.removed, removal{reg: reg, bindings: dropped, event: reginfo.Unregistered})
		}

		reg.Bindings = kept
	}

	res, removed := r.bind(ctx, rr, st, reg, !registered, &pc.set, stale, losing)

	r.unlockProfiles()

	if res.StatusCode != 200 {
		return res
	}

	ch.removed = append(ch.removed, removed...)

	r.spreadProfile(ctx, pc, rr.impi, false)
	r.applyMoves(ctx, rr.impi, moves)

	if registered && pc.identitiesChanged() {
		r.releaseRemoved(ctx, st, pc, st.live(reg.Bindings))

		notice := r.profileNotice(ctx, rr.impi, pc)
		ch.rejected, ch.created, ch.ended = notice.rejected, notice.created, notice.ended
	}

	if replace {
		ch.removed = append(ch.removed, r.replaceContacts(ctx, rr, st, reg.ID)...)
	}

	r.releaseCalls(ctx, st, ch.removed)

	ch.emergency = rr.emergency
	rr.out = r.notifyChange(ctx, rr.impi, ch)

	return res
}

// TS 24.229 clause 5.4.8.2
// TS 24.229 clause 5.4.1.2.2
func keptOnReplace(bindings []db.Binding, rr *registerRequest) []db.Binding {
	kept := only(bindings, rr.contacts)

	for _, b := range bindings {
		if b.Emergency != rr.emergency {
			kept = append(kept, b)
		}
	}

	return kept
}

// TS 24.229 clause 5.4.8.3
func emergencyDeregistration(rr *registerRequest) *sip.Response {
	if !rr.emergency || !slices.ContainsFunc(rr.contacts, func(c contactRequest) bool { return c.expires == 0 }) {
		return nil
	}

	return sip.NewResponse(rr.req, 501, "")
}

// TS 29.228 clause 6.1.2.1
// TS 29.228 clause 6.5.2.1
func (r *Registrar) assignedSet(ctx context.Context, reg db.Registration, sub *cx.IMSSubscription, data []byte,
	from db.HSS,
) (profileChange, error) {
	var cur db.ImplicitSet

	switch {
	case reg.SetID != 0:
		s, err := r.cfg.DB.GetSet(ctx, reg.SetID)
		if err != nil {
			return profileChange{}, err
		}

		cur = s
	case sub != nil:
		sets, err := r.cfg.DB.FindSets(ctx, identityKeysOf(implicitSet(*sub)))
		if err != nil {
			return profileChange{}, err
		}

		def := defaultIdentity(implicitSet(*sub)).Key

		i := slices.IndexFunc(sets, func(s db.ImplicitSet) bool { return defaultIdentity(s.Identities).Key == def })
		if i < 0 {
			i = slices.IndexFunc(sets, func(s db.ImplicitSet) bool { return s.Unregistered != nil })
		}

		if i >= 0 {
			cur = sets[i]
		}
	}

	next := cur
	next.HSS, next.Unregistered = from, nil

	if sub == nil {
		return profileChange{set: next}, nil
	}

	next.Identities, next.UserData = implicitSet(*sub), data

	return diffProfile(cur.Identities, cur.UserData, next, *sub), nil
}

func (r *Registrar) bind(ctx context.Context, rr *registerRequest, st *state, reg db.Registration,
	initial bool, set *db.ImplicitSet, stale []db.Registration, losing []db.ImplicitSet,
) (*sip.Response, []removal) {
	now := r.clock.Now()
	before := reg
	reg.IMPU = rr.impu
	bindings := st.live(reg.Bindings)

	var deregistered, replaced []db.Binding

	regType := cx.RegistrationTypeReRegistration

	for _, c := range rr.contacts {
		i := bindingIndex(bindings, c)

		if i >= 0 && bindings[i].CallID == rr.callID && bindings[i].CSeq >= int64(rr.cseq) {
			r.log.DebugContext(ctx, "out of order REGISTER", slog.String("impi", rr.impi), slog.String("call-id", rr.callID))
			return sip.NewResponse(rr.req, 500, "Out Of Order"), nil
		}

		event, registeredAt := db.BindingRegistered, now

		if i >= 0 {
			event, registeredAt = db.BindingRefreshed, bindings[i].RegisteredAt

			switch {
			case c.expires == 0:
				deregistered = append(deregistered, bindings[i])
			case c.regID != 0 && !sameFirstHop(bindings[i].Contact.Path, rr.path):
				replaced = append(replaced, bindings[i])
				event, registeredAt = db.BindingRegistered, now
			}

			bindings = append(bindings[:i], bindings[i+1:]...)
		}

		if c.expires == 0 {
			continue
		}

		if event == db.BindingRegistered || rr.initial {
			regType = cx.RegistrationTypeInitial
		}

		params := c.addr.Params.Clone()
		params.Del("expires")

		contact := db.Contact{
			URI: c.addr.URI.String(), Instance: c.instance, RegID: c.regID, Params: params.String(), Path: rr.path,
		}

		bindings = append(bindings, db.Binding{
			Contact:      contact,
			CallID:       rr.callID,
			CSeq:         int64(rr.cseq),
			ExpiresAt:    now.Add(c.expires),
			Event:        event,
			IMPU:         rr.impuKey,
			RegisteredAt: registeredAt,
			Emergency:    rr.emergency,
		})
	}

	reg.Bindings = bindings

	var replacedCalls map[bindingKey]map[*proxy.Dialog]proxy.Side

	if len(replaced) > 0 {
		replacedCalls = make(map[bindingKey]map[*proxy.Dialog]proxy.Side, len(replaced))

		for _, b := range replaced {
			k := bindingKey(b.ID)
			replacedCalls[k] = r.calls.of(k)
		}
	}

	ids := make([]int64, 0, len(stale))
	for _, old := range stale {
		ids = append(ids, old.ID)
	}

	stored, saved, err := r.cfg.DB.SaveAssignment(ctx, *set, reg, ids, losing)
	if err != nil {
		r.log.WarnContext(ctx, "failed to store the registration", slog.String("impi", rr.impi), slog.Any("error", err))
		return retryLater(rr.req), nil
	}

	*set = stored

	rr.event = &registration{reg: saved, impu: rr.impu, regType: regType, req: rr.req}

	for _, c := range rr.contacts {
		if i := bindingIndex(saved.Bindings, c); i >= 0 && c.expires != 0 {
			rr.event.bindings = append(rr.event.bindings, saved.Bindings[i].ID)
		}
	}

	r.noteCauses(ctx, rr.impi, rr.event.bindings)

	if initial {
		r.log.InfoContext(ctx, "registered", slog.String("impi", rr.impi), slog.String("impu", rr.impu))
	} else {
		r.log.DebugContext(ctx, "registration refreshed", slog.String("impi", rr.impi), slog.String("impu", rr.impu))
	}

	var removed []removal

	if len(deregistered) > 0 {
		removed = append(removed, removal{reg: before, bindings: deregistered, event: reginfo.Unregistered})
	}

	if len(replaced) > 0 {
		r.log.InfoContext(ctx, "registration flow replaced", slog.String("impi", rr.impi), slog.String("impu", rr.impu))

		removed = append(removed, removal{reg: before, bindings: replaced, event: reginfo.Unregistered, calls: replacedCalls})
	}

	if expired := without(before.Bindings, st.live(before.Bindings)); len(expired) > 0 {
		removed = append(removed, removal{reg: before, bindings: expired, event: reginfo.Expired})
	}

	return r.ok(ctx, rr, saved, deregistered), removed
}

func (r *Registrar) replaceContacts(ctx context.Context, rr *registerRequest, st *state, keep int64) []removal {
	var removed []removal

	for _, reg := range st.regs {
		if reg.ID == keep || !st.registered(&reg) {
			continue
		}

		live := st.live(reg.Bindings)

		dropped := without(live, keptOnReplace(live, rr))
		if len(dropped) == 0 {
			continue
		}

		rm, deleted, err := r.removeBindings(ctx, st, reg, dropped, reginfo.Unregistered)
		if err != nil {
			r.log.WarnContext(ctx, "failed to store the registration", slog.String("impi", rr.impi), slog.Any("error", err))
		}

		removed = append(removed, rm)

		if deleted {
			r.log.InfoContext(ctx, "registration replaced by a new contact", slog.String("impi", rr.impi), slog.String("impu", reg.IMPU))
		}

		r.afterRemoval(ctx, st, rm, assignAdministrative)
	}

	return removed
}

// TS 24.229 clause 5.4.8.2
func (r *Registrar) unbind(ctx context.Context, rr *registerRequest, st *state, set *db.Registration) *sip.Response {
	removed := normal(st.live(set.Bindings))

	if !rr.star {
		live := removed
		removed = nil

		for _, c := range rr.contacts {
			i := bindingIndex(live, c)
			if i < 0 {
				return noBinding(rr)
			}

			removed = append(removed, live[i])
		}
	}

	for _, b := range removed {
		if b.CallID == rr.callID && b.CSeq >= int64(rr.cseq) {
			r.log.DebugContext(ctx, "out of order REGISTER", slog.String("impi", rr.impi), slog.String("call-id", rr.callID))
			return sip.NewResponse(rr.req, 500, "Out Of Order")
		}
	}

	rm, deleted, err := r.removeBindings(ctx, st, *set, removed, reginfo.Unregistered)
	if err != nil {
		r.log.WarnContext(ctx, "failed to store the registration", slog.String("impi", rr.impi), slog.Any("error", err))
		return retryLater(rr.req)
	}

	rm.byUE = true

	rr.event = &registration{reg: *set, impu: rr.impu, regType: cx.RegistrationTypeDeregistration, req: rr.req, ended: deleted}
	for _, b := range removed {
		rr.event.bindings = append(rr.event.bindings, b.ID)
	}

	r.afterRemoval(ctx, st, rm, assignUserDeregistration)

	if deleted {
		r.log.InfoContext(ctx, "deregistered", slog.String("impi", rr.impi), slog.String("impu", rr.impu))
	} else {
		r.log.InfoContext(ctx, "contacts deregistered", slog.String("impi", rr.impi), slog.String("impu", rr.impu),
			slog.Int("contacts", len(removed)))
	}

	r.releaseCalls(ctx, st, []removal{rm})
	rr.out = r.notifyChange(ctx, rr.impi, change{removed: []removal{rm}})

	return r.ok(ctx, rr, *set, removed)
}

// TS 24.229 clause 5.4.1.2.1
// TS 24.229 clause 5.4.1.2.2
const maxFlowsPerInstance = 4

// TS 24.229 clause 5.4.1.2.1
// TS 24.229 clause 5.4.1.2.2
func (r *Registrar) flowLimit(ctx context.Context, rr *registerRequest) *sip.Response {
	if !rr.flows() || rr.deregister() {
		return nil
	}

	st, err := r.load(ctx, rr.impi)
	if err != nil {
		r.log.WarnContext(ctx, "failed to read the registrations", slog.String("impi", rr.impi), slog.Any("error", err))
		return retryLater(rr.req)
	}

	set := st.set(rr.impuKey)
	if set == nil {
		return nil
	}

	live := st.live(set.Bindings)

	for _, c := range rr.contacts {
		if c.regID == 0 || c.expires == 0 || bindingIndex(live, c) >= 0 {
			continue
		}

		n := 0

		for _, b := range live {
			if b.Contact.Flow() && b.Contact.Instance == c.instance {
				n++
			}
		}

		if n >= maxFlowsPerInstance {
			r.log.InfoContext(ctx, "REGISTER refused: too many registration flows", slog.String("impi", rr.impi),
				slog.String("instance", c.instance), slog.Int("flows", n))

			return sip.NewResponse(rr.req, 403, "Too Many Flows")
		}
	}

	return nil
}

func firstHopLacksOutbound(rr *registerRequest) *sip.Response {
	return sip.NewResponse(rr.req, 439, "")
}

// TS 24.229 clause 5.4.1.2.2
func sameFirstHop(a, b string) bool {
	x, err := sip.ParseAddressList(a)
	if err != nil || len(x) == 0 {
		return false
	}

	y, err := sip.ParseAddressList(b)

	return err == nil && len(y) > 0 && x[0].URI.Equivalent(y[0].URI)
}

func noBinding(rr *registerRequest) *sip.Response {
	return sip.NewResponse(rr.req, 481, "")
}

func (r *Registrar) ok(ctx context.Context, rr *registerRequest, reg db.Registration, removed []db.Binding) *sip.Response {
	res := sip.NewResponse(rr.req, 200, "")

	for _, v := range rr.req.Header.Values("Path") {
		res.Header.Add("Path", v)
	}

	if !rr.deregister() {
		for _, c := range rr.contacts {
			if i := bindingIndex(reg.Bindings, c); i >= 0 && !rr.emergency {
				res.Header.Add("Service-Route", serviceRoute(r.cfg.Name, reg.Bindings[i].ID))
				break
			}
		}

		if uris := associatedURIs(reg.Identities); uris != "" {
			res.Header.Add("P-Associated-URI", uris)
		}
	}

	if rr.flows() && rr.outbound {
		res.Header.Add("Require", "outbound")
	}

	now := r.clock.Now()

	bound, err := r.cfg.DB.ListRegistrationsByIdentity(ctx, rr.impuKey)
	if err != nil {
		r.log.WarnContext(ctx, "failed to list the IMPU's contacts", slog.String("impu", rr.impu), slog.Any("error", err))
	}

	for _, other := range bound {
		for _, b := range listedContacts(rr, other.Bindings, now) {
			expires := int(b.ExpiresAt.Sub(now) / time.Second)

			if ev := rr.event; ev != nil && len(ev.bindings) > 0 && b.ID == ev.bindings[0] {
				ev.expires = expires
			}

			res.Header.Add("Contact", contactValue(b.Contact, expires))
		}
	}

	for _, b := range removed {
		res.Header.Add("Contact", contactValue(b.Contact, 0))
	}

	return res
}

// TS 24.229 clause 5.4.8.2
func listedContacts(rr *registerRequest, bindings []db.Binding, now time.Time) []db.Binding {
	live := liveAt(bindings, now)

	if rr.emergency {
		return only(live, rr.contacts)
	}

	return normal(live)
}

func contactValue(c db.Contact, expires int) string {
	return "<" + c.URI + ">" + c.Params + ";expires=" + strconv.Itoa(expires)
}

func (r *Registrar) cxFailure(ctx context.Context, rr *registerRequest, err error) *sip.Response {
	switch {
	case refused(err):
		r.log.InfoContext(ctx, "HSS refused the user", slog.String("impi", rr.impi), slog.String("impu", rr.impu), slog.Any("error", err))
		return sip.NewResponse(rr.req, 403, "")
	case permanent(err), errors.Is(err, errNoAKAVector):
		r.log.WarnContext(ctx, "Cx request failed", slog.String("impi", rr.impi), slog.String("impu", rr.impu), slog.Any("error", err))
		return sip.NewResponse(rr.req, 500, "")
	default:
		r.log.WarnContext(ctx, "Cx request failed", slog.String("impi", rr.impi), slog.String("impu", rr.impu), slog.Any("error", err))
		return retryLater(rr.req)
	}
}

func retryLater(req *sip.Request) *sip.Response {
	res := sip.NewResponse(req, 500, "")
	res.Header.Add("Retry-After", strconv.Itoa(retryAfter))

	return res
}

func (r *Registrar) foreignIdentity(s cx.IMSSubscription) (string, bool) {
	for _, p := range s.ServiceProfiles {
		for _, id := range p.PublicIdentities {
			if id.Barred || wildcarded(id) {
				continue
			}

			if u, err := sip.ParseURI(id.Identity); err == nil && u.IsSIP() && !r.cfg.Home.Covers(u.Host) {
				return id.Identity, true
			}
		}
	}

	return "", false
}
