package ibcf

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/pidf"
	"github.com/ellanetworks/ims/sip/ua"
)

const psapRoute = "0192a000-0000-7000-8000-000000000001"

var ecscfAddr = netip.MustParseAddrPort("10.0.0.1:5075")

var servingCell = settings.Cell{RAT: settings.RATEUTRA, PLMN: settings.PLMN{MCC: "001", MNC: "01"}, Identity: "0000007"}

func newEmergencyScene(t *testing.T) (*scene, *party) {
	t.Helper()

	s := newSceneWith(t, true, func(c *Config) { c.ECSCF = []netip.AddrPort{ecscfAddr} })

	s.mu.Lock()
	s.trunk.Emergency = true
	s.st.Trunks = []settings.Trunk{s.trunk}
	s.st.Emergency = settings.DefaultEmergency()
	s.st.Emergency.Enabled = true
	s.st.Emergency.Provider = settings.ProviderInfo{Name: "Example Mobile", Contact: "tel:+15550100", Languages: []string{"en"}}
	s.st.EmergencyRoutes = []settings.EmergencyRoute{{ID: psapRoute, Name: "Default", Trunks: []string{"carrier"}}}
	s.st.CellLocations = []settings.CellLocation{{Cell: servingCell, Latitude: 45.5, Longitude: -73.25, Radius: 300}}
	s.mu.Unlock()

	return s, newParty(t, s.net, "ecscf", ecscfAddr)
}

func emergencyRoute(id string) sip.Field {
	return f("Route", "<sip:"+internalAddr.String()+";lr;"+emergency.RouteParam+"="+id+">")
}

func ueLocation() sip.BodyPart {
	p := sip.NewBodyPart(pidf.ContentType, []byte(`<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:ue@example.org"/>`))
	p.SetContentID("ue@example.org")

	return p
}

func (s *scene) emergencyCall(from *party, route string, edit func(*sip.Request)) *ua.Outgoing {
	s.t.Helper()

	target, _ := sip.ParseURI("urn:service:sos")
	req := sip.NewRequest("INVITE", target)

	for _, h := range []sip.Field{
		emergencyRoute(route),
		f("From", "<sip:alice@"+home+">"),
		f("To", "<urn:service:sos>"),
		f("P-Asserted-Identity", "<sip:alice@"+home+">"),
		f("P-Asserted-Identity", "<tel:"+alice+">"),
		f("P-Charging-Vector", "icid-value=icid-1;orig-ioi="+home),
	} {
		req.Header.Add(h.Name, h.Value)
	}

	req.SetBodies(ua.SDP([]byte("offer-1")))

	if edit != nil {
		edit(req)
	}

	o, err := from.a.Invite(context.Background(), req, from.handler())
	if err != nil {
		s.t.Fatal(err)
	}

	return o
}

// TS 24.229 clause 5.11.2
// RFC 6442 section 4.1
// RFC 7852 section 6.1
// RFC 7135 section 3.2
func TestEmergencyExit(t *testing.T) {
	s, ecscf := newEmergencyScene(t)

	s.emergencyCall(ecscf, psapRoute, func(r *sip.Request) {
		r.Header.Add("P-Access-Network-Info", "3GPP-E-UTRAN;utran-cell-id-3gpp=0010100010000007;network-provided")
		r.Header.Add("Geolocation", "<cid:ue@example.org>")
		r.Header.Add("Geolocation-Routing", "yes")
		r.SetBodies(ua.SDP([]byte("offer-1")), ueLocation())
	})

	in := s.carrier.next("invite").req
	m := in.Message()

	if m.URI.String() != "urn:service:sos" || values(m, "To") != "<urn:service:sos>" {
		t.Errorf("Request-URI %s, To %q, want the service URN", m.URI, values(m, "To"))
	}

	for name, want := range map[string]string{
		"P-Asserted-Identity":   "<sip:alice@" + home + ">, <tel:" + alice + ">",
		"Resource-Priority":     "esnet.1",
		"Geolocation-Routing":   "yes",
		"P-Access-Network-Info": "3GPP-E-UTRAN;utran-cell-id-3gpp=0010100010000007;network-provided",
	} {
		if got := values(m, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	if from, _ := m.Header.From(); from.URI.String() != "tel:"+alice {
		t.Errorf("From = %s, want the caller's tel URI", from.URI)
	}

	parts, err := m.Content().Split()
	if err != nil {
		t.Fatal(err)
	}

	var types []string
	for _, p := range parts {
		types = append(types, p.MediaType())
	}

	if want := []string{"application/sdp", pidf.ContentType, pidf.ContentType, strings.ToLower(emergency.ProviderInfoType), strings.ToLower(emergency.ServiceInfoType)}; !slices.Equal(types, want) {
		t.Fatalf("body parts %q, want %q", types, want)
	}

	if !hasSDP(m, "offer-1") || parts[1].ContentID() != "ue@example.org" {
		t.Errorf("body %q, want the offer and the UE location unchanged", m.Body)
	}

	geo := m.Header.Values("Geolocation")
	if len(geo) != 2 || geo[0] != "<cid:ue@example.org>" || geo[1] != "<cid:"+parts[2].ContentID()+">;loc-src="+home {
		t.Errorf("Geolocation = %q, want the UE location then the network location with loc-src", geo)
	}

	callInfo := m.Header.Values("Call-Info")
	if want := []string{
		"<cid:" + parts[3].ContentID() + ">;purpose=EmergencyCallData.ProviderInfo",
		"<cid:" + parts[4].ContentID() + ">;purpose=EmergencyCallData.ServiceInfo",
	}; !slices.Equal(callInfo, want) {
		t.Errorf("Call-Info = %q, want %q", callInfo, want)
	}

	for _, p := range parts[2:] {
		if d := p.Header.Get("Content-Disposition"); d != "by-reference;handling=optional" {
			t.Errorf("%s Content-Disposition = %q, want by-reference and optional", p.MediaType(), d)
		}
	}

	ref := between(string(parts[3].Body), "<DataProviderReference>", "</DataProviderReference>")
	if ref == "" || !strings.Contains(string(parts[2].Body), ref) || !strings.Contains(string(parts[4].Body), ref) {
		t.Errorf("DataProviderReference %q, want the same in every block", ref)
	}

	if !strings.Contains(string(parts[4].Body), ">wireless<") || !strings.Contains(string(parts[3].Body), ">Example Mobile<") {
		t.Errorf("additional data %s %s", parts[3].Body, parts[4].Body)
	}

	_ = in.Accept(sdpOf("answer-1")...)

	if e := ecscf.next("established"); !hasSDP(e.msg, "answer-1") {
		t.Errorf("200 without the answer: %q", e.msg.Env().Body)
	}
}

// TS 24.229 clause 5.11.2
func TestEmergencyExitWithoutLocation(t *testing.T) {
	s, ecscf := newEmergencyScene(t)

	s.emergencyCall(ecscf, psapRoute, func(r *sip.Request) {
		r.Header.Add("P-Access-Network-Info", "3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100010000007")
	})

	m := s.carrier.next("invite").req.Message()

	if m.Header.Has("Geolocation") {
		t.Errorf("Geolocation = %q, want no network location for a UE-provided cell", m.Header.Values("Geolocation"))
	}

	if got := m.Header.Values("Call-Info"); len(got) != 2 {
		t.Errorf("Call-Info = %q, want the provider and the service information", got)
	}
}

// TS 24.229 clause 5.11.2
func TestEmergencyExitRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		route  string
		edit   func(*settings.Settings)
		sender func(*scene, *party) *party
		want   int
	}{
		"unknown route": {route: "0192a000-0000-7000-8000-000000000099", want: 480},
		"no emergency trunk": {route: psapRoute, edit: func(st *settings.Settings) {
			st.Trunks[0].Emergency = false
		}, want: 480},
		"not from the E-CSCF": {route: psapRoute, sender: func(s *scene, _ *party) *party { return s.ims }, want: 404},
	} {
		t.Run(name, func(t *testing.T) {
			s, ecscf := newEmergencyScene(t)

			if tc.edit != nil {
				s.mu.Lock()
				s.st.Trunks = slices.Clone(s.st.Trunks)
				tc.edit(&s.st)
				s.mu.Unlock()
			}

			from := ecscf
			if tc.sender != nil {
				from = tc.sender(s, ecscf)
			}

			s.emergencyCall(from, tc.route, nil)

			if res := from.next("failed").res; res == nil || res.StatusCode != tc.want {
				t.Fatalf("got %v, want %d", res, tc.want)
			}

			s.carrier.none()
		})
	}
}

func between(s, start, end string) string {
	_, rest, ok := strings.Cut(s, start)
	if !ok {
		return ""
	}

	v, _, _ := strings.Cut(rest, end)

	return v
}

func networkProvided(r *sip.Request) {
	r.Header.Add("P-Access-Network-Info", "3GPP-E-UTRAN;utran-cell-id-3gpp=0010100010000007;network-provided")
	r.Header.Add("Geolocation", "<cid:ue@example.org>")
	r.SetBodies(ua.SDP([]byte("offer-1")), ueLocation())
}

func badLocation() ua.Reply {
	return ua.Reply{Code: 424, Header: sip.Header{{Name: "Geolocation-Error", Value: "100"}}}
}

// RFC 6442 section 4.1
// RFC 6442 section 4.3
func TestEmergencyExitBadNetworkLocation(t *testing.T) {
	s, ecscf := newEmergencyScene(t)

	s.emergencyCall(ecscf, psapRoute, networkProvided)

	first := s.carrier.next("invite").req
	_ = first.Respond(badLocation())

	again := s.carrier.until("invite").req
	m := again.Message()

	if got := m.Header.Values("Geolocation"); !slices.Equal(got, []string{"<cid:ue@example.org>"}) {
		t.Errorf("Geolocation = %q, want only the UE location", got)
	}

	parts, _ := m.Content().Split()

	var pidfs int

	for _, p := range parts {
		if p.MediaType() == pidf.ContentType {
			pidfs++
		}
	}

	if pidfs != 1 || len(parts) != 4 || m.Header.CallID() == first.Message().Header.CallID() {
		t.Errorf("%d parts with %d locations, Call-ID %s, want a new call with only the UE location", len(parts), pidfs, m.Header.CallID())
	}

	_ = again.Respond(badLocation())

	if res := ecscf.next("failed").res; res == nil || res.StatusCode != 500 {
		t.Fatalf("final %v, want 500 rather than the 424", res)
	}
}

// RFC 6442 section 4.3
func TestEmergencyExitBadUELocation(t *testing.T) {
	s, ecscf := newEmergencyScene(t)

	s.emergencyCall(ecscf, psapRoute, func(r *sip.Request) {
		r.Header.Add("Geolocation", "<cid:ue@example.org>")
		r.SetBodies(ua.SDP([]byte("offer-1")), ueLocation())
	})

	_ = s.carrier.next("invite").req.Respond(badLocation())

	if res := ecscf.next("failed").res; res == nil || res.StatusCode != 424 || res.Header.Get("Geolocation-Error") != "100" {
		t.Fatalf("final %v, want the 424 relayed", res)
	}
}
