package pcscf

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/callrecords"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/ipsec"
	"github.com/ellanetworks/ims/internal/policy"
	"github.com/ellanetworks/ims/internal/regmetrics"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/internal/tracing"
	"github.com/ellanetworks/ims/internal/trust"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/transaction"
	"github.com/ellanetworks/ims/sip/transport"
	"go.opentelemetry.io/otel/trace"
)

const secAgree = "sec-agree"

const MaxConnectionsPerSource = 8

var (
	errNoSecurityAssociation = errors.New("no security association for this flow")
	errUnprotected           = &sip.StatusError{
		StatusCode: 403, Err: errors.New("unprotected request from a UE with security associations"),
	}
	errTemporary = errors.New("request other than REGISTER on a temporary set of security associations")

	errForeignCancel = errors.New("CANCEL from another address than its Via sent-by")

	errNoFlow  = errors.New("no flow to the UE")
	errNoRoute = errors.New("no route to the core")

	errUnregistered = errors.New("initial request from a UE without a registration")

	errIdentities = errors.New("different private user identities in the Authorization header fields")
)

type Config struct {
	Layer      *transaction.Layer
	Proxy      *proxy.Proxy
	Port       uint16
	ICSCFPort  uint16
	ECSCFPort  uint16
	HomeDomain string
	NetworkID  string
	SCSCF      SCSCF
	IPsec      IPsec
	Policy     Policy

	NoAnswer time.Duration

	Registrations RegistrationStore

	Records              *callrecords.Recorder
	RegistrationAttempts *regmetrics.Registrations

	Trust *trust.Domain

	RefusingRegistrations func() bool

	Emergency func() emergency.List
	HomePLMN  func() settings.PLMN

	Fallback transaction.Handler
	Clock    Clock
	Logger   *slog.Logger
}

const tracerName = "github.com/ellanetworks/ims/internal/pcscf"

type PCSCF struct {
	cfg      Config
	log      *slog.Logger
	clock    Clock
	ctx      context.Context
	cancel   context.CancelFunc
	detached tracing.Detached
	sas      *associations
	regs     *registrations
	subs     *subscriptions
	events   *eventDialogs
	policy   *policyClient
}

func New(cfg Config) *PCSCF {
	p := &PCSCF{cfg: cfg, log: cfg.Logger, clock: cfg.Clock}
	p.ctx, p.cancel = context.WithCancel(context.Background())

	if p.log == nil {
		p.log = slog.Default()
	}

	var tp trace.TracerProvider
	if cfg.Layer != nil {
		tp = cfg.Layer.TracerProvider()
	}

	p.detached = tracing.NewDetached(tp, tracerName, "pcscf")

	if p.clock == nil {
		p.clock = systemClock{}
	}

	grace := cfg.IPsec.Grace
	if grace <= 0 {
		grace = DefaultGrace
	}

	p.regs = newRegistrations(p.ctx, cfg.Registrations, p.clock, grace, p.log, p.detached)
	p.subs = newSubscriptions(p)
	p.events = newEventDialogs(p)
	p.policy = newPolicyClient(cfg.Policy, p.log, p.clock.Now)
	p.regs.expired = p.expired
	p.regs.dropped = p.events.dropFlow

	if p.policy != nil {
		cfg.Policy.Backend.Bind(p)
	}

	if cfg.IPsec.Kernel != nil {
		p.sas = newAssociations(p.ctx, cfg.IPsec, p.log, p.detached)

		if cfg.Layer != nil {
			p.sas.closeFlow = cfg.Layer.CloseFlow
		}
	}

	return p
}

func (p *PCSCF) Restore(ctx context.Context) error {
	if p.sas != nil {
		if err := p.sas.restore(ctx); err != nil {
			return err
		}
	}

	expired, lost, err := p.regs.restore(ctx, p.secured)
	if err != nil {
		return fmt.Errorf("restore registrations: %w", err)
	}

	for _, r := range lost {
		p.log.WarnContext(ctx, "registration not restored: its security associations are lost; the UE must register again",
			slog.String("impi", r.IMPI), slog.String("ue", r.UEAddress.String()), slog.Any("contacts", r.Contacts))
	}

	p.restorePolicy(ctx, expired, lost)

	if err := p.subs.restore(ctx); err != nil {
		return fmt.Errorf("restore reg event subscriptions: %w", err)
	}

	if err := p.events.restore(ctx); err != nil {
		return fmt.Errorf("restore dialogs: %w", err)
	}

	for _, r := range lost {
		p.unsubscribeIfIdle(ctx, r.IMPI)
	}

	return nil
}

// TS 24.229 clause 5.2.5.1
// TS 33.203 clause 7.4
// TS 24.229 clause 5.2.6.4.1
func (p *PCSCF) secured(r *db.PCSCFRegistration) bool {
	if !r.Protected {
		return true
	}

	return p.sas != nil && p.sas.hasSets(regKeyOf(r))
}

func (p *PCSCF) Close(ctx context.Context) error {
	stop := context.AfterFunc(ctx, p.cancel)

	if p.policy != nil {
		p.cfg.Policy.Backend.Bind(nil)
	}

	p.subs.close()
	p.events.close()
	p.regs.close()

	if p.policy != nil {
		p.policy.close(ctx)
	}

	if p.sas != nil {
		p.sas.close()
	}

	if !stop() || ctx.Err() != nil {
		p.cancel()
		return ctx.Err()
	}

	return nil
}

func (p *PCSCF) expired(ctx context.Context, r db.PCSCFRegistration) {
	if p.sas != nil {
		p.sas.deregistered(regKeyOf(&r))
	}

	p.endPolicy(ctx, r, policy.TerminationExpired, 0)
}

func (p *PCSCF) anyRegistration(impi string) (db.PCSCFRegistration, bool) {
	return p.regs.forIMPI(impi)
}

// TS 33.203 clause 7.1
func (p *PCSCF) Accept(local, remote netip.AddrPort) bool {
	if p.sas == nil || !p.sas.protected(local.Port()) {
		return true
	}

	_, ok := p.sas.lookup(sip.Flow{Transport: sip.TCP, Local: local, Remote: remote})

	return ok
}

// TS 24.229 clause 4.2A
// RFC 3261 section 17.1.2.2
func (p *PCSCF) Admission(local, remote netip.AddrPort) transport.Admission {
	if local.Port() != p.cfg.Port || p.trusted(remote.Addr()) {
		return transport.Admission{}
	}

	a := transport.Admission{PerSource: MaxConnectionsPerSource, Untrusted: true}

	if p.sas != nil {
		t1 := transaction.DefaultT1
		if p.cfg.Layer != nil {
			t1 = p.cfg.Layer.T1()
		}

		a.IdleTimeout = 2 * 64 * t1
	}

	return a
}

func (p *PCSCF) Filter(m sip.Message) error {
	f := m.Env().Flow

	req, isRequest := m.(*sip.Request)

	if isRequest && req.Method == "CANCEL" && p.ownPort(f.Local.Port()) && !p.trusted(f.Remote.Addr()) &&
		!topViaFrom(req, f.Remote.Addr()) {
		return errForeignCancel
	}

	switch {
	case p.sas == nil:
	case p.sas.protected(f.Local.Port()):
		v, ok := p.sas.lookup(f)
		if !ok {
			if f.Transport == sip.TCP && p.cfg.Layer != nil {
				go p.cfg.Layer.CloseFlow(f)
			}

			return errNoSecurityAssociation
		}

		if v.state == temporary && isRequest && req.Method != "REGISTER" {
			return errTemporary
		}

		if isRequest && f.Transport == sip.UDP {
			protectedRPort(req, v.s.set.Remote.PortS)
		}

		p.sas.received(v.s)
	case isRequest && f.Local.Port() == p.cfg.Port && req.Method != "REGISTER" && p.sas.hasEstablished(f.Remote.Addr().Unmap()):
		return errUnprotected
	}

	if isRequest && p.unregisteredOrigin(req) {
		return errUnregistered
	}

	return nil
}

// TS 24.229 clause 5.2.6.3.1
// TS 24.229 clause 5.2.2
func protectedRPort(req *sip.Request, portUS uint16) {
	via, err := req.Header.TopVia()
	if err != nil {
		return
	}

	if _, ok := via.Params.Get("rport"); !ok {
		return
	}

	via.Params.Set("rport", strconv.Itoa(int(portUS)))
	_ = req.Header.SetTopVia(via)
}

func (p *PCSCF) ResponseFlow(req *sip.Request, res *sip.Response) (sip.Flow, bool, error) {
	if p.sas == nil || !p.sas.protected(req.Flow.Local.Port()) {
		return sip.Flow{}, false, nil
	}

	f, err := p.sas.responseFlow(req.Flow, res)
	if err != nil {
		return sip.Flow{}, false, err
	}

	return f, true, nil
}

func (p *PCSCF) SpanLinks(req *sip.Request) []trace.SpanContext {
	if req.Method != "REGISTER" {
		return p.cfg.Proxy.SpanLinks(req)
	}

	k := regKey{privateIdentity(req), req.Flow.Remote.Addr().Unmap(), registrationFlow(req)}
	if sc := p.regs.cause(k); sc.IsValid() {
		return []trace.SpanContext{sc}
	}

	return nil
}

func (p *PCSCF) HandleRequest(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request) {
	p.signallingRestored(ctx, req)

	if req.Method != "REGISTER" {
		switch top, ok := p.terminatingRoute(req); {
		case toTag(req) != "":
			p.inDialog(ctx, tx, req)
		case ok:
			p.terminating(ctx, tx, req, top)
		case p.fromCore(req):
			p.cfg.Fallback.HandleRequest(ctx, tx, req)
		default:
			p.originating(ctx, tx, req)
		}

		return
	}

	if res := p.cfg.Proxy.Check(req); res != nil {
		p.respond(ctx, tx, res)
		return
	}

	sos := emergency.IsRegistration(req)

	switch {
	case sos && !p.emergencyList().Enabled():
		p.log.WarnContext(ctx, "emergency REGISTER refused: emergency calls are disabled", slog.String("impi", privateIdentity(req)),
			slog.String("source", req.Flow.Remote.String()))
		p.respond(ctx, tx, sip.NewResponse(req, 403, ""))

		return
	case !sos && p.cfg.RefusingRegistrations != nil && p.cfg.RefusingRegistrations():
		p.respond(ctx, tx, sip.NewResponse(req, 305, "Use Proxy"))
		return
	}

	out, _, err := p.cfg.Proxy.Preprocess(req)
	if err != nil {
		p.respond(ctx, tx, sip.NewResponse(req, 400, "Bad Route"))
		return
	}

	r := &registration{
		ue:    req.Flow.Remote.Addr().Unmap(),
		local: req.Flow.Local.Addr().Unmap(),
		impi:  privateIdentity(req),
		flow:  registrationFlow(req),
	}

	if p.sas != nil {
		if v, ok := p.sas.lookup(req.Flow); ok && v.flow == r.flow {
			r.in = &v

			if v.state == temporary {
				p.sas.challengeAnswered(v.s)
			}
		} else if ok {
			p.log.DebugContext(ctx, "REGISTER over another registration flow's security associations", slog.String("impi", r.impi))
		}
	}

	if r.in == nil {
		if other, ok := p.regs.fromSource(req.Flow.Remote); ok && other.IMPI == r.impi && regKeyOf(&other) != r.key() {
			p.log.DebugContext(ctx, "REGISTER for another flow over a registered one", slog.String("impi", r.impi),
				slog.String("source", req.Flow.Remote.String()))
			p.respond(ctx, tx, sip.NewResponse(req, 403, "Flow In Use"))

			return
		}
	}

	if res := p.secAgree(ctx, req, out, r); res != nil {
		if r.in != nil {
			p.sas.failed(r.in.s)
		}

		p.respond(ctx, tx, res)

		return
	}

	fromUE(out)

	r.token = p.regs.token(r.key())
	out.Header.Prepend("Path", "<"+pathURI(r.token, r.local, p.cfg.Port).String()+">")
	addRequestOptionTag(out, "Require", "path")

	if id := cmp.Or(p.cfg.NetworkID, p.cfg.HomeDomain); id != "" {
		out.Header.Set("P-Visited-Network-ID", id)
	}

	p.newChargingVector(req.Flow.Local.Addr()).set(out)

	to := proxy.Target{Flow: sip.Flow{
		Transport: req.Flow.Transport,
		Local:     netip.AddrPortFrom(req.Flow.Local.Addr(), p.cfg.Port),
		Remote:    netip.AddrPortFrom(req.Flow.Local.Addr(), p.cfg.ICSCFPort),
	}}

	err = p.cfg.Proxy.Forward(ctx, tx, out, to, proxy.Options{OnReply: func(ctx context.Context, rep proxy.Reply) proxy.Verdict {
		return p.reply(ctx, tx, req, r, rep)
	}})
	if err == nil || errors.Is(err, proxy.ErrAnswered) {
		return
	}

	code := 500

	if serr, ok := errors.AsType[*sip.StatusError](err); ok {
		code = serr.StatusCode
	}

	p.respond(ctx, tx, sip.NewResponse(req, code, ""))
}

type registration struct {
	ue, local netip.Addr
	impi      string
	flow      flowID
	token     string
	in        *view
	offer     *ipsec.Offer
	client    []sip.SecurityMechanism

	removed *db.PCSCFRegistration
}

func (r *registration) key() regKey {
	return regKey{r.impi, r.ue, r.flow}
}

// TS 24.229 clause 5.1.6.2
func registrationFlow(req *sip.Request) flowID {
	f := flowID{emergency: emergency.IsRegistration(req)}

	contacts, err := req.Header.Contacts()
	if err != nil {
		return f
	}

	for _, c := range contacts {
		if cf := contactFlow(c.Params); cf.outbound() {
			cf.emergency = f.emergency
			return cf
		}
	}

	return f
}

// RFC 5626 section 4.2
// RFC 5626 section 11.1
func contactFlow(params sip.Params) flowID {
	v, ok := params.Get("+sip.instance")
	if !ok {
		return flowID{}
	}

	instance := strings.TrimSuffix(strings.TrimPrefix(sip.Unquote(v), "<"), ">")

	v, ok = params.Get("reg-id")
	if !ok || instance == "" {
		return flowID{}
	}

	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n < 1 {
		return flowID{}
	}

	return flowID{instance: instance, regID: n}
}

func (p *PCSCF) secAgree(ctx context.Context, req, out *sip.Request, r *registration) *sip.Response {
	if _, err := conveyedIdentity(req); errors.Is(err, errIdentities) {
		p.log.DebugContext(ctx, "REGISTER with several private identities", slog.Any("authorization", req.Header.Values("Authorization")))
		return sip.NewResponse(req, 403, "")
	} else if err != nil {
		return sip.NewResponse(req, 400, "Bad Authorization")
	}

	clients, err := req.Header.SecurityMechanisms("Security-Client")
	if err != nil {
		return sip.NewResponse(req, 400, "Bad Security-Client")
	}

	verify, err := req.Header.SecurityMechanisms("Security-Verify")
	if err != nil {
		return sip.NewResponse(req, 400, "Bad Security-Verify")
	}

	offers, skipped, err := ipsec.ParseOffers(clients)
	ipsecOffered := err == nil

	for _, err := range skipped {
		p.log.DebugContext(ctx, "skipped Security-Client mechanism", slog.String("impi", r.impi), slog.Any("error", err))
	}

	if p.sas != nil && r.in == nil && !ipsecOffered {
		p.log.DebugContext(ctx, "REGISTER without IPsec in Security-Client", slog.String("impi", r.impi),
			slog.String("security-client", req.Header.Get("Security-Client")))

		return p.secAgreeRequired(req)
	}

	if ipsecOffered && p.sas != nil {
		o, err := p.cfg.IPsec.Policy.Select(offers)
		if err != nil {
			p.log.DebugContext(ctx, "no acceptable IPsec algorithm", slog.String("impi", r.impi),
				slog.String("security-client", req.Header.Get("Security-Client")))

			return sip.NewResponse(req, 403, "No Acceptable IPsec Algorithm")
		}

		r.offer, r.client = &o, clients
	}

	if r.in != nil && !viaMatches(req, r.ue) {
		p.log.DebugContext(ctx, "protected REGISTER whose Via is not its source address alone", slog.String("impi", r.impi),
			slog.String("source", r.ue.String()), slog.Any("via", req.Header.Values("Via")))

		return sip.NewResponse(req, 403, "")
	}

	integrity := "no"

	switch {
	case r.in == nil:
	case r.in.state == temporary:
		switch {
		case len(verify) == 0 || len(clients) == 0:
			return sip.NewResponse(req, 400, "Missing Security-Verify or Security-Client")
		case !verifies(verify, r.in.server):
			p.log.DebugContext(ctx, "Security-Verify differs from the Security-Server", slog.String("impi", r.impi),
				slog.String("security-verify", req.Header.Get("Security-Verify")), slog.String("security-server", r.in.server.String()))

			return sip.NewResponse(req, 403, "Security Agreement Mismatch")
		case !sameOffers(clients, r.in.client):
			p.log.DebugContext(ctx, "Security-Client differs from the challenged REGISTER's", slog.String("impi", r.impi),
				slog.String("security-client", req.Header.Get("Security-Client")),
				slog.String("challenged", mechanismsString(r.in.client)))

			return sip.NewResponse(req, 403, "Security Agreement Mismatch")
		case r.impi != r.in.impi:
			return sip.NewResponse(req, 403, "")
		}

		if hasChallengeResponse(req) {
			integrity = "yes"
		}

		r.offer, r.client = nil, nil
	default:
		if r.impi != r.in.impi {
			return sip.NewResponse(req, 403, "")
		}

		if r.offer == nil {
			p.log.DebugContext(ctx, "protected REGISTER without Security-Client", slog.String("impi", r.impi))
		}

		if r.in.state == established {
			integrity = "yes"
		}
	}

	out.Header.Del("Security-Client")
	out.Header.Del("Security-Verify")
	removeSecAgree(out, "Require")
	removeSecAgree(out, "Proxy-Require")

	if err := setIntegrityProtected(out, integrity); err != nil {
		return sip.NewResponse(req, 400, "Bad Authorization")
	}

	return nil
}

func (p *PCSCF) reply(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request, r *registration, rep proxy.Reply) proxy.Verdict {
	res := rep.Response

	if res == nil || res.StatusCode < 200 {
		if res == nil && r.in != nil && p.sas != nil {
			p.sas.failed(r.in.s)
		}

		if res != nil {
			toUE(res)
		}

		return proxy.Relay
	}

	keys, keysErr := ipsec.KeysFromChallenge(challengeOf(res))

	toUE(res)

	ended, open := false, false
	if res.IsSuccess() {
		ended = p.registered(ctx, req, res, r)
		open = !ended && p.policy != nil && !emergencyRegistered(req, res) && p.regs.withoutPolicy(r.key())
	}

	relay := func() proxy.Verdict {
		p.logRejectedRegister(ctx, req, res)

		if !open && r.removed == nil {
			return proxy.Relay
		}

		if err := p.cfg.Proxy.Relay(ctx, tx, res); err != nil {
			p.log.DebugContext(ctx, "P-CSCF response failed", slog.String("response", res.StartLine()), slog.Any("error", err))
		}

		if r.removed != nil {
			p.endPolicy(ctx, *r.removed, policy.TerminationLogout, 0)
		}

		if open {
			p.openSignalling(ctx, r.key(), 0)
		}

		return proxy.Hold
	}

	if p.sas == nil {
		return relay()
	}

	switch {
	case res.StatusCode == 401 && r.offer == nil && r.in != nil && r.in.state != temporary:
		p.log.DebugContext(ctx, "re-authentication of a UE that sent no Security-Client", slog.String("impi", r.impi))
		return p.replace(ctx, tx, req, 403)
	case res.StatusCode == 401 && r.offer != nil:
		if keysErr != nil {
			p.log.ErrorContext(ctx, "401 without usable ck and ik", slog.String("impi", r.impi), slog.Any("error", keysErr))
			return p.replace(ctx, tx, req, 500)
		}

		var origin *saSet
		if r.in != nil {
			origin = r.in.s
		}

		s, err := p.sas.challenged(ctx, challenge{
			impi: r.impi, flow: r.flow, local: r.local, ue: r.ue, offer: *r.offer, client: r.client, origin: origin,
		}, keys)
		if err != nil {
			p.log.ErrorContext(ctx, "setting up security associations failed", slog.String("impi", r.impi), slog.Any("error", err))

			if errors.Is(err, errSAConflict) || errors.Is(err, errTooManySAs) {
				return p.replace(ctx, tx, req, 403)
			}

			return p.replace(ctx, tx, req, 500)
		}

		res.Header.Add("Security-Server", s.String())
		addOptionTag(res, "Supported", secAgree)
	case res.IsSuccess() && r.in != nil:
		o := registrationOutcome(req, res)
		o.dereg = o.dereg && ended
		p.sas.registered(ctx, r.in.s, o)
	case r.in != nil && r.in.state == temporary:
		p.sas.failed(r.in.s)
	}

	return relay()
}

func (p *PCSCF) registered(ctx context.Context, req *sip.Request, res *sip.Response, r *registration) bool {
	o := registrationOutcome(req, res)
	impu := registeredIdentity(req)

	existing, known := p.regs.get(r.key())
	_, others := p.regs.forIMPI(r.impi)

	if o.dereg {
		if known {
			delete(existing.Sets, impu)

			if len(existing.Sets) > 0 {
				existing.AssociatedURIs = union(existing.AssociatedURIs, existing.Sets)
				p.regs.save(ctx, existing)

				p.log.DebugContext(ctx, "public identity deregistered", slog.String("impi", r.impi), slog.String("impu", impu))

				return false
			}
		}

		if old, ok := p.regs.remove(ctx, r.key()); ok {
			p.log.DebugContext(ctx, "UE deregistered", slog.String("impi", r.impi), slog.String("ue", r.ue.String()))

			if old.Policy.ID != "" {
				r.removed = &old
			}
		}

		p.unsubscribeIfIdle(ctx, r.impi)

		return true
	}

	if o.lifetime <= 0 {
		return false
	}

	var associated []string

	identities, _ := res.Header.Addresses("P-Associated-URI")
	for _, a := range identities {
		associated = append(associated, a.URI.String())
	}

	reg := db.PCSCFRegistration{
		IMPI:         r.impi,
		Instance:     r.flow.instance,
		RegID:        r.flow.regID,
		FlowToken:    r.token,
		Transport:    string(req.Flow.Transport),
		Protected:    r.in != nil,
		UEAddress:    netip.AddrPortFrom(r.ue, req.Flow.Remote.Port()),
		PCSCFAddress: r.local,
		Sets:         map[string][]string{},
		ServiceRoute: res.Header.Elements("Service-Route"),
		ExpiresAt:    p.clock.Now().Add(o.lifetime),
		Emergency:    emergencyRegistered(req, res),
	}

	if known {
		reg.Contacts = existing.Contacts
		reg.Sets = existing.Sets
		reg.AssociatedURIs = existing.AssociatedURIs
		reg.ExpiresAt = later(reg.ExpiresAt, existing.ExpiresAt)
	}

	requested, _ := req.Header.Contacts()
	for _, c := range requested {
		uri := c.URI.String()
		reg.Contacts = slices.DeleteFunc(reg.Contacts, func(k string) bool { return k == uri })

		if v, ok := c.Params.Get("expires"); !ok || v != "0" {
			reg.Contacts = append(reg.Contacts, uri)
		}
	}

	reg.Sets[impu] = associated
	reg.AssociatedURIs = union(append(slices.Clone(reg.AssociatedURIs), associated...), reg.Sets)

	p.regs.save(ctx, reg)

	if len(associated) == 0 || p.cfg.Layer == nil || reg.Emergency {
		return false
	}

	if !known && (!r.flow.outbound() || !others) {
		p.subs.stop(ctx, r.impi)
	}

	if !p.subs.has(r.impi) {
		p.subs.start(ctx, r.impi)
	}

	return false
}

// TS 24.229 clause 5.2.10.1
// TS 29.214 clause A.4
// TS 29.213 clause B.0
func emergencyRegistered(req *sip.Request, res *sip.Response) bool {
	requested, _ := req.Header.Contacts()
	granted, _ := res.Header.Contacts()

	return slices.ContainsFunc(granted, func(g sip.Address) bool {
		return g.URI.Params.Has("sos") && slices.ContainsFunc(requested, func(c sip.Address) bool {
			return c.URI.String() == g.URI.String()
		})
	})
}

func registeredIdentity(req *sip.Request) string {
	to, err := req.Header.To()
	if err != nil {
		return ""
	}

	return to.URI.String()
}

func union(list []string, sets map[string][]string) []string {
	var out []string

	for _, a := range list {
		if slices.Contains(out, a) {
			continue
		}

		for _, set := range sets {
			if slices.Contains(set, a) {
				out = append(out, a)
				break
			}
		}
	}

	return out
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}

	return b
}

func (p *PCSCF) unsubscribeIfIdle(ctx context.Context, impi string) {
	if _, ok := p.regs.forIMPI(impi); !ok {
		p.subs.stop(ctx, impi)
	}
}

func (p *PCSCF) replace(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request, code int) proxy.Verdict {
	res := sip.NewResponse(req, code, "")
	p.cfg.RegistrationAttempts.Answered(req, res, false)
	p.logRejectedRegister(ctx, req, res)

	if err := p.cfg.Proxy.Relay(ctx, tx, res); err != nil {
		p.log.DebugContext(ctx, "P-CSCF response failed", slog.Int("code", code), slog.Any("error", err))
	}

	return proxy.Hold
}

func (p *PCSCF) HandleCancel(ctx context.Context, tx *transaction.ServerTransaction, cancel *sip.Request) {
	if p.cfg.Proxy.Proxied(tx) {
		p.cfg.Proxy.Cancel(ctx, tx, cancel)
		return
	}

	p.cfg.Fallback.HandleCancel(ctx, tx, cancel)
}

func (p *PCSCF) HandleTransactionError(ctx context.Context, tx *transaction.ServerTransaction, err error) {
	p.cfg.Fallback.HandleTransactionError(ctx, tx, err)
}

func (p *PCSCF) respond(ctx context.Context, tx *transaction.ServerTransaction, res *sip.Response) {
	p.cfg.RegistrationAttempts.Answered(tx.Request(), res, false)
	p.logRejectedRegister(ctx, tx.Request(), res)

	if err := tx.Respond(res); err != nil {
		p.log.DebugContext(ctx, "P-CSCF response failed", slog.String("response", res.StartLine()), slog.Any("error", err))
	}
}

func (p *PCSCF) logRejectedRegister(ctx context.Context, req *sip.Request, res *sip.Response) {
	if req.Method != "REGISTER" || res.StatusCode < 300 || res.StatusCode == 401 {
		return
	}

	p.log.InfoContext(ctx, "REGISTER rejected", slog.String("impi", privateIdentity(req)), slog.String("source", req.Flow.Remote.String()),
		slog.Int("status", res.StatusCode), slog.String("reason", res.Reason))
}

func setIntegrityProtected(req *sip.Request, value string) error {
	values := req.Header.Values("Authorization")

	auths := make([]string, 0, len(values))

	for _, v := range values {
		a, err := sip.ParseAuth(v)
		if err != nil {
			return err
		}

		a.Params.Del("integrity-protected")
		a.Params.Set("integrity-protected", sip.Quote(value))
		auths = append(auths, a.String())
	}

	req.Header.Del("Authorization")

	for _, a := range auths {
		req.Header.Add("Authorization", a)
	}

	return nil
}

// TS 24.229 clause 5.2.2.2
// TS 33.203 clause 7.4.2a
func conveyedIdentity(req *sip.Request) (string, error) {
	var impi string

	for _, v := range req.Header.Values("Authorization") {
		a, err := sip.ParseAuth(v)
		if err != nil {
			return "", err
		}

		if !strings.EqualFold(a.Scheme, "Digest") {
			continue
		}

		u, _ := a.Params.Get("username")

		switch u = sip.Unquote(u); {
		case u == "":
		case impi == "":
			impi = u
		case u != impi:
			return "", errIdentities
		}
	}

	return impi, nil
}

func privateIdentity(req *sip.Request) string {
	impi, err := conveyedIdentity(req)
	if err != nil {
		return ""
	}

	if impi != "" {
		return impi
	}

	to, err := req.Header.To()
	if err != nil {
		return ""
	}

	u := to.URI
	if u.User == "" {
		return u.Host
	}

	return u.User + "@" + u.Host
}

func hasChallengeResponse(req *sip.Request) bool {
	for _, v := range req.Header.Values("Authorization") {
		a, err := sip.ParseAuth(v)
		if err != nil || !strings.EqualFold(a.Scheme, "Digest") {
			continue
		}

		if r, ok := a.Params.Get("response"); ok && sip.Unquote(r) != "" {
			return true
		}
	}

	return false
}

func verifies(verify []sip.SecurityMechanism, server sip.SecurityMechanism) bool {
	want, err := ipsec.ParseOffer(server)
	if err != nil {
		return false
	}

	n := 0

	for _, m := range verify {
		if !strings.EqualFold(m.Name, ipsec.Mechanism) {
			continue
		}

		got, err := ipsec.ParseOffer(m)
		if err != nil || got != want {
			return false
		}

		n++
	}

	return n == 1
}

func topViaFrom(req *sip.Request, source netip.Addr) bool {
	via, err := req.Header.TopVia()
	if err != nil {
		return false
	}

	a, ok := via.Addr()

	return ok && a.Unmap() == source.Unmap()
}

func viaMatches(req *sip.Request, source netip.Addr) bool {
	vias, err := req.Header.Vias()
	if err != nil || len(vias) != 1 {
		return false
	}

	a, ok := vias[0].Addr()

	return ok && a.Unmap() == source
}

func sameOffers(a, b []sip.SecurityMechanism) bool {
	x, xSkipped, _ := ipsec.ParseOffers(a)
	y, ySkipped, _ := ipsec.ParseOffers(b)

	if len(x) != len(y) || len(xSkipped) != len(ySkipped) {
		return false
	}

	n := make(map[ipsec.Offer]int, len(x))
	for _, o := range x {
		n[o]++
	}

	for _, o := range y {
		if n[o] == 0 {
			return false
		}

		n[o]--
	}

	return true
}

func mechanismsString(ms []sip.SecurityMechanism) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = m.String()
	}

	return strings.Join(parts, ", ")
}

func challengeOf(res *sip.Response) sip.Auth {
	for _, v := range res.Header.Values("WWW-Authenticate") {
		if a, err := sip.ParseAuth(v); err == nil && a.Params.Has("ck") {
			return a
		}
	}

	return sip.Auth{}
}

type outcome struct {
	lifetime time.Duration
	dereg    bool
}

func registrationOutcome(req *sip.Request, res *sip.Response) outcome {
	if strings.TrimSpace(req.Header.Get("Contact")) == "*" {
		return outcome{dereg: true}
	}

	requested, err := req.Header.Contacts()
	if err != nil || len(requested) == 0 {
		return outcome{}
	}

	granted, _ := res.Header.Contacts()

	var (
		longest uint64
		matched bool
	)

	for _, g := range granted {
		if !slices.ContainsFunc(requested, func(c sip.Address) bool {
			return c.URI.String() == g.URI.String() && contactFlow(c.Params) == contactFlow(g.Params)
		}) {
			continue
		}

		v, _ := g.Params.Get("expires")
		if n, err := parseSeconds(v); err == nil {
			matched = true
			longest = max(longest, n)
		}
	}

	if !matched {
		for _, c := range requested {
			v, ok := c.Params.Get("expires")
			if !ok {
				v = req.Header.Get("Expires")
			}

			if n, err := parseSeconds(v); err == nil {
				matched = true
				longest = max(longest, n)
			}
		}
	}

	return outcome{lifetime: time.Duration(longest) * time.Second, dereg: matched && longest == 0}
}

func parseSeconds(s string) (uint64, error) {
	var n uint64

	if s == "" || len(s) > 10 {
		return 0, errors.New("bad seconds")
	}

	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errors.New("bad seconds")
		}

		n = n*10 + uint64(c-'0')
	}

	return n, nil
}

// RFC 3329 section 2.3.1
func (p *PCSCF) secAgreeRequired(req *sip.Request) *sip.Response {
	code := 421

	for _, name := range []string{"Require", "Proxy-Require", "Supported"} {
		if slices.ContainsFunc(req.Header.Elements(name), func(t string) bool { return strings.EqualFold(t, secAgree) }) {
			code = 494
		}
	}

	res := sip.NewResponse(req, code, "")

	for _, m := range p.cfg.IPsec.Policy.Mechanisms() {
		res.Header.Add("Security-Server", m.String())
	}

	res.Header.Add("Require", secAgree)

	return res
}

func removeSecAgree(req *sip.Request, name string) {
	var kept []string

	for _, t := range req.Header.Elements(name) {
		if !strings.EqualFold(t, secAgree) {
			kept = append(kept, t)
		}
	}

	req.Header.Del(name)

	if len(kept) > 0 {
		req.Header.Add(name, strings.Join(kept, ", "))
	}
}

func addRequestOptionTag(req *sip.Request, name, tag string) {
	for _, t := range req.Header.Elements(name) {
		if strings.EqualFold(t, tag) {
			return
		}
	}

	req.Header.Add(name, tag)
}

func addOptionTag(res *sip.Response, name, tag string) {
	for _, t := range res.Header.Elements(name) {
		if strings.EqualFold(t, tag) {
			return
		}
	}

	res.Header.Add(name, tag)
}

// TS 24.229 clause 5.2.1
// RFC 3325
// RFC 3329 section 2.3.1
// TS 24.229 clause 5.2.6.4.2
// RFC 5009 section 8.1
// TS 24.229 clause 4.4.6
// TS 24.229 clause 5.1
func fromUE(req *sip.Request) {
	pani := ueAccessNetworkInfo(req.Header)
	early := earlyMediaSupported(req.Header) && slices.Contains([]string{"INVITE", "PRACK", "UPDATE"}, req.Method)
	priority := req.Header.Values("Resource-Priority")

	trust.StripRequest(req)
	dropFromAll(req.Header.Del)
	stripSecAgree(req)
	removeLocationSource(req)

	for _, name := range []string{"P-Preferred-Identity", "P-Visited-Network-ID", "Path"} {
		req.Header.Del(name)
	}

	for _, v := range pani {
		req.Header.Add("P-Access-Network-Info", v)
	}

	if early {
		req.Header.Add("P-Early-Media", sip.EarlyMediaSupported)
	}

	for _, v := range priority {
		req.Header.Add("Resource-Priority", v)
	}
}

// TS 24.229 clause 5.2.1
// TS 24.229 clause 5.2.6.4.4
// TS 24.229 clause 5.2.6.4.2
// TS 24.229 clause 4.4.7
// TS 24.229 clause 4.4.6
func fromUEResponse(res *sip.Response) {
	pani := ueAccessNetworkInfo(res.Header)
	reasons := res.Header.Values("Reason")
	priority := res.Header.Values("Resource-Priority")

	trust.StripResponse(res)
	dropFromAll(res.Header.Del)
	res.Header.Del("P-Preferred-Identity")

	for _, v := range pani {
		res.Header.Add("P-Access-Network-Info", v)
	}

	for _, v := range reasons {
		res.Header.Add("Reason", v)
	}

	for _, v := range priority {
		res.Header.Add("Resource-Priority", v)
	}
}

func ueAccessNetworkInfo(h sip.Header) []string {
	var out []string

	for _, v := range h.Elements("P-Access-Network-Info") {
		if _, ps, err := sip.ParseTokenParams(v); err == nil && !ps.Has("network-provided") {
			out = append(out, v)
		}
	}

	return out
}

func toUE(res *sip.Response) {
	trust.StripResponse(res)
	dropFromAll(res.Header.Del)

	if res.StatusCode == 401 {
		removeAKAKeys(res)
	}
}

func removeAKAKeys(res *sip.Response) {
	values := res.Header.Values("WWW-Authenticate")
	res.Header.Del("WWW-Authenticate")

	for _, v := range values {
		a, err := sip.ParseAuth(v)
		if err != nil {
			continue
		}

		a.Params.Del("ck")
		a.Params.Del("ik")
		res.Header.Add("WWW-Authenticate", a.String())
	}
}
