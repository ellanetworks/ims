package pcscf

import (
	"context"
	"log/slog"
	"net/netip"
	"strings"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/policy"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/imsxml"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/transaction"
	"go.opentelemetry.io/otel/trace"
)

// TS 24.229 clause 5.2.10.1
// TS 24.229 clause 5.2.10.2
func (p *PCSCF) unregisteredEmergency(req *sip.Request) bool {
	if req.Method != "INVITE" || req.Flow.Local.Port() != p.cfg.Port {
		return false
	}

	_, ok := p.emergencyList().Match(req.URI)

	return ok
}

// TS 24.229 clause 5.2.10.2
// TS 24.229 clause 5.2.10.5
// TS 23.167 clause 6.2.1
// TS 23.167 clause 7.4
func (p *PCSCF) unregisteredCall(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request) {
	local := req.Flow.Local.Addr()

	cv := p.newChargingVector(local)
	cv.origIOI = ""

	rec := p.attempt(req, "", nil, cv.icid)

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

	l := p.emergencyList()

	m, ok := l.Match(out.URI)
	if !ok {
		reject(sip.NewResponse(req, 403, ""))
		return
	}

	rec.emergency(m.URN)

	attrs := []any{slog.String("uri", out.URI.String()), slog.String("urn", m.URN), slog.String("source", req.Flow.Remote.String())}
	here := db.PCSCFRegistration{PCSCFAddress: local}

	switch {
	case !l.Enabled():
		p.log.WarnContext(ctx, "unregistered emergency call refused: emergency calls are disabled", attrs...)
		reject(p.alternativeService(req, here, l.Reason(), m, ""))

		return
	case m.Action == settings.EmergencyAlternativeService:
		p.log.InfoContext(ctx, "unregistered emergency number answered with a request for an emergency registration", attrs...)
		reject(p.alternativeService(req, here, l.Reason(), m, imsxml.ActionEmergencyRegistration))

		return
	case p.cfg.ECSCFPort == 0:
		p.log.WarnContext(ctx, "unregistered emergency call refused: no E-CSCF", attrs...)
		reject(p.alternativeService(req, here, l.Reason(), m, ""))

		return
	}

	preferred := req.Header.Values("P-Preferred-Identity")

	f := flow{id: flowID{emergency: true}, transport: req.Flow.Transport, ue: netip.AddrPortFrom(req.Flow.Remote.Addr().Unmap(), req.Flow.Remote.Port()), local: local}
	token := p.regs.lend(f)

	c := &call{ue: proxy.Caller, icid: cv.icid, policy: p.newCallPolicy(f.key(), nil, ""), rec: rec, owner: f.key(), lent: token}
	c.invite = trace.SpanContextFromContext(ctx)

	var dialog *proxy.Dialog

	opts := proxy.Options{NoAnswer: p.cfg.NoAnswer, OnReply: func(ctx context.Context, rep proxy.Reply) proxy.Verdict {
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

	dialog = p.cfg.Proxy.NewDialog(proxy.DialogConfig{
		Value: c, Target: p.dialogTarget(proxy.Caller, token, local), OnEvent: p.callEvent(c),
	})
	c.policy.attach(c, dialog)
	c.policy.emergency(m.URN)
	c.policy.unregistered()

	opts.Dialog = dialog

	loc := p.locate(ctx, c, dialog)
	ids := c.policy.networkIdentities()
	asserted := unregisteredIdentities(ids, p.homePLMN())

	to := p.toECSCF(out, local, m, req.Flow.Transport)

	fromUE(out)

	if len(asserted) == 0 {
		for _, v := range preferred {
			out.Header.Add("P-Preferred-Identity", v)
		}
	}

	for _, a := range asserted {
		out.Header.Add("P-Asserted-Identity", "<"+a+">")
	}

	if v, ok := networkPANI(loc); ok {
		out.Header.Add("P-Access-Network-Info", v)
	}

	cv.set(out)

	rec.asserted(asserted)
	rec.open()

	p.log.InfoContext(ctx, "unregistered emergency call", append(attrs, identityAttrs(ids)...)...)

	opts.RecordRoute = &proxy.RecordRoute{User: token, Double: true, UpstreamParams: sip.Params{{Name: ueFacing}}}
	if contactParam(req, "ob") {
		opts.RecordRoute.Params.Set("ob", "")
	}

	if !p.forward(ctx, tx, req, out, to, opts, refuse) {
		rec.closed(tx)
	}
}

// TS 24.229 clause 5.2.10.2
// TS 23.003 clause 13.4B
func unregisteredIdentities(ids *policy.Identities, home settings.PLMN) []string {
	if ids == nil {
		return nil
	}

	var out []string

	if ids.MSISDN != "" {
		out = append(out, "tel:+"+strings.TrimPrefix(ids.MSISDN, "+"))
	}

	if ids.IMSI != "" && home.MCC != "" && strings.HasPrefix(ids.IMSI, home.MCC+home.MNC) {
		out = append(out, "sip:"+ids.IMSI+"@"+settings.Operator{MCC: home.MCC, MNC: home.MNC}.DerivedDomain())
	}

	return out
}

func identityAttrs(ids *policy.Identities) []any {
	if ids == nil {
		return []any{slog.Bool("identities", false)}
	}

	return []any{slog.String("msisdn", ids.MSISDN), slog.String("imsi", ids.IMSI), slog.String("imei", ids.IMEI)}
}

func (p *PCSCF) homePLMN() settings.PLMN {
	if p.cfg.HomePLMN == nil {
		return settings.PLMN{}
	}

	return p.cfg.HomePLMN()
}
