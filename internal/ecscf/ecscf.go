package ecscf

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"

	"github.com/ellanetworks/ims/internal/callrecords"
	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/internal/trust"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/transaction"
)

const allow = "INVITE, ACK, CANCEL, BYE, PRACK, UPDATE, INFO"

type Config struct {
	Home homedomain.Domains

	Layer *transaction.Layer
	Proxy *proxy.Proxy
	Port  uint16

	Trust    *trust.Domain
	IBCF     []netip.AddrPort
	Settings func() settings.Settings
	Records  *callrecords.Recorder

	Logger *slog.Logger
}

// TS 23.167 clause 6.2.2
// TS 24.229 clause 5.11
type ECSCF struct {
	cfg Config
	log *slog.Logger
}

func New(cfg Config) *ECSCF {
	e := &ECSCF{cfg: cfg, log: cfg.Logger}

	if e.log == nil {
		e.log = slog.Default()
	}

	e.log = e.log.With(slog.String("role", "ecscf"))

	return e
}

func (e *ECSCF) HandleRequest(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request) {
	if !e.cfg.Trust.Trusted(req.Flow.Remote.Addr()) {
		e.log.WarnContext(ctx, "E-CSCF request from outside the trust domain", slog.String("method", req.Method),
			slog.String("source", req.Flow.Remote.String()))
		e.respond(ctx, tx, sip.NewResponse(req, 403, ""))

		return
	}

	if res := e.cfg.Proxy.Check(req); res != nil {
		e.respond(ctx, tx, res)
		return
	}

	to, err := req.Header.To()
	if err != nil {
		e.respond(ctx, tx, sip.NewResponse(req, 400, "Bad To"))
		return
	}

	out, _, err := e.cfg.Proxy.Preprocess(req)
	if err != nil {
		e.respond(ctx, tx, sip.NewResponse(req, 400, "Bad Route"))
		return
	}

	if to.Tag() != "" {
		e.subsequent(ctx, tx, out)
		return
	}

	e.initial(ctx, tx, out)
}

func (e *ECSCF) HandleCancel(ctx context.Context, tx *transaction.ServerTransaction, cancel *sip.Request) {
	e.cfg.Proxy.Cancel(ctx, tx, cancel)
}

func (e *ECSCF) HandleAck(ctx context.Context, ack *sip.Request) {
	if !e.cfg.Trust.Trusted(ack.Flow.Remote.Addr()) {
		e.log.DebugContext(ctx, "dropped an ACK from outside the trust domain", slog.String("source", ack.Flow.Remote.String()))
		return
	}

	out, removed, err := e.cfg.Proxy.Preprocess(ack)
	if err != nil || len(removed) == 0 {
		e.log.DebugContext(ctx, "dropped an ACK not routed through the E-CSCF", slog.String("call-id", ack.Header.CallID()))
		return
	}

	to, ok := e.nextHop(out)
	if !ok {
		e.log.DebugContext(ctx, "no next hop for an ACK", slog.String("call-id", ack.Header.CallID()))
		return
	}

	if err := e.cfg.Proxy.ForwardAck(ctx, out, to, nil); err != nil {
		e.log.DebugContext(ctx, "ACK not forwarded", slog.String("call-id", ack.Header.CallID()), slog.Any("error", err))
	}
}

func (e *ECSCF) HandleTransactionError(ctx context.Context, tx *transaction.ServerTransaction, err error) {
	e.log.DebugContext(ctx, "E-CSCF transaction failed", slog.String("request", tx.Request().StartLine()), slog.Any("error", err))
}

// TS 24.229 clause 5.11.2
func (e *ECSCF) subsequent(ctx context.Context, tx *transaction.ServerTransaction, out *sip.Request) {
	to, ok := e.nextHop(out)
	if !ok {
		e.log.DebugContext(ctx, "no next hop within the emergency dialog", slog.String("request", out.StartLine()))
		e.respond(ctx, tx, sip.NewResponse(tx.Request(), 404, ""))

		return
	}

	number, toUE := e.dialledNumber(tx.Request())

	e.forward(ctx, tx, out, to, proxy.Options{OnReply: func(_ context.Context, r proxy.Reply) proxy.Verdict {
		if res := r.Response; res != nil {
			withoutIOI(res)

			if toUE {
				assertNumber(res, number)
			}
		}

		return proxy.Relay
	}})
}

// TS 24.229 clause 5.11.2
func (e *ECSCF) dialledNumber(req *sip.Request) (string, bool) {
	src := req.Flow.Remote
	if slices.Contains(e.cfg.IBCF, netip.AddrPortFrom(src.Addr().Unmap(), src.Port())) {
		return "", false
	}

	l := e.emergencyList(e.cfg.Settings())

	urn := settings.SOSURN

	if to, err := req.Header.To(); err == nil {
		if m, ok := l.Match(to.URI); ok {
			urn = m.URN
		}
	}

	number, _ := l.Number(urn)

	return number, true
}

func (e *ECSCF) nextHop(out *sip.Request) (proxy.Target, bool) {
	u := out.URI

	if route, err := out.Header.TopRoute(); err == nil {
		u = route.URI
	}

	a, ok := sip.HostAddr(u.Host)
	if !ok || !u.IsSIP() || !e.cfg.Trust.Trusted(a) {
		return proxy.Target{}, false
	}

	port := u.Port
	if port == 0 {
		port = sip.DefaultPort
	}

	tr := sip.UDP
	if v, _ := u.Params.Get("transport"); strings.EqualFold(v, "tcp") {
		tr = sip.TCP
	}

	return e.target(out.Flow, tr, netip.AddrPortFrom(a, port)), true
}

func (e *ECSCF) target(in sip.Flow, tr sip.Transport, remote netip.AddrPort) proxy.Target {
	return proxy.Target{Flow: sip.Flow{Transport: tr, Local: netip.AddrPortFrom(in.Local.Addr(), e.cfg.Port), Remote: remote}}
}

func (e *ECSCF) forward(ctx context.Context, tx *transaction.ServerTransaction, out *sip.Request, to proxy.Target, opts proxy.Options) {
	err := e.cfg.Proxy.Forward(ctx, tx, out, to, opts)

	switch {
	case err == nil:
		return
	case errors.Is(err, proxy.ErrAnswered):
		e.log.DebugContext(ctx, "request answered before it was forwarded", slog.String("request", out.StartLine()))
		return
	}

	code := 500

	var serr *sip.StatusError
	if errors.As(err, &serr) {
		code = serr.StatusCode
	}

	e.log.DebugContext(ctx, "forwarding failed", slog.String("request", out.StartLine()), slog.Any("error", err))
	e.respond(ctx, tx, sip.NewResponse(tx.Request(), code, ""))
}

func (e *ECSCF) respond(ctx context.Context, tx *transaction.ServerTransaction, res *sip.Response) {
	if err := tx.Respond(res); err != nil {
		e.log.DebugContext(ctx, "E-CSCF response failed", slog.String("response", res.StartLine()), slog.Any("error", err))
	}
}

func (e *ECSCF) emergencyList(st settings.Settings) emergency.List {
	return emergency.NewList(st.Emergency, e.cfg.Home)
}
