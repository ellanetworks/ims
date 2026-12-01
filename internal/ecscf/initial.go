package ecscf

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/netip"
	"strings"

	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/transaction"
)

const pChargingVector = "P-Charging-Vector"

// TS 24.229 clause 5.11.2
func (e *ECSCF) initial(ctx context.Context, tx *transaction.ServerTransaction, out *sip.Request) {
	req := tx.Request()
	st := e.cfg.Settings()
	l := e.emergencyList(st)

	m, ok := l.Match(out.URI)
	if !ok {
		e.log.WarnContext(ctx, "non-emergency request refused", slog.String("method", req.Method), slog.String("uri", out.URI.String()))
		e.respond(ctx, tx, sip.NewResponse(req, 403, ""))

		return
	}

	if out.Method != "INVITE" {
		res := sip.NewResponse(req, 405, "")
		res.Header.Set("Allow", allow)
		e.respond(ctx, tx, res)

		return
	}

	report, located := emergency.ReportedCell(out.Header)

	var cell *settings.Cell
	if located {
		cell = &report.Cell
	}

	attrs := []any{slog.String("call-id", out.Header.CallID()), slog.String("urn", m.URN), slog.String("location", source(report, located))}
	if cell != nil {
		attrs = append(attrs, slog.String("cell", cell.String()))
	}

	route, ok := routeFor(st.EmergencyRoutes, cell)

	var cellID string
	if cell != nil {
		cellID = cell.String()
	}

	e.cfg.Records.EmergencyRoute(out.Header.ICID(), cellID, route.Name)

	if !ok {
		e.log.ErrorContext(ctx, "emergency call refused: no emergency route", attrs...)
		e.respond(ctx, tx, sip.NewResponse(req, 480, ""))

		return
	}

	to, ok := e.ibcf(out.Flow)
	if !ok {
		e.log.ErrorContext(ctx, "emergency call refused: no IBCF", attrs...)
		e.respond(ctx, tx, sip.NewResponse(req, 480, ""))

		return
	}

	e.charging(&out.Header)

	out.Header.Prepend("Route", "<"+e.ibcfRoute(to, route.ID).String()+">")

	number, _ := l.Number(m.URN)

	e.log.InfoContext(ctx, "emergency call routed", append(attrs, slog.String("route", route.Name))...)

	e.forward(ctx, tx, out, to, proxy.Options{
		RecordRoute: &proxy.RecordRoute{},
		OnReply: func(_ context.Context, r proxy.Reply) proxy.Verdict {
			if res := r.Response; res != nil {
				withoutIOI(res)
				assertNumber(res, number)
			}

			return proxy.Relay
		},
	})
}

func source(r emergency.CellReport, located bool) string {
	switch {
	case !located:
		return "none"
	case r.Network:
		return "network"
	}

	return "ue"
}

// TS 23.167 clause 4.3.1
// TS 24.229 clause 5.11.2
func routeFor(routes []settings.EmergencyRoute, cell *settings.Cell) (settings.EmergencyRoute, bool) {
	var fallback *settings.EmergencyRoute

	for i, r := range routes {
		switch {
		case r.Default():
			fallback = &routes[i]
		case cell != nil && *r.Cell == *cell:
			return r, true
		}
	}

	if fallback == nil {
		return settings.EmergencyRoute{}, false
	}

	return *fallback, true
}

// TS 24.229 clause 5.11.2
func (e *ECSCF) ibcf(in sip.Flow) (proxy.Target, bool) {
	local := in.Local.Addr().Unmap()

	remote, ok := pick(e.cfg.IBCF, func(a netip.Addr) bool { return a == local })
	if !ok {
		remote, ok = pick(e.cfg.IBCF, func(a netip.Addr) bool { return a.Is4() == local.Is4() })
	}

	if !ok {
		return proxy.Target{}, false
	}

	tr := sip.UDP
	if in.Transport == sip.TCP {
		tr = sip.TCP
	}

	return e.target(in, tr, remote), true
}

func pick(addrs []netip.AddrPort, match func(netip.Addr) bool) (netip.AddrPort, bool) {
	for _, a := range addrs {
		if match(a.Addr().Unmap()) {
			return a, true
		}
	}

	return netip.AddrPort{}, false
}

func (e *ECSCF) ibcfRoute(to proxy.Target, routeID string) sip.URI {
	remote := to.Flow.Remote

	u := sip.URI{Scheme: "sip", Host: sip.FormatHost(remote.Addr()), Port: remote.Port()}
	if to.Flow.Transport != sip.UDP {
		u.Params.Set("transport", strings.ToLower(string(to.Flow.Transport)))
	}

	u.Params.Set("lr", "")
	u.Params.Set(emergency.RouteParam, routeID)

	return u
}

// TS 24.229 clause 5.11.2
// RFC 7315 section 5.6
func (e *ECSCF) charging(h *sip.Header) {
	ps, err := sip.ParseParams(h.Get(pChargingVector))
	if icid, _ := ps.Get("icid-value"); err != nil || icid == "" {
		ps = nil
		ps.Set("icid-value", newICID())
	}

	ps.Del("term-ioi")
	ps.Set("orig-ioi", e.cfg.Home.Primary())

	h.Set(pChargingVector, strings.TrimPrefix(ps.String(), ";"))
}

func newICID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)

	return strings.ToUpper(hex.EncodeToString(b))
}

// TS 24.229 clause 5.11.2
func withoutIOI(res *sip.Response) {
	ps, err := sip.ParseParams(res.Header.Get(pChargingVector))
	if err != nil || !ps.Has("orig-ioi") && !ps.Has("term-ioi") {
		return
	}

	ps.Del("orig-ioi")
	ps.Del("term-ioi")
	res.Header.Set(pChargingVector, strings.TrimPrefix(ps.String(), ";"))
}

// TS 24.229 clause 5.11.2
func assertNumber(res *sip.Response, number string) {
	if res.StatusCode > 299 || res.StatusCode == 100 {
		return
	}

	res.Header.Del("P-Preferred-Identity")
	res.Header.Del("P-Asserted-Identity")

	if number != "" {
		res.Header.Add("P-Asserted-Identity", "<tel:"+number+">")
	}
}
