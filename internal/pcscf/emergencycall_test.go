package pcscf

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/ims/internal/policy"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/siptest"
)

func withECSCF(t *testing.T, ecscf **siptest.Socket) func(*Config) {
	t.Helper()

	*ecscf = siptest.NewSocket(t, netip.AddrPortFrom(loopback, 0))

	return func(c *Config) { c.ECSCFPort = (*ecscf).Addr().Port() }
}

func emergencyLocation() rx.UserLocation {
	return rx.UserLocation{
		UserLocationInfo: []byte{130, 0x00, 0xf1, 0x10, 0x00, 0x01, 0x00, 0xf1, 0x10, 0x00, 0x00, 0x00, 0x07},
		MSTimeZone:       []byte{0x0A, 0x01},
	}
}

// TS 24.229 clause 5.2.10.4
func TestEmergencyCallRoutedToTheECSCF(t *testing.T) {
	var ecscf *siptest.Socket

	s, u := newIPsecRegScene(t, withEmergency(newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })),
		withECSCF(t, &ecscf))
	s.registerOverIPsec(u)

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "tel:911"))
	wantStatus(t, first(u.us.RecvResponse()), 100)

	got, f := ecscf.RecvRequest()

	s.scscf.RecvNone(quiet)

	if got.URI.String() != "urn:service:sos" {
		t.Errorf("Request-URI = %s, want urn:service:sos", got.URI)
	}

	if routes := got.Header.Values("Route"); len(routes) != 1 ||
		!strings.HasPrefix(routes[0], "<sip:"+ecscf.Addr().String()+";lr") {
		t.Errorf("Route = %q, want only the E-CSCF", routes)
	}

	if pai := got.Header.Values("P-Asserted-Identity"); !slices.Equal(pai, []string{"<" + testIMPU + ">", "<" + testTel + ">"}) {
		t.Errorf("P-Asserted-Identity = %q, want the SIP and tel identities", pai)
	}

	if cv := got.Header.Get("P-Charging-Vector"); cv == "" || strings.Contains(cv, "orig-ioi") {
		t.Errorf("P-Charging-Vector = %q, want an icid without a type 1 orig-ioi", cv)
	}

	if slices.ContainsFunc(got.Header.Values("P-Access-Network-Info"), func(v string) bool {
		return strings.Contains(v, "network-provided")
	}) {
		t.Errorf("P-Access-Network-Info = %q, want no network location without a policy function", got.Header.Values("P-Access-Network-Info"))
	}

	ecscf.Send(f.Transport, f.Remote, s.coreResponse(got, 200, sip.NewTag()))
	wantStatus(t, first(u.us.RecvResponse()), 200)
}

// TS 29.214 clause A.10.2
// TS 24.229 clause 7.2A.4.3
func TestEmergencyCallCarriesTheNetworkLocation(t *testing.T) {
	var ecscf *siptest.Socket

	s, u, pcrf, _ := newRxIPsecScene(t, withEmergency(newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })),
		withECSCF(t, &ecscf))

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "urn:service:sos.fire"))
	wantStatus(t, first(u.us.RecvResponse()), 100)

	session, aar := pcrf.aar()
	if aar.ServiceURN != "sos.fire" || len(aar.MediaComponents) != 0 ||
		!slices.Contains(aar.SpecificActions, rx.ActionAccessNetworkInfoReport) || aar.Features&rx.FeatureNetLoc == 0 {
		t.Errorf("AAR %+v, want sos.fire, no media, the access network information report and NetLoc", aar)
	}

	if !s.p.rxReAuth(session, rx.ReAuthRequest{
		SpecificActions: []rx.SpecificAction{rx.ActionAccessNetworkInfoReport}, Location: emergencyLocation(),
	}) {
		t.Fatal("RAR for the emergency call refused")
	}

	got, _ := ecscf.RecvRequest()

	want := `3GPP-E-UTRAN;utran-cell-id-3gpp=0010100010000007;network-provided;local-time-zone="UTC-05:00";daylight-saving-time="01"`
	if !slices.Contains(got.Header.Values("P-Access-Network-Info"), want) {
		t.Errorf("P-Access-Network-Info = %q, want %s", got.Header.Values("P-Access-Network-Info"), want)
	}
}

// TS 29.214 clause A.10.2
func TestEmergencyCallForwardedWithoutLocationInTime(t *testing.T) {
	var ecscf *siptest.Socket

	s, u, pcrf, _ := newRxIPsecScene(t, withEmergency(newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })),
		withECSCF(t, &ecscf))

	start := time.Now()

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "urn:service:sos"))
	pcrf.aar()

	got, _ := ecscf.RecvRequest()

	if waited := time.Since(start); waited < EmergencyLocationWait/2 || waited > 3*EmergencyLocationWait {
		t.Errorf("forwarded after %s, want about %s", waited, EmergencyLocationWait)
	}

	if slices.ContainsFunc(got.Header.Values("P-Access-Network-Info"), func(v string) bool {
		return strings.Contains(v, "network-provided")
	}) {
		t.Errorf("P-Access-Network-Info = %q, want no network location", got.Header.Values("P-Access-Network-Info"))
	}
}

// TS 23.167 clause 6.2.1
func TestEmergencyCallSurvivesARefusedPolicy(t *testing.T) {
	var ecscf *siptest.Socket

	s, u, pcrf, _ := newRxIPsecScene(t, withEmergency(newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })),
		withECSCF(t, &ecscf))
	pcrf.answerWith(refuseAA)

	invite := emergencyInvite(t, s, u, "urn:service:sos")
	invite.SetBody("application/sdp", sdpBody(ueAddr.String(), "4000"))
	u.uc.Send(sip.UDP, s.ps, invite)
	wantStatus(t, first(u.us.RecvResponse()), 100)
	pcrf.aar()

	got, f := ecscf.RecvRequest()
	tag := sip.NewTag()

	ok := s.coreResponse(got, 200, tag)
	ok.SetBody("application/sdp", sdpBody("192.0.2.9", "5000"))
	ecscf.Send(f.Transport, f.Remote, ok)

	pcrf.aar()
	wantStatus(t, first(u.us.RecvResponse()), 200)
	ecscf.RecvNone(quiet)
}

func TestNetworkPANI(t *testing.T) {
	for name, tc := range map[string]struct {
		loc  *policy.Location
		want string
	}{
		"EPS": {
			&policy.Location{Access: policy.AccessEPS, MCC: "310", MNC: "410", TAC: "00A1", CellID: "019C501"},
			"3GPP-E-UTRAN;utran-cell-id-3gpp=31041000A1019C501;network-provided",
		},
		"NR with time zone": {
			&policy.Location{
				Access: policy.Access5GS, MCC: "001", MNC: "01", TAC: "000001", CellID: "00000001A",
				TimeZone: &policy.TimeZone{Offset: 5*time.Hour + 45*time.Minute},
			},
			`3GPP-NR;utran-cell-id-3gpp=0010100000100000001A;network-provided;local-time-zone="UTC+05:45";daylight-saving-time="00"`,
		},
		"E-UTRA over 5GC": {
			&policy.Location{Access: policy.Access5GS, MCC: "001", MNC: "001", TAC: "000002", CellID: "0000007"},
			"3GPP-E-UTRAN;utran-cell-id-3gpp=0010010000020000007;network-provided",
		},
	} {
		if got, ok := networkPANI(tc.loc); !ok || got != tc.want {
			t.Errorf("%s: networkPANI = %q, %t, want %q", name, got, ok, tc.want)
		}
	}

	for name, loc := range map[string]*policy.Location{
		"none":    nil,
		"no TAC":  {MCC: "001", MNC: "01", CellID: "0000007"},
		"no cell": {MCC: "001", MNC: "01", TAC: "0001"},
	} {
		if got, ok := networkPANI(loc); ok {
			t.Errorf("%s: networkPANI = %q, want none", name, got)
		}
	}
}

func TestEmergencyIdentities(t *testing.T) {
	associated := []string{testIMPU, testTel}

	for name, tc := range map[string]struct{ asserted, want []string }{
		"SIP":  {[]string{testIMPU}, []string{testIMPU, testTel}},
		"tel":  {[]string{testTel}, []string{testTel, testIMPU}},
		"both": {[]string{testIMPU, testTel}, []string{testIMPU, testTel}},
	} {
		if got := emergencyIdentities(slices.Clone(tc.asserted), associated); !slices.Equal(got, tc.want) {
			t.Errorf("%s: emergencyIdentities = %q, want %q", name, got, tc.want)
		}
	}
}
