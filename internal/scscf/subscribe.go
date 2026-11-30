package scscf

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/core/diameter/cx"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/dialog"
	"github.com/ellanetworks/ims/sip/reginfo"
)

const (
	defaultSubscriptionExpires = 3761 * time.Second
	maxSubscriptionExpires     = 1000000 * time.Second
)

func IsRegEvent(req *sip.Request) bool {
	e, ok, err := req.Header.Event()

	return ok && err == nil && e.Type() == "reg"
}

func (r *Registrar) Subscribe(ctx context.Context, req *sip.Request, routes []sip.URI, respond func(*sip.Response)) {
	ctx, done, ok := r.begin(ctx)
	if !ok {
		respond(retryLater(req))
		return
	}

	defer done()

	to, err := req.Header.To()
	if err != nil {
		respond(sip.NewResponse(req, 400, "Bad To"))
		return
	}

	var (
		res *sip.Response
		out []*outgoing
	)

	if to.Tag() != "" {
		res, out = r.resubscribe(ctx, req)
	} else {
		res, out = r.subscribe(ctx, req, routes)
	}

	respond(res)
	r.send(ctx, out)
}

type subscribeRequest struct {
	req        *sip.Request
	key        string
	impi       string
	subscriber db.Subscriber
	expires    time.Duration
}

func (r *Registrar) subscribe(ctx context.Context, req *sip.Request, routes []sip.URI) (*sip.Response, []*outgoing) {
	if !req.URI.IsSIP() && !req.URI.IsTel() {
		return sip.NewResponse(req, 416, ""), nil
	}

	sr, res := r.authorize(ctx, req, routes)
	if res != nil {
		return res, nil
	}

	expires, res := subscriptionExpires(req)
	if res != nil {
		return res, nil
	}

	sr.expires = expires

	if err := r.lock(ctx, sr.impi); err != nil {
		return retryLater(req), nil
	}

	defer r.unlock(sr.impi)

	st, err := r.load(ctx, sr.impi)
	if err != nil {
		r.log.WarnContext(ctx, "failed to read the registrations", slog.String("impi", sr.impi), slog.Any("error", err))
		return retryLater(req), nil
	}

	if !st.normallyRegistered(st.set(sr.key)) {
		return sip.NewResponse(req, 480, ""), nil
	}

	res = sip.NewResponse(req, 200, "")
	_ = res.Header.SetToTag(sip.NewTag())
	res.Header.Add("Expires", strconv.FormatInt(int64(expires/time.Second), 10))
	res.Header.Add("Contact", contactURI(req.Flow.Local, req.Flow.Transport))

	d, err := dialog.NewUAS(req, res)
	if err != nil {
		return sip.NewResponse(req, 400, "No Dialog"), nil
	}

	snap, err := json.Marshal(d.Snapshot())
	if err != nil {
		return retryLater(req), nil
	}

	id := d.ID()
	s := db.RegSubscription{
		IMPI:         sr.impi,
		IMPU:         receivedIdentity(req.URI),
		Subscriber:   sr.subscriber,
		CallID:       id.CallID,
		LocalTag:     id.LocalTag,
		RemoteTag:    id.RemoteTag,
		RemoteTarget: d.RemoteTarget().String(),
		Dialog:       snap,
		Version:      -1,
		ExpiresAt:    st.now.Add(expires),
		ICID:         icidOf(req.Header),
	}

	subState := activeState(s.ExpiresAt, st.now)
	if expires == 0 {
		subState = "terminated;reason=" + reasonTimeout
	}

	o, err := r.newNotify(ctx, st, &s, nil, subState)
	if err != nil {
		r.log.WarnContext(ctx, "failed to build a NOTIFY", slog.String("impi", sr.impi), slog.Any("error", err))
		return sip.NewResponse(req, 500, ""), nil
	}

	if expires == 0 {
		o.final = true
		return res, []*outgoing{o}
	}

	r.replaceDuplicates(ctx, s)

	if s.ID, err = r.cfg.DB.PutRegSubscription(ctx, s); err != nil {
		r.log.WarnContext(ctx, "failed to store a reg event subscription", slog.String("impi", sr.impi), slog.Any("error", err))
		return retryLater(req), nil
	}

	o.subID = s.ID

	r.log.DebugContext(ctx, "subscribed to reg event", slog.String("impi", sr.impi), slog.String("impu", s.IMPU),
		slog.String("subscriber", string(sr.subscriber)))

	return res, []*outgoing{o}
}

// TS 24.229 clause 5.4.2.1.1
// TS 24.229 clause 5.7.1.1
// TS 23.003 clause 13.4
// RFC 3261 section 19.1.6
func subscribed(regs []db.Registration, keys []string) (string, []db.Registration) {
	for _, k := range keys {
		var held []db.Registration

		for _, reg := range regs {
			if slices.ContainsFunc(reg.Identities, func(id db.PublicIdentity) bool { return id.Key == k }) {
				held = append(held, reg)
			}
		}

		if len(held) > 0 {
			return k, held
		}
	}

	return keys[0], nil
}

func (r *Registrar) authorize(ctx context.Context, req *sip.Request, routes []sip.URI,
) (*subscribeRequest, *sip.Response) {
	if accept := req.Header.Values("Accept"); len(accept) > 0 && !accepts(req.Header.Elements("Accept")) {
		res := sip.NewResponse(req, 406, "")
		res.Header.Add("Accept", reginfo.ContentType)

		return nil, res
	}

	keys := identityKeys(req.URI, r.cfg.Home)

	all, err := r.cfg.DB.ListRegistrationsByIdentities(ctx, keys)
	if err != nil {
		r.log.WarnContext(ctx, "failed to read the registrations", slog.String("impu", req.URI.String()), slog.Any("error", err))
		return nil, retryLater(req)
	}

	key, regs := subscribed(all, keys)

	now := r.clock.Now()

	if fromEmergencyContact(req, regs, now) {
		r.log.InfoContext(ctx, "reg event SUBSCRIBE from an emergency contact refused", slog.String("impu", req.URI.String()))
		return nil, sip.NewResponse(req, 489, "")
	}

	registered := false

	for _, reg := range regs {
		registered = registered || len(normal(liveAt(reg.Bindings, now))) > 0
	}

	if !registered {
		return nil, sip.NewResponse(req, 480, "")
	}

	asserted, err := req.Header.Addresses("P-Asserted-Identity")
	if err != nil {
		return nil, sip.NewResponse(req, 400, "Bad P-Asserted-Identity")
	}

	for _, a := range asserted {
		for _, reg := range regs {
			for _, b := range normal(liveAt(reg.Bindings, now)) {
				if pathHolds(b.Contact.Path, a.URI) {
					return &subscribeRequest{req: req, key: key, impi: reg.IMPI, subscriber: db.SubscriberPCSCF}, nil
				}
			}
		}
	}

	if impi, ok := r.asSubscriber(ctx, req, regs, asserted, now); ok {
		return &subscribeRequest{req: req, key: key, impi: impi, subscriber: db.SubscriberAS}, nil
	}

	if impi, ok := serviceRouteUser(regs, routes); ok {
		regs = slices.DeleteFunc(slices.Clone(regs), func(reg db.Registration) bool { return reg.IMPI != impi })
	}

	for _, a := range asserted {
		for _, reg := range regs {
			if r.ownedBy(ctx, reg.IMPI, identityKey(a.URI)) {
				return &subscribeRequest{req: req, key: key, impi: reg.IMPI, subscriber: db.SubscriberUE}, nil
			}
		}
	}

	r.log.DebugContext(ctx, "reg event SUBSCRIBE from an unauthorised identity", slog.String("impu", req.URI.String()),
		slog.Any("p-asserted-identity", req.Header.Values("P-Asserted-Identity")))

	return nil, sip.NewResponse(req, 403, "")
}

// TS 24.229 clause 4.4
// TS 24.229 clause 5.4.2.1.1
// TS 24.229 clause 5.7.1.1
// RFC 3325 section 4
func (r *Registrar) asSubscriber(ctx context.Context, req *sip.Request, regs []db.Registration, asserted []sip.Address,
	now time.Time,
) (string, bool) {
	if len(asserted) == 0 || !r.trusted(req.Flow.Remote.Addr()) {
		return "", false
	}

	for _, reg := range regs {
		if len(normal(liveAt(reg.Bindings, now))) == 0 {
			continue
		}

		for _, a := range asserted {
			if r.listsAS(ctx, reg.IMPI, a.URI) {
				return reg.IMPI, true
			}
		}
	}

	return "", false
}

// TS 24.229 clause 5.4.8.6
func fromEmergencyContact(req *sip.Request, regs []db.Registration, now time.Time) bool {
	contacts, err := req.Header.Contacts()
	if err != nil {
		return false
	}

	for _, c := range contacts {
		if c.URI.Params.Has("sos") {
			return true
		}

		for _, reg := range regs {
			for _, b := range emergencyOnes(liveAt(reg.Bindings, now)) {
				if u, err := sip.ParseURI(b.Contact.URI); err == nil && sameAddress(u, c.URI) {
					return true
				}
			}
		}
	}

	return false
}

func sameAddress(a, b sip.URI) bool {
	return strings.EqualFold(a.User, b.User) && strings.EqualFold(a.Host, b.Host) && a.Port == b.Port
}

// RFC 3261 section 19.1.4
// TS 29.228 clause B.2.2
func (r *Registrar) listsAS(ctx context.Context, impi string, u sip.URI) bool {
	if !u.IsSIP() {
		return false
	}

	regs, err := r.cfg.DB.ListRegistrationsByIMPI(ctx, impi)
	if err != nil {
		return false
	}

	for _, reg := range regs {
		sub, err := cx.ParseUserData(reg.UserData)
		if err != nil {
			continue
		}

		for _, p := range sub.ServiceProfiles {
			for _, c := range p.InitialFilterCriteria {
				if as, err := sip.ParseURI(c.ApplicationServer.ServerName); err == nil && as.Equivalent(u) {
					return true
				}
			}
		}
	}

	return false
}

func serviceRouteUser(regs []db.Registration, routes []sip.URI) (string, bool) {
	for _, u := range routes {
		id, ok := strings.CutPrefix(u.User, "orig-")
		if !ok {
			continue
		}

		bindingID, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			continue
		}

		for _, reg := range regs {
			for _, b := range reg.Bindings {
				if b.ID == bindingID {
					return reg.IMPI, true
				}
			}
		}
	}

	return "", false
}

func accepts(types []string) bool {
	for _, t := range types {
		mt, _, _ := strings.Cut(t, ";")

		switch strings.ToLower(strings.TrimSpace(mt)) {
		case reginfo.ContentType, "application/*", "*/*":
			return true
		}
	}

	return false
}

func pathHolds(path string, u sip.URI) bool {
	if path == "" {
		return false
	}

	entries, err := sip.ParseAddressList(path)
	if err != nil {
		return false
	}

	for _, e := range entries {
		if e.URI.Equivalent(u) {
			return true
		}
	}

	return false
}

func (r *Registrar) ownedBy(ctx context.Context, impi, key string) bool {
	regs, err := r.cfg.DB.ListRegistrationsByIMPI(ctx, impi)
	if err != nil {
		return false
	}

	for _, reg := range regs {
		for _, id := range reg.Identities {
			if id.Key == key && !id.Barred {
				return true
			}
		}
	}

	return false
}

func subscriptionExpires(req *sip.Request) (time.Duration, *sip.Response) {
	if !req.Header.Has("Expires") {
		return defaultSubscriptionExpires, nil
	}

	v, err := req.Header.Expires()
	if err != nil {
		return 0, sip.NewResponse(req, 400, "Bad Expires")
	}

	return min(time.Duration(v)*time.Second, maxSubscriptionExpires), nil
}

func (r *Registrar) replaceDuplicates(ctx context.Context, s db.RegSubscription) {
	subs, err := r.cfg.DB.ListRegSubscriptions(ctx, s.IMPI)
	if err != nil {
		return
	}

	target, err := sip.ParseURI(s.RemoteTarget)
	if err != nil {
		return
	}

	for _, old := range subs {
		u, err := sip.ParseURI(old.RemoteTarget)
		if err != nil || old.Subscriber != s.Subscriber || identityKeyOf(old.IMPU) != identityKeyOf(s.IMPU) || !u.Equivalent(target) {
			continue
		}

		r.log.DebugContext(ctx, "reg event subscription replaced", slog.String("impi", s.IMPI), slog.String("impu", s.IMPU))
		r.dropSubscription(ctx, old)
	}
}

func (r *Registrar) resubscribe(ctx context.Context, req *sip.Request) (*sip.Response, []*outgoing) {
	id := dialog.RequestID(req)

	s, err := r.cfg.DB.GetRegSubscription(ctx, id.CallID, id.LocalTag, id.RemoteTag)

	switch {
	case errors.Is(err, db.ErrNotFound):
		return sip.NewResponse(req, 481, ""), nil
	case err != nil:
		return retryLater(req), nil
	}

	expires, res := subscriptionExpires(req)
	if res != nil {
		return res, nil
	}

	if err := r.lock(ctx, s.IMPI); err != nil {
		return retryLater(req), nil
	}

	defer r.unlock(s.IMPI)

	if s, err = r.cfg.DB.GetRegSubscriptionByID(ctx, s.ID); err != nil {
		return sip.NewResponse(req, 481, ""), nil
	}

	d, err := restoreDialog(s.Dialog)
	if err != nil {
		r.log.WarnContext(ctx, "invalid stored dialog", slog.String("impi", s.IMPI), slog.Any("error", err))
		return sip.NewResponse(req, 481, ""), nil
	}

	if err := d.ReceiveRequest(req); err != nil {
		code := 400
		if serr, ok := errors.AsType[*sip.StatusError](err); ok {
			code = serr.StatusCode
		}

		return sip.NewResponse(req, code, ""), nil
	}

	st, err := r.load(ctx, s.IMPI)
	if err != nil {
		return retryLater(req), nil
	}

	res = sip.NewResponse(req, 200, "")
	res.Header.Add("Expires", strconv.FormatInt(int64(expires/time.Second), 10))
	res.Header.Add("Contact", contactURI(req.Flow.Local, req.Flow.Transport))
	d.PrepareResponse(req, res)

	if s.Dialog, err = json.Marshal(d.Snapshot()); err != nil {
		return retryLater(req), nil
	}

	s.RemoteTarget = d.RemoteTarget().String()
	s.ExpiresAt = st.now.Add(expires)

	subState := activeState(s.ExpiresAt, st.now)
	if expires == 0 {
		subState = "terminated;reason=" + reasonTimeout

		r.log.DebugContext(ctx, "unsubscribed from reg event", slog.String("impi", s.IMPI), slog.String("impu", s.IMPU))
	}

	var out []*outgoing
	if o := r.buildNotify(ctx, st, s, nil, subState); o != nil {
		out = append(out, o)
	}

	return res, out
}
