package ecscf

import (
	"context"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/internal/trust"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/pidf"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/ellanetworks/ims/sip/siptest"
	"github.com/ellanetworks/ims/sip/transaction"
)

const (
	homeDomain = "ims.mnc001.mcc001.3gppnetwork.org"
	caller     = "sip:001010000000001@" + homeDomain
	callerTel  = "tel:+15551230001"

	officeID  = "0192a000-0000-7000-8000-000000000001"
	defaultID = "0192a000-0000-7000-8000-000000000002"

	networkPANI = "3GPP-E-UTRAN;utran-cell-id-3gpp=0010100010000007;network-provided"
	uePANI      = "3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100010000007"
	otherPANI   = "3GPP-NR;utran-cell-id-3gpp=00101000001000000001;network-provided"

	quiet  = 100 * time.Millisecond
	testT1 = 20 * time.Millisecond
)

var (
	loopback  = netip.MustParseAddr("127.0.0.1")
	untrusted = netip.MustParseAddr("127.0.0.2")

	office = settings.Cell{RAT: settings.RATEUTRA, PLMN: settings.PLMN{MCC: "001", MNC: "01"}, Identity: "0000007"}
)

func emergencySettings() settings.Settings {
	e := settings.DefaultEmergency()
	e.Enabled = true
	e.Numbers = append(e.Numbers, settings.EmergencyNumber{
		Number: "118", ServiceURN: settings.SOSURN + ".fire",
		Action: settings.EmergencyAccept,
	})
	e.Provider = settings.ProviderInfo{Name: "Example Mobile", Contact: "tel:+15551230000", Languages: []string{"en"}}

	validated := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	return settings.Settings{
		Emergency: e,
		EmergencyRoutes: []settings.EmergencyRoute{
			{ID: defaultID, Name: "Default", Trunks: []string{"t1"}},
			{ID: officeID, Name: "Office", Cell: &office, Trunks: []string{"t2"}},
		},
		CellLocations: []settings.CellLocation{{
			Cell: office, Latitude: 45.5, Longitude: -73.25, Radius: 300,
			Civic:            settings.CivicAddress{Country: "CA", A1: "QC", A3: "Montreal", RD: "Main", HNO: "1"},
			CivicValidatedAt: &validated,
		}},
	}
}

type lateHandler struct {
	h atomic.Pointer[ECSCF]
}

func (l *lateHandler) HandleRequest(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request) {
	l.h.Load().HandleRequest(ctx, tx, req)
}

func (l *lateHandler) HandleCancel(ctx context.Context, tx *transaction.ServerTransaction, cancel *sip.Request) {
	l.h.Load().HandleCancel(ctx, tx, cancel)
}

func (l *lateHandler) HandleAck(ctx context.Context, ack *sip.Request) {
	l.h.Load().HandleAck(ctx, ack)
}

func (l *lateHandler) HandleTransactionError(ctx context.Context, tx *transaction.ServerTransaction, err error) {
	l.h.Load().HandleTransactionError(ctx, tx, err)
}

type harness struct {
	t     *testing.T
	ecscf netip.AddrPort
	pcscf *siptest.Socket
	ibcf  *siptest.Socket
}

func newHarness(t *testing.T, st settings.Settings) *harness {
	t.Helper()

	late := &lateHandler{}

	layer, _ := siptest.NewLayer(t, transaction.Config{Handler: late, Logger: slog.New(slog.DiscardHandler), T1: testT1})
	h := &harness{
		t:     t,
		ecscf: siptest.ListenLayer(t, layer, loopback),
		pcscf: siptest.NewSocket(t, netip.AddrPortFrom(loopback, 0)),
		ibcf:  siptest.NewSocket(t, netip.AddrPortFrom(loopback, 0)),
	}

	late.h.Store(New(Config{
		Home:     homedomain.New(homeDomain),
		Layer:    layer,
		Proxy:    proxy.New(proxy.Config{Layer: layer, Logger: slog.New(slog.DiscardHandler), Listeners: []netip.AddrPort{h.ecscf}}),
		Port:     h.ecscf.Port(),
		Trust:    trust.New([]netip.Addr{loopback}, nil),
		IBCF:     []netip.AddrPort{h.ibcf.Addr()},
		Settings: func() settings.Settings { return st },
		Logger:   slog.New(slog.DiscardHandler),
	}))

	return h
}

func (h *harness) route() string {
	return "<sip:" + h.ecscf.String() + ";lr>"
}

func (h *harness) invite(target string, edit ...func(*sip.Request)) *sip.Request {
	req := siptest.NewRequest("INVITE", target, sip.TCP, h.pcscf.Addr())
	req.Header.Add("Route", h.route())
	req.Header.Add("Record-Route", "<sip:"+h.pcscf.Addr().String()+";transport=tcp;lr>")
	req.Header.Add("P-Asserted-Identity", "<"+caller+">")
	req.Header.Add("P-Asserted-Identity", "<"+callerTel+">")
	req.Header.Add("P-Charging-Vector", "icid-value=AB12;icid-generated-at=127.0.0.1")
	req.SetBody("application/sdp", []byte("v=0\r\n"))

	for _, e := range edit {
		e(req)
	}

	return req
}

func (h *harness) send(req *sip.Request) {
	h.pcscf.Send(sip.TCP, h.ecscf, req)
}

func (h *harness) final() *sip.Response {
	h.t.Helper()

	for {
		res, _ := h.pcscf.RecvResponse()
		if !res.IsProvisional() {
			return res
		}
	}
}

func (h *harness) atIBCF() (*sip.Request, sip.Flow) {
	h.t.Helper()

	return h.ibcf.RecvRequest()
}

func respond(req *sip.Request, code int) *sip.Response {
	res := sip.NewResponse(req, code, "")
	if code > 100 {
		_ = res.Header.SetToTag(sip.NewTag())
	}

	return res
}

func withPANI(v ...string) func(*sip.Request) {
	return func(r *sip.Request) {
		for _, p := range v {
			r.Header.Add("P-Access-Network-Info", p)
		}
	}
}

func routeID(t *testing.T, req *sip.Request) string {
	t.Helper()

	routes, err := req.Header.Routes()
	if err != nil || len(routes) != 1 {
		t.Fatalf("Route = %q, want only the IBCF", req.Header.Values("Route"))
	}

	id, _ := routes[0].URI.Params.Get(emergency.RouteParam)

	return id
}

// TS 24.229 clause 5.11.2
func TestRoutedByTheNetworkCell(t *testing.T) {
	h := newHarness(t, emergencySettings())

	h.send(h.invite("urn:service:sos", withPANI(networkPANI)))

	got, f := h.atIBCF()

	if id := routeID(t, got); id != officeID {
		t.Errorf("route = %q, want the Office route", id)
	}

	if rr := got.Header.Values("Record-Route"); len(rr) != 2 || !strings.Contains(rr[0], h.ecscf.String()) {
		t.Errorf("Record-Route = %q, want the E-CSCF first", rr)
	}

	if cv := got.Header.Get("P-Charging-Vector"); !strings.Contains(cv, "icid-value=AB12") || !strings.Contains(cv, "orig-ioi="+homeDomain) {
		t.Errorf("P-Charging-Vector = %q, want the icid and a type 2 orig-ioi", cv)
	}

	parts, err := got.Content().Split()
	if err != nil || len(parts) != 2 || parts[0].MediaType() != "application/sdp" || parts[1].MediaType() != pidf.ContentType {
		t.Fatalf("body parts = %+v, %v, want the SDP and the network PIDF-LO", parts, err)
	}

	geo := got.Header.Values("Geolocation")
	if want := "<cid:" + parts[1].ContentID() + ">;loc-src=" + homeDomain; !slices.Equal(geo, []string{want}) {
		t.Errorf("Geolocation = %q, want %s", geo, want)
	}

	doc := string(parts[1].Body)
	for _, want := range []string{
		">45.5 -73.25</", ">300</", `pdf="unknown">90<`, ">Cell<", ">Montreal<",
		">Example Mobile<", "@" + homeDomain + "</DataProviderReference>", `entity="pres:001010000000001@` + homeDomain,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("PIDF-LO lacks %s:\n%s", want, doc)
		}
	}

	ringing := respond(got, 180)
	ringing.Header.Add("P-Asserted-Identity", "<sip:psap@psap.example.org>")
	ringing.Header.Add("P-Charging-Vector", "icid-value=AB12;orig-ioi=psap.example.org;term-ioi=psap.example.org")
	h.ibcf.Send(f.Transport, f.Remote, ringing)

	res, _ := h.pcscf.RecvResponse()
	for res.StatusCode == 100 {
		res, _ = h.pcscf.RecvResponse()
	}

	if res.StatusCode != 180 || !slices.Equal(res.Header.Values("P-Asserted-Identity"), []string{"<tel:112>"}) ||
		strings.Contains(res.Header.Get("P-Charging-Vector"), "ioi") {
		t.Errorf("180 = %q, P-Asserted-Identity %q, P-Charging-Vector %q, want tel:112 and no IOI", res.StartLine(),
			res.Header.Values("P-Asserted-Identity"), res.Header.Get("P-Charging-Vector"))
	}

	h.ibcf.Send(f.Transport, f.Remote, respond(got, 200))

	if res := h.final(); res.StatusCode != 200 {
		t.Fatalf("got %s, want 200", res.StartLine())
	}
}

// TS 23.167 clause 4.3.1
func TestRoutedToTheDefault(t *testing.T) {
	for name, pani := range map[string][]string{
		"no location":  nil,
		"unknown cell": {otherPANI},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, emergencySettings())

			h.send(h.invite("urn:service:sos.fire", withPANI(pani...)))

			got, f := h.atIBCF()
			if id := routeID(t, got); id != defaultID {
				t.Errorf("route = %q, want the default route", id)
			}

			if got.Header.Has("Geolocation") || got.Content().MediaType() != "application/sdp" {
				t.Errorf("Geolocation %q, body %s, want no network location", got.Header.Values("Geolocation"), got.Content().MediaType())
			}

			ok := respond(got, 200)
			h.ibcf.Send(f.Transport, f.Remote, ok)

			if res := h.final(); !slices.Equal(res.Header.Values("P-Asserted-Identity"), []string{"<tel:118>"}) {
				t.Errorf("P-Asserted-Identity = %q, want the number of the fire service", res.Header.Values("P-Asserted-Identity"))
			}
		})
	}
}

// TS 24.229 clause 5.11.2
func TestUECellRoutesWithoutANetworkLocation(t *testing.T) {
	h := newHarness(t, emergencySettings())

	h.send(h.invite("urn:service:sos", withPANI(uePANI)))

	got, _ := h.atIBCF()
	if id := routeID(t, got); id != officeID {
		t.Errorf("route = %q, want the Office route", id)
	}

	if got.Header.Has("Geolocation") {
		t.Errorf("Geolocation = %q, want no network location from a UE-provided cell", got.Header.Values("Geolocation"))
	}
}

// TS 24.229 clause 5.11.2
func TestUELocationKept(t *testing.T) {
	h := newHarness(t, emergencySettings())

	ue := sip.NewBodyPart(pidf.ContentType, []byte(`<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:ue@example.org"/>`))
	ue.SetContentID("ue@example.org")

	h.send(h.invite("urn:service:sos", withPANI(networkPANI), func(r *sip.Request) {
		r.SetBodies(sip.NewBodyPart("application/sdp", []byte("v=0\r\n")), ue)
		r.Header.Add("Geolocation", "<cid:ue@example.org>")
		r.Header.Add("Geolocation-Routing", "no")
	}))

	got, _ := h.atIBCF()

	parts, err := got.Content().Split()
	if err != nil || len(parts) != 3 || parts[1].ContentID() != "ue@example.org" {
		t.Fatalf("body parts = %+v, %v, want the SDP, the UE location and the network location", parts, err)
	}

	if geo := got.Header.Values("Geolocation"); len(geo) != 2 || geo[0] != "<cid:ue@example.org>" ||
		!strings.Contains(geo[1], "loc-src="+homeDomain) {
		t.Errorf("Geolocation = %q, want the UE location first and the network location last", geo)
	}

	if got.Header.Get("Geolocation-Routing") != "no" {
		t.Errorf("Geolocation-Routing = %q, want it kept", got.Header.Get("Geolocation-Routing"))
	}
}

// TS 24.229 clause 5.11.2
func TestRefusals(t *testing.T) {
	noRoutes := emergencySettings()
	noRoutes.EmergencyRoutes = nil

	for name, tc := range map[string]struct {
		st     settings.Settings
		method string
		target string
		want   int
	}{
		"not an emergency":   {emergencySettings(), "INVITE", "sip:+15551230002@" + homeDomain, 403},
		"not an INVITE":      {emergencySettings(), "MESSAGE", "urn:service:sos", 405},
		"no emergency route": {noRoutes, "INVITE", "urn:service:sos", 480},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tc.st)

			req := h.invite(tc.target)
			req.Method = tc.method
			req.Header.Set("CSeq", "1 "+tc.method)

			h.send(req)

			if res := h.final(); res.StatusCode != tc.want {
				t.Fatalf("got %s, want %d", res.StartLine(), tc.want)
			}

			h.ibcf.RecvNone(quiet)
		})
	}
}

func TestOutsideTheTrustDomain(t *testing.T) {
	h := newHarness(t, emergencySettings())
	sock := siptest.NewSocket(t, netip.AddrPortFrom(untrusted, 0))

	req := siptest.NewRequest("INVITE", "urn:service:sos", sip.TCP, sock.Addr())
	req.Header.Add("Route", h.route())
	sock.Send(sip.TCP, h.ecscf, req)

	for {
		res, _ := sock.RecvResponse()
		if res.IsProvisional() {
			continue
		}

		if res.StatusCode != 403 {
			t.Fatalf("got %s, want 403", res.StartLine())
		}

		break
	}

	h.ibcf.RecvNone(quiet)
}

// RFC 3261 section 16.12
func TestWithinTheDialog(t *testing.T) {
	h := newHarness(t, emergencySettings())

	invite := h.invite("urn:service:sos")
	h.send(invite)

	got, f := h.atIBCF()
	ok := respond(got, 200)
	h.ibcf.Send(f.Transport, f.Remote, ok)
	h.final()

	to, _ := ok.Header.To()

	bye := siptest.NewRequest("BYE", "sip:"+h.ibcf.Addr().String()+";transport=tcp", sip.TCP, h.pcscf.Addr())
	bye.Header.Set("Call-ID", invite.Header.CallID())
	bye.Header.Set("From", invite.Header.Get("From"))
	bye.Header.Set("To", to.String())
	bye.Header.Add("Route", h.route())
	h.send(bye)

	fwd, f := h.atIBCF()
	if fwd.Method != "BYE" || fwd.Header.Has("Route") {
		t.Fatalf("got %s with Route %q, want the BYE without routes", fwd.StartLine(), fwd.Header.Values("Route"))
	}

	h.ibcf.Send(f.Transport, f.Remote, sip.NewResponse(fwd, 200, ""))

	if res := h.final(); res.StatusCode != 200 {
		t.Fatalf("got %s, want 200", res.StartLine())
	}
}
