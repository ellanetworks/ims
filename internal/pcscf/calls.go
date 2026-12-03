package pcscf

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/netip"
	"slices"
	"strings"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/trust"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/transaction"
	"go.opentelemetry.io/otel/trace"
)

type call struct {
	ue proxy.Side

	icid string

	policy *callPolicy

	rec   *callRecord
	impi  string
	owner regKey
	lent  string

	invite trace.SpanContext
}

func callOf(d *proxy.Dialog) *call {
	if d == nil {
		return nil
	}

	c, _ := d.Value().(*call)

	return c
}

// TS 24.229 clause 5.2.6.2
func (p *PCSCF) terminatingRoute(req *sip.Request) (sip.URI, bool) {
	routes, err := req.Header.Routes()
	if err != nil || len(routes) == 0 || !p.cfg.Proxy.IsLocal(routes[0].URI) {
		return sip.URI{}, false
	}

	top := routes[0].URI

	return top, top.User != "" && p.towardUE([]sip.URI{top})
}

// TS 24.229 clause 5.2.6.3.2A
func (p *PCSCF) unregisteredOrigin(req *sip.Request) bool {
	if req.Method == "REGISTER" || req.Method == "ACK" || req.Method == "CANCEL" || toTag(req) != "" {
		return false
	}

	if !p.ownPort(req.Flow.Local.Port()) || req.Flow.Local.Port() == p.cfg.Port && p.trusted(req.Flow.Remote.Addr()) {
		return false
	}

	_, ok := p.ueRegistration(req)

	return !ok && !p.unregisteredEmergency(req)
}

// TS 24.229 clause 5.2.6.3.3
// TS 24.229 clause 5.2.6.3.7
// TS 24.229 clause 5.2.6.3.11
// TS 24.229 clause 5.2.10.3
// TS 24.229 clause 5.2.10.4
func (p *PCSCF) originating(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request) {
	reg, ok := p.ueRegistration(req)
	if !ok && p.unregisteredEmergency(req) {
		p.unregisteredCall(ctx, tx, req)
		return
	}

	if !ok {
		p.log.DebugContext(ctx, "initial request from an unregistered UE", slog.String("method", req.Method),
			slog.String("source", req.Flow.Remote.String()))
		p.respond(ctx, tx, sip.NewResponse(req, 403, ""))

		return
	}

	switch req.Method {
	case "UPDATE":
		p.respond(ctx, tx, sip.NewResponse(req, 403, "Target refresh outside dialog not allowed"))
		return
	case "BYE", "PRACK":
		p.respond(ctx, tx, sip.NewResponse(req, 403, "Originating subsequent requests outside dialog not allowed"))
		return
	}

	preferred, _ := req.Header.Addresses("P-Preferred-Identity")
	asserted := assertedIdentities(preferred, reg.AssociatedURIs)

	cv := p.newChargingVector(req.Flow.Local.Addr())
	rec := p.attempt(req, reg.IMPI, asserted, cv.icid)

	refuse := func(res *sip.Response) {
		rec.rejecting(tx, res.StatusCode)
		p.respond(ctx, tx, res)
	}

	reject := func(res *sip.Response) {
		refuse(res)
		rec.closed(tx)
	}

	if res := p.cfg.Proxy.Check(req); res != nil {
		reject(res)
		return
	}

	out, _, err := p.cfg.Proxy.Preprocess(req)
	if err != nil {
		reject(sip.NewResponse(req, 400, "Bad Route"))
		return
	}

	res, sos := p.emergencyRequest(ctx, req, out, reg)
	if sos != nil {
		rec.emergency(sos.URN)
	}

	if res != nil {
		reject(res)
		return
	}

	if sos == nil && !out.Header.Has("Route") && p.cfg.Proxy.IsLocal(out.URI) {
		p.cfg.Fallback.HandleRequest(ctx, tx, req)
		return
	}

	rec.open()

	if len(asserted) == 0 {
		p.log.WarnContext(ctx, "registration without public identities", slog.String("impi", reg.IMPI))
		reject(sip.NewResponse(req, 403, ""))

		return
	}

	var to proxy.Target

	if sos != nil {
		asserted = emergencyIdentities(asserted, reg.AssociatedURIs)
		cv.origIOI = ""
		to = p.toECSCF(out, req.Flow.Local.Addr(), *sos, req.Flow.Transport)
	} else {
		var ok bool
		if to, ok = p.serviceRouteTarget(ctx, req, out, reg, reject); !ok {
			return
		}
	}

	fromUE(out)

	for _, a := range asserted {
		out.Header.Add("P-Asserted-Identity", "<"+a+">")
	}

	cv.set(out)

	var dialog *proxy.Dialog

	opts := proxy.Options{OnReply: func(ctx context.Context, rep proxy.Reply) proxy.Verdict {
		priority := false

		if res := rep.Response; res != nil {
			priority = rep.Err == nil && p.fromNetwork(dialog, res)

			toUEResponse(res)

			if res.StatusCode == 180 {
				rec.alerted()
			}
		}

		return p.mediaReply(ctx, tx, dialog, rep, true, priority)
	}}

	switch out.Method {
	case "INVITE":
		c := &call{ue: proxy.Caller, icid: cv.icid, policy: p.newCallPolicy(regKeyOf(&reg), asserted, ""), rec: rec, owner: regKeyOf(&reg)}
		c.invite = trace.SpanContextFromContext(ctx)

		opts.NoAnswer = p.cfg.NoAnswer
		dialog = p.cfg.Proxy.NewDialog(proxy.DialogConfig{
			Value: c, Target: p.dialogTarget(proxy.Caller, reg.FlowToken, req.Flow.Local.Addr()), OnEvent: p.callEvent(c),
		})
		c.policy.attach(c, dialog)
		opts.Dialog = dialog

		if sos != nil {
			c.policy.emergency(sos.URN)

			if v, ok := networkPANI(p.locate(ctx, c, dialog)); ok {
				out.Header.Add("P-Access-Network-Info", v)
			}
		}

		fallthrough
	case "SUBSCRIBE", "REFER":
		opts.RecordRoute = &proxy.RecordRoute{User: reg.FlowToken, Double: true, UpstreamParams: sip.Params{{Name: ueFacing}}}
		if contactParam(req, "ob") {
			opts.RecordRoute.Params.Set("ob", "")
		}
	}

	if out.Method == "SUBSCRIBE" || out.Method == "REFER" {
		p.events.subscribing(out, reg.IMPI, reg.FlowToken, cv.icid)

		onReply := opts.OnReply
		opts.OnReply = func(ctx context.Context, rep proxy.Reply) proxy.Verdict {
			if rep.Response != nil {
				p.events.answered(ctx, out, rep.Response)
			}

			return onReply(ctx, rep)
		}
	}

	if !p.forward(ctx, tx, req, out, to, opts, refuse) {
		rec.closed(tx)
	}
}

// TS 24.229 clause 5.2.6.3.3
func (p *PCSCF) serviceRouteTarget(ctx context.Context, req, out *sip.Request, reg db.PCSCFRegistration,
	reject func(*sip.Response),
) (proxy.Target, bool) {
	if len(reg.ServiceRoute) == 0 {
		reject(sip.NewResponse(req, 403, "No Service-Route"))
		return proxy.Target{}, false
	}

	serviceRoute, err := sip.ParseAddressList(strings.Join(reg.ServiceRoute, ", "))
	if err != nil {
		p.log.WarnContext(ctx, "unusable Service-Route", slog.String("impi", reg.IMPI), slog.Any("error", err))
		reject(sip.NewResponse(req, 500, ""))

		return proxy.Target{}, false
	}

	if routes, err := out.Header.Routes(); err != nil || !sameRoutes(routes, serviceRoute) {
		if len(routes) > 0 {
			p.log.DebugContext(ctx, "preloaded routes replaced by the Service-Route", slog.String("impi", reg.IMPI),
				slog.Any("route", out.Header.Values("Route")))
		}

		setRoutes(out, serviceRoute)
	}

	to, ok := p.target(serviceRoute[0].URI, req.Flow.Local.Addr())
	if !ok {
		p.log.WarnContext(ctx, "no route to the Service-Route", slog.String("route", reg.ServiceRoute[0]))
		reject(sip.NewResponse(req, 503, ""))

		return proxy.Target{}, false
	}

	return to, true
}

// TS 24.229 clause 5.2.6.4.3
// TS 24.229 clause 5.2.6.4.7
func (p *PCSCF) terminating(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request, top sip.URI) {
	refuse := func(res *sip.Response) {
		p.cfg.Records.RejectingRequest(req, res.StatusCode, tx.ToTag())
		p.respond(ctx, tx, res)
	}

	if !p.fromCore(req) {
		p.log.WarnContext(ctx, "request toward a UE from outside the core", slog.String("method", req.Method),
			slog.String("source", req.Flow.Remote.String()), slog.String("local", req.Flow.Local.String()))
		p.respond(ctx, tx, sip.NewResponse(req, 403, ""))

		return
	}

	if p.regs.signallingLost(top.User) {
		refuse(sip.NewResponse(req, 500, ""))
		return
	}

	if res := p.cfg.Proxy.Check(req); res != nil {
		refuse(res)
		return
	}

	out, removed, err := p.cfg.Proxy.Preprocess(req)
	if err != nil {
		refuse(sip.NewResponse(req, 400, "Bad Route"))
		return
	}

	to, reject := p.ueTarget(ctx, req, out, removed)
	if reject != nil {
		refuse(reject)
		return
	}

	var called string

	if ids, err := req.Header.Addresses("P-Called-Party-ID"); err == nil && len(ids) > 0 {
		called = "<" + ids[0].URI.String() + ">"
	}

	cv, _ := parseChargingVector(req.Header.Get("P-Charging-Vector"))

	dialogForming := false

	var dialog *proxy.Dialog

	opts := proxy.Options{OnReply: func(ctx context.Context, rep proxy.Reply) proxy.Verdict {
		res := rep.Response
		if res == nil || rep.Err != nil {
			return p.mediaReply(ctx, tx, dialog, rep, true, false)
		}

		fromUEResponse(res)

		if called != "" && res.StatusCode > 100 && (res.StatusCode < 300 || !dialogForming) {
			res.Header.Add("P-Asserted-Identity", called)
		}

		p.respondCharging(req, res)

		return p.mediaReply(ctx, tx, dialog, rep, true, false)
	}, Untrusted: true, OnReplaced: p.replacedFromUE(req, top.User)}

	switch out.Method {
	case "INVITE":
		c := &call{ue: proxy.Callee, icid: cv.icid}
		c.invite = trace.SpanContextFromContext(ctx)

		if f, ok := p.regs.flow(top.User); ok {
			c.impi, c.owner = f.impi, f.key()
			c.policy = p.newCallPolicy(f.key(), p.servedIdentities(f, called), req.Header.Get("P-Asserted-Service"))
			c.policy.receivedPriority(req)
		}

		dialog = p.cfg.Proxy.NewDialog(proxy.DialogConfig{
			Value: c, Target: p.dialogTarget(proxy.Callee, top.User, req.Flow.Local.Addr()), OnEvent: p.callEvent(c),
		})
		c.policy.attach(c, dialog)
		opts.Dialog = dialog

		fallthrough
	case "SUBSCRIBE", "REFER":
		dialogForming = true
		opts.RecordRoute = &proxy.RecordRoute{User: top.User, Double: true, DownstreamParams: sip.Params{{Name: ueFacing}}}

		if top.Params.Has("ob") {
			opts.RecordRoute.Params.Set("ob", "")
		}
	}

	if f, ok := p.regs.flow(top.User); ok && (out.Method == "SUBSCRIBE" || out.Method == "REFER") {
		onReply := opts.OnReply
		opts.OnReply = func(ctx context.Context, rep proxy.Reply) proxy.Verdict {
			if rep.Response != nil && rep.Err == nil {
				p.events.accepted(ctx, req, rep.Response, f.impi, top.User, cv.icid)
			}

			return onReply(ctx, rep)
		}
	}

	p.forward(ctx, tx, req, out, to, opts, refuse)
}

func (p *PCSCF) callEvent(c *call) func(context.Context, proxy.DialogEvent) {
	return func(ctx context.Context, e proxy.DialogEvent) {
		c.rec.event(e)

		if c.ue == proxy.Callee {
			p.terminatingRecord(c, e)
		}

		if e.Kind == proxy.EventEnded {
			p.callEnded(ctx, c)

			if c.lent != "" {
				p.regs.giveBack(c.lent)
			}
		}
	}
}

// TS 29.214 clause 5.4
func (p *PCSCF) servedIdentities(f flow, called string) []string {
	if called != "" {
		return []string{strings.Trim(called, "<>")}
	}

	if r, ok := p.regs.get(f.key()); ok {
		if d := defaultIdentity(r.AssociatedURIs); d != "" {
			return []string{d}
		}
	}

	return nil
}

// TS 24.229 clause 5.2.8.1
// TS 33.203 clause 7.4.2a
func (p *PCSCF) dialogTarget(
	ue proxy.Side, token string, local netip.Addr,
) func(context.Context, proxy.Side, *sip.Request) (proxy.Target, error) {
	return func(_ context.Context, toward proxy.Side, req *sip.Request) (proxy.Target, error) {
		if toward == ue {
			f, ok := p.regs.flow(token)
			if !ok {
				return proxy.Target{}, errNoFlow
			}

			to, ok := p.ueFlow(f)
			if !ok {
				return proxy.Target{}, errNoFlow
			}

			return to, nil
		}

		u := req.URI
		if route, err := req.Header.TopRoute(); err == nil {
			u = route.URI
		}

		to, ok := p.target(u, local)
		if !ok {
			return proxy.Target{}, errNoRoute
		}

		return to, nil
	}
}

func sameRoutes(a, b []sip.Address) bool {
	return slices.EqualFunc(a, b, func(x, y sip.Address) bool { return x.URI.Equivalent(y.URI) })
}

func setRoutes(req *sip.Request, routes []sip.Address) {
	req.Header.Del("Route")

	if len(routes) == 0 {
		return
	}

	values := make([]string, len(routes))
	for i, r := range routes {
		values[i] = "<" + r.URI.String() + ">"
	}

	req.Header.Add("Route", strings.Join(values, ", "))
}

// TS 24.229 clause 5.2.6.3.1
// RFC 3325 section 9.1
func assertedIdentities(preferred []sip.Address, associated []string) []string {
	var (
		out              []string
		haveSIP, haveTel bool
	)

	for _, a := range preferred {
		id, ok := matchIdentity(associated, a.URI)
		if !ok {
			continue
		}

		isTel := strings.HasPrefix(strings.ToLower(id), "tel:")
		if !isTel && haveSIP && !haveTel {
			if t := telForm(a.URI); t.IsTel() {
				id, isTel = matchURI(associated, t.String())
			}
		}

		if id == "" || isTel && haveTel || !isTel && haveSIP {
			continue
		}

		haveTel, haveSIP = haveTel || isTel, haveSIP || !isTel

		out = append(out, id)
	}

	if len(out) == 0 {
		if d := defaultIdentity(associated); d != "" {
			out = append(out, d)
		}
	}

	return out
}

// TS 24.229 clause 5.2.6.3.1
func matchIdentity(associated []string, u sip.URI) (string, bool) {
	if id, ok := matchURI(associated, u.String()); ok {
		return id, true
	}

	want := telForm(u)

	for _, a := range associated {
		v, err := sip.ParseURI(a)
		if err == nil && telForm(v).Equivalent(want) {
			return a, true
		}
	}

	return "", false
}

func telForm(u sip.URI) sip.URI {
	if !u.IsSIP() {
		return u
	}

	if v, ok := u.Params.Get("user"); !ok || !strings.EqualFold(v, "phone") {
		return u
	}

	t, err := sip.ParseURI("tel:" + u.User)
	if err != nil {
		return u
	}

	return t
}

// TS 24.229 clause 5.2.6.3.5
// TS 24.229 clause 5.2.6.3.9
func (p *PCSCF) fromUEInDialog(ctx context.Context, req, out *sip.Request, d *proxy.Dialog, token string) (inDialogPath, *sip.Response) {
	path, ok := p.callPath(req, d, token)
	if !ok {
		path, ok = p.events.fromUE(req, token)
	}

	if !ok {
		p.log.DebugContext(ctx, "request from a UE on no dialog it is involved in", slog.String("request", req.StartLine()),
			slog.String("call-id", req.Header.CallID()), slog.String("source", req.Flow.Remote.String()))

		return inDialogPath{}, sip.NewResponse(req, 403, "Not on this dialog")
	}

	if routes, err := out.Header.Routes(); err != nil || !sameRoutes(routes, path.route) {
		p.log.DebugContext(ctx, "in-dialog routes replaced by the dialog's", slog.String("call-id", req.Header.CallID()),
			slog.Any("route", out.Header.Values("Route")))
		setRoutes(out, path.route)
	}

	return path, nil
}

// TS 24.229 clause 5.2.6.3.5
// TS 24.229 clause 5.2.6.3.9
// RFC 3261 section 13.2.2.4
func (p *PCSCF) callPath(req *sip.Request, d *proxy.Dialog, token string) (inDialogPath, bool) {
	c := callOf(d)
	if c == nil {
		return inDialogPath{}, false
	}

	if f, ok := p.regs.flow(token); !ok || f.key() != c.owner {
		return inDialogPath{}, false
	}

	if side, ok := d.Party(req); ok && side != c.ue || !ok && c.ue != proxy.Caller {
		return inDialogPath{}, false
	}

	route, ok := d.RouteSet(req)
	if !ok {
		return inDialogPath{}, false
	}

	target, _ := d.RemoteTarget(req)

	return inDialogPath{route: route, target: target, icid: c.icid}, true
}

func fromTag(req *sip.Request) string {
	from, err := req.Header.From()
	if err != nil {
		return ""
	}

	return from.Tag()
}

type chargingVector struct {
	icid      string
	generated string
	origIOI   string
	termIOI   string
	access    string
}

func (p *PCSCF) newChargingVector(local netip.Addr) chargingVector {
	b := make([]byte, 16)
	_, _ = rand.Read(b)

	return chargingVector{
		icid:      strings.ToUpper(hex.EncodeToString(b)),
		generated: sip.FormatHost(local.Unmap()),
		origIOI:   p.cfg.HomeDomain,
	}
}

// RFC 7315 section 5.6
func parseChargingVector(s string) (chargingVector, bool) {
	ps, err := sip.ParseParams(s)
	if err != nil {
		return chargingVector{}, false
	}

	var cv chargingVector

	for _, p := range ps {
		switch strings.ToLower(p.Name) {
		case "icid-value":
			cv.icid = p.Value
		case "icid-generated-at":
			cv.generated = p.Value
		case "orig-ioi":
			cv.origIOI = p.Value
		case "term-ioi":
			cv.termIOI = p.Value
		}
	}

	return cv, cv.icid != ""
}

func (cv chargingVector) String() string {
	s := "icid-value=" + cv.icid

	for _, p := range []struct{ name, value string }{
		{"icid-generated-at", cv.generated}, {"orig-ioi", cv.origIOI}, {"term-ioi", cv.termIOI},
	} {
		if p.value != "" {
			s += ";" + p.name + "=" + p.value
		}
	}

	if cv.access != "" {
		s += ";" + cv.access
	}

	return s
}

func (cv chargingVector) setResponse(res *sip.Response) {
	res.Header.Del("P-Charging-Vector")
	res.Header.Add("P-Charging-Vector", cv.String())
}

func (cv chargingVector) set(req *sip.Request) {
	req.Header.Del("P-Charging-Vector")

	if cv.icid != "" {
		req.Header.Add("P-Charging-Vector", cv.String())
	}
}

// TS 24.229 clause 5.2.6.4.4
// TS 24.229 clause 5.2.6.4.6
// TS 24.229 clause 5.2.6.4.8
// TS 24.229 clause 5.2.6.4.10
func (p *PCSCF) respondCharging(req *sip.Request, res *sip.Response) {
	res.Header.Del("P-Charging-Vector")

	cv, ok := parseChargingVector(req.Header.Get("P-Charging-Vector"))
	if !ok {
		return
	}

	res.Header.Add("P-Charging-Vector", chargingVector{icid: cv.icid, origIOI: cv.origIOI, termIOI: p.cfg.HomeDomain}.String())
}

// TS 24.229 clause 5.2.6.3.5
// TS 24.229 clause 5.2.6.3.9
func (p *PCSCF) inDialogCharging(req *sip.Request, d *proxy.Dialog, icid string) chargingVector {
	if c := callOf(d); c != nil && c.icid != "" {
		return chargingVector{icid: c.icid, origIOI: p.cfg.HomeDomain, access: c.policy.takeCharging()}
	}

	if icid != "" {
		return chargingVector{icid: icid, origIOI: p.cfg.HomeDomain}
	}

	return p.newChargingVector(req.Flow.Local.Addr())
}

// TS 24.229 clause 4.4
// TS 24.229 clause 5.2.1
func toUERequest(req *sip.Request) {
	kept := keptTowardUE(req.Header)

	trust.StripRequest(req)
	dropFromAll(req.Header.Del)

	req.Header = append(req.Header, kept...)
}

func toUEResponse(res *sip.Response) {
	kept := keptTowardUE(res.Header)

	toUE(res)

	res.Header = append(res.Header, kept...)
}

// RFC 3325
// RFC 5009
// TS 24.229 clause 5.2.6.4.2
// TS 24.229 clause 4.4.13
// TS 24.237 clause 4.4.4
// RFC 7044 section 10.1.2
// TS 24.229 clause 5.1
func keptTowardUE(h sip.Header) []sip.Field {
	priv, err := h.Privacy()
	private := err != nil

	var kept []sip.Field

	for _, f := range h {
		switch name := sip.LongName(f.Name); {
		case strings.EqualFold(name, "P-Asserted-Identity"):
			if !private && !priv.Has(sip.PrivacyID) {
				kept = append(kept, f)
			}
		case strings.EqualFold(name, "P-Early-Media"), strings.EqualFold(name, "Feature-Caps"),
			strings.EqualFold(name, "Resource-Priority"):
			kept = append(kept, f)
		case strings.EqualFold(name, "History-Info"):
			if private || priv.Has(sip.PrivacyHistory) {
				continue
			}

			if v := publicHistory(f.Value); v != "" {
				kept = append(kept, sip.Field{Name: f.Name, Value: v})
			}
		}
	}

	return kept
}

// RFC 7044 section 10.1.2
func publicHistory(v string) string {
	var out []string

	for _, e := range sip.SplitList(v) {
		if !strings.Contains(strings.ToLower(e), "privacy=history") {
			out = append(out, e)
		}
	}

	return strings.Join(out, ", ")
}

// TS 24.229 clause 5.2.6.4.1
// RFC 5009
func earlyMediaSupported(h sip.Header) bool {
	em, ok, err := h.EarlyMedia()
	return ok && err == nil && em.Has(sip.EarlyMediaSupported)
}

// TS 24.229 clause 5.2.1
func dropFromAll(del func(string) int) {
	for _, name := range []string{"P-Charging-Vector", "P-Charging-Function-Addresses", "P-Media-Authorization"} {
		del(name)
	}
}

// TS 24.229 clause 5.2.1
func removeLocationSource(req *sip.Request) {
	values := req.Header.Values("Geolocation")
	if !slices.ContainsFunc(values, func(v string) bool { return strings.Contains(strings.ToLower(v), "loc-src") }) {
		return
	}

	req.Header.Del("Geolocation")

	for _, v := range values {
		as, err := sip.ParseAddressList(v)
		if err != nil {
			req.Header.Add("Geolocation", v)
			continue
		}

		for _, a := range as {
			a.Params.Del("loc-src")
			req.Header.Add("Geolocation", a.String())
		}
	}
}
