//go:build linux && (amd64 || arm64)

package integration

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/ims/internal/api"
	"github.com/ellanetworks/ims/internal/n5"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/imsxml"
	"github.com/ellanetworks/ims/sip/pidf"
	"github.com/ellanetworks/ims/sip/ua"
	"github.com/ellanetworks/ims/testue"
	"github.com/ellanetworks/ims/ue"
)

func (s *scene) enableEmergency() {
	s.t.Helper()

	s.enableEmergencyVia(map[string]any{"host": "192.0.2.91", "transport": "tcp"})
}

func (s *scene) enableEmergencyVia(address map[string]any) {
	s.t.Helper()

	var trunk struct {
		Result struct {
			ID string `json:"id"`
		} `json:"result"`
	}

	s.post("/api/v1/sip-trunks", map[string]any{
		"name": "PSAP", "addresses": []map[string]any{address},
		"domain": "psap." + carrierDomain, "trusted": true, "emergency": true, "keepalive_interval": 0,
	}, &trunk)
	s.post("/api/v1/emergency-routes", map[string]any{
		"name": "Default", "trunks": []string{trunk.Result.ID},
	}, nil)

	e := settings.DefaultEmergency()

	body := api.Emergency{
		Enabled: true, Reason: e.Reason, ServiceURNs: e.ServiceURNs,
		Provider: &api.ProviderInfo{Name: "Example Mobile", Contact: "tel:+15550100", Languages: []string{"en"}},
	}

	for _, n := range e.Numbers {
		body.Numbers = append(body.Numbers, api.EmergencyNumber{Number: n.Number, ServiceURN: n.ServiceURN, Action: string(n.Action)})
	}

	s.put("/api/v1/emergency", body)
}

func (s *scene) emergencyUE(i int, of subscriber) *testue.UE {
	s.t.Helper()

	return s.newDevice(i, of, false, testue.Config{Emergency: true, MMTel: testue.MMTelConfig{AcceptCalls: true}})
}

// TS 24.229 clause 5.2.10.5
func alternativeService(t *testing.T, ctx context.Context, c *testue.Call, urn string) {
	t.Helper()

	res, err := c.Wait(ctx)
	if rerr, ok := errors.AsType[*ue.ResponseError](err); !ok || rerr.Response.StatusCode != 380 {
		t.Fatalf("Wait = %v, %v, want 380", res, err)
	}

	if contacts, _ := res.Header.Contacts(); len(contacts) != 1 || contacts[0].URI.String() != urn {
		t.Errorf("Contact = %q, want <%s>", res.Header.Values("Contact"), urn)
	}

	doc, err := imsxml.Decode(res.Body)
	if err != nil || doc.AlternativeService == nil || !doc.AlternativeService.HasType(imsxml.TypeEmergency) {
		t.Errorf("380 body %q, %v: want an emergency alternative service", res.Body, err)
	}

	ended(t, c, testue.Rejected)
}

// TS 24.229 clause 5.2.10.5
// TS 23.167 clause 6.1
func TestEmergencyWhileDisabled(t *testing.T) {
	s := newScene(t)
	ctx := s.ctx()

	a := s.caller(0, false, testue.Config{})

	for target, urn := range map[string]string{
		"urn:service:sos":                     settings.SOSURN,
		"urn:service:sos.fire":                settings.SOSURN + ".fire",
		"tel:911;phone-context=" + domain:     settings.SOSURN,
		"sip:112@" + domain + ";user=phone":   settings.SOSURN,
		"urn:service:sos.unknown-sub-service": settings.SOSURN,
	} {
		c := invite(t, a, target, testue.CallOptions{})
		alternativeService(t, ctx, c, urn)

		if rec := s.callRecord(c); rec.Emergency == nil || rec.Emergency.ServiceURN != urn || rec.SIPStatus != 380 {
			t.Errorf("call record %+v, want a refused emergency call to %s", rec, urn)
		}
	}

	e := s.emergencyUE(1, subscriberAt(0))

	err := e.Register(ctx)
	if rerr, ok := errors.AsType[*ue.ResponseError](err); !ok || rerr.Response.StatusCode != 403 {
		t.Fatalf("emergency Register = %v, want 403", err)
	}

	b := s.caller(1, false, testue.Config{})
	connect(t, ctx, b, a, phone(0), testue.CallOptions{})
}

// TS 24.229 clause 5.1.6.2
// TS 24.229 clause 5.2.10.1
// TS 24.229 clause 5.4.8.2
func TestEmergencyRegistrationBesideTheNormalOne(t *testing.T) {
	for name, host := range map[string]int{"another address": 2, "the same address": 0} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t)
			s.enableEmergency()

			ctx := s.ctx()

			a := s.caller(0, false, testue.Config{})
			b := s.caller(1, false, testue.Config{})

			e := s.emergencyUE(host, subscriberAt(0))
			s.register(e)

			connect(t, ctx, b, a, phone(0), testue.CallOptions{})

			select {
			case c := <-e.MMTel().Calls():
				t.Fatalf("the emergency contact got the call %s", callID(c))
			case <-time.After(500 * time.Millisecond):
			}

			connect(t, ctx, a, b, phone(1), testue.CallOptions{})

			failed(t, ctx, invite(t, e, phone(1), testue.CallOptions{}), 403)
			alternativeService(t, ctx, invite(t, e, "urn:service:sos", testue.CallOptions{}), settings.SOSURN)

			if err := a.Reregister(ctx); err != nil {
				t.Fatalf("Reregister: %v", err)
			}

			if err := e.Deregister(ctx); !errors.Is(err, ue.ErrEmergencyDeregistration) {
				t.Fatalf("emergency Deregister = %v", err)
			}

			contacts := s.registeredContacts(subscriberAt(0).impi)
			if len(contacts) != 2 || slices.IndexFunc(contacts, func(c api.RegisteredContactResponse) bool { return c.Emergency }) < 0 {
				t.Fatalf("contacts %+v, want the normal and the emergency one", contacts)
			}

			if err := a.Deregister(ctx); err != nil {
				t.Fatalf("Deregister: %v", err)
			}

			contacts = s.registeredContacts(subscriberAt(0).impi)
			if len(contacts) != 1 || !contacts[0].Emergency {
				t.Fatalf("contacts %+v, want only the emergency one", contacts)
			}

			failed(t, ctx, invite(t, b, phone(0), testue.CallOptions{}), 480)
		})
	}
}

func (s *scene) registeredContacts(impi string) []api.RegisteredContactResponse {
	s.t.Helper()

	var out []api.RegisteredContactResponse

	for _, reg := range s.registrations(impi).Items {
		if reg.IMPI != impi {
			continue
		}

		for _, set := range reg.ImplicitRegistrationSets {
			out = append(out, set.Contacts...)
		}
	}

	return out
}

var psapSIP = netip.MustParseAddrPort("127.0.0.4:5060")

var (
	eutraCell = rx.UserLocation{UserLocationInfo: []byte{130, 0x00, 0xf1, 0x10, 0x00, 0x01, 0x00, 0xf1, 0x10, 0x00, 0x00, 0x00, 0x07}}
	nrCell    = n5.UserLocation{NrLocation: &n5.NrLocation{
		TAI:  n5.Tai{PlmnID: n5.PlmnIDNid{MCC: "001", MNC: "01"}, TAC: "000001"},
		NCGI: n5.Ncgi{PlmnID: n5.PlmnIDNid{MCC: "001", MNC: "01"}, NrCellID: "00000001A"},
	}}
)

func newPSAPScene(t *testing.T, iface string) (*scene, *carrier) {
	t.Helper()

	psap := newCarrier(t, psapSIP)
	psap.tr = sip.TCP

	return newEmergencyCallScene(t, iface), psap
}

func newEmergencyCallScene(t *testing.T, iface string) *scene {
	t.Helper()

	s := newPolicyScene(t, iface, withIBCF(time.Minute))

	s.enableEmergencyVia(map[string]any{"host": psapSIP.Addr().String(), "port": psapSIP.Port(), "transport": "tcp"})

	for rat, id := range map[string]string{"eutra": "0000007", "nr": "00000001A"} {
		s.post("/api/v1/cell-locations", map[string]any{
			"cell":     map[string]any{"rat": rat, "mcc": "001", "mnc": "01", "cell_identity": id},
			"latitude": 45.5, "longitude": -73.25, "radius_m": 300,
		}, nil)
	}

	return s
}

// TS 24.229 clause 5.2.10.3
// TS 24.229 clause 5.11.2
// RFC 7852 section 6.1
func TestEmergencyCallToThePSAP(t *testing.T) {
	for name, tc := range map[string]struct {
		iface     string
		emergency bool
		target    string
		pani      string
		cell      string
	}{
		"emergency registration": {
			policyRx, true, "urn:service:sos", "3GPP-E-UTRAN;utran-cell-id-3gpp=0010100010000007;network-provided", "001-01-0000007",
		},
		"normal registration": {
			policyRx, false, "tel:911;phone-context=" + domain, "3GPP-E-UTRAN;utran-cell-id-3gpp=0010100010000007;network-provided",
			"001-01-0000007",
		},
		"N5": {
			policyN5, true, "urn:service:sos", "3GPP-NR;utran-cell-id-3gpp=0010100000100000001A;network-provided", "001-01-00000001A",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, psap := newPSAPScene(t, tc.iface)
			ctx := s.ctx()

			var u *testue.UE
			if tc.emergency {
				u = s.emergencyUE(0, subscriberAt(0))
				s.register(u)
			} else {
				u = s.caller(0, false, testue.Config{})
			}

			c := invite(t, u, tc.target, testue.CallOptions{})

			in := psap.next("invite").req
			m := in.Message()

			if m.URI.String() != settings.SOSURN {
				t.Errorf("Request-URI %s, want %s", m.URI, settings.SOSURN)
			}

			if got := values(m, "Resource-Priority"); got != "esnet.1" {
				t.Errorf("Resource-Priority %q, want esnet.1", got)
			}

			if got := m.Header.Values("Call-Info"); len(got) != 2 {
				t.Errorf("Call-Info %q, want the provider and the service information", got)
			}

			if !m.Header.Has("P-Asserted-Identity") {
				t.Error("no P-Asserted-Identity at the PSAP")
			}

			if !slices.Contains(m.Header.Values("P-Access-Network-Info"), tc.pani) {
				t.Errorf("P-Access-Network-Info %q, want %s", m.Header.Values("P-Access-Network-Info"), tc.pani)
			}

			geo := m.Header.Values("Geolocation")
			id := between(strings.Join(geo, ","), "<cid:", ">")
			loc, ok, _ := m.Content().ByContentID(id)

			if len(geo) != 1 || !ok || loc.MediaType() != pidf.ContentType || !strings.Contains(string(loc.Body), ">45.5 -73.25<") {
				t.Errorf("Geolocation %q, location %q, want the network location of the cell", geo, loc.Body)
			}

			answerWithOffer(t, in)

			if res, err := c.Wait(ctx); err != nil || res.StatusCode != 200 {
				t.Fatalf("Wait = %v, %v", res, err)
			}

			psap.next("established")

			if err := c.Bye(ctx); err != nil {
				t.Fatalf("Bye: %v", err)
			}

			psap.next("bye")
			ended(t, c, testue.LocalBye)

			want := api.EmergencyCall{
				ServiceURN: settings.SOSURN, Cell: tc.cell, Route: "Default", LocationMethod: "Cell", LocationUncertaintyM: 300,
			}
			if rec := s.callRecord(c); rec.Emergency == nil || *rec.Emergency != want || rec.OutTrunkName != "PSAP" {
				t.Errorf("call record %+v, emergency %+v, want %+v through the PSAP trunk", rec, rec.Emergency, want)
			}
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

const (
	unregisteredIMSI   = "001010000000009"
	unregisteredMSISDN = "15550009"
	unregisteredIMEISV = "3569380356438901"
)

var unregisteredUE = n5.UEIdentityInfo{
	SUPI: "imsi-" + unregisteredIMSI, GPSI: "msisdn-" + unregisteredMSISDN, PEI: "imeisv-" + unregisteredIMEISV,
}

func (s *scene) unregisteredPhone(i int) *carrier {
	s.t.Helper()

	var phone *carrier

	s.host(i).ns.Do(func() { phone = newCarrier(s.t, netip.AddrPortFrom(ueAddrsAt(i)[0].Addr(), 5060)) })

	return phone
}

// TS 24.229 clause 5.1.6.8.2
func (c *carrier) anonymousEmergencyCall() *ua.Outgoing {
	c.t.Helper()

	pcscf := netip.AddrPortFrom(imsAddrs[0].Addr(), pcscfPort)

	req := sip.NewRequest("INVITE", sip.URI{Scheme: "urn", Opaque: "service:sos"})
	req.Header.Add("Route", "<sip:"+pcscf.String()+";lr>")
	req.Header.Add("From", "<sip:anonymous@anonymous.invalid>")
	req.Header.Add("To", "<urn:service:sos>")
	req.Header.Add("Contact", `<sip:`+c.addr.String()+`>;+sip.instance="<urn:gsma:imei:35693803-564389-0>"`)
	ip := c.addr.Addr().String()
	req.SetBodies(ua.SDP([]byte("v=0\r\no=- 1 1 IN IP4 " + ip + "\r\ns=-\r\nc=IN IP4 " + ip +
		"\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n")))

	o, err := c.a.Invite(context.Background(), req, c.handler())
	if err != nil {
		c.t.Fatal(err)
	}

	return o
}

// TS 24.229 clause 5.2.10.2
// TS 23.167 clause 7.4
func TestUnregisteredEmergencyCallToThePSAP(t *testing.T) {
	for name, iface := range map[string]string{"Rx": policyRx, "N5": policyN5} {
		t.Run(name, func(t *testing.T) {
			s, psap := newPSAPScene(t, iface)
			phone := s.unregisteredPhone(3)

			phone.anonymousEmergencyCall()

			in := psap.next("invite").req
			m := in.Message()

			want := []string{"<tel:+" + unregisteredMSISDN + ">", "<sip:" + unregisteredIMSI + "@ims.mnc001.mcc001.3gppnetwork.org>"}
			if got := m.Header.Values("P-Asserted-Identity"); !slices.Equal(got, want) {
				t.Errorf("P-Asserted-Identity %q, want %q", got, want)
			}

			if m.URI.String() != settings.SOSURN || len(m.Header.Values("Geolocation")) != 1 {
				t.Errorf("Request-URI %s, Geolocation %q, want the URN and the network location", m.URI, m.Header.Values("Geolocation"))
			}

			answerWithOffer(t, in)

			e := phone.next("established")
			psap.next("established")

			if err := e.s.Bye(s.ctx(), ua.Change{}, nil); err != nil {
				t.Fatalf("Bye: %v", err)
			}

			psap.next("bye")
		})
	}
}
