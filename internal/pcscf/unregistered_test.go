package pcscf

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/ims/internal/policy"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/siptest"
)

const (
	unregisteredMSISDN = "15551230009"
	unregisteredIMSI   = "001010000000009"
	unregisteredIMEISV = "3531480000000101"
)

func withHomePLMN(c *Config) {
	c.HomePLMN = func() settings.PLMN { return settings.PLMN{MCC: "001", MNC: "01"} }
}

func answerIdentities(ids []rx.SubscriptionID, imeisv string) func(context.Context, *diameter.Message) (*diameter.Message, error) {
	return func(_ context.Context, req *diameter.Message) (*diameter.Message, error) {
		if req.CommandCode != rx.CommandAA {
			return succeed(req)
		}

		a := rx.AAAnswer{SubscriptionIDs: ids}
		if imeisv != "" {
			a.UserEquipmentInfo = &rx.UserEquipmentInfo{Type: rx.UserEquipmentIMEISV, Value: []byte(imeisv)}
		}

		return rx.NewAAAnswer(req, pcrfIdentity, a)
	}
}

func (s *ipsecScene) anonymousInvite(uri string) *sip.Request {
	r := siptest.NewRequest("INVITE", uri, sip.UDP, s.ue.Addr())
	r.Header.Set("From", "<sip:anonymous@anonymous.invalid>;tag="+sip.NewTag())
	r.Header.Set("To", "<"+uri+">")
	r.Header.Set("Contact", `<sip:`+s.ue.Addr().String()+`>;+sip.instance="<urn:gsma:imei:35314800-000001-0>"`)
	r.Header.Set("Route", "<sip:"+s.pcscf.String()+";lr>")
	r.Header.Set("P-Preferred-Identity", "<sip:353148000000010@"+homeDomain+">")

	return r
}

func (s *ipsecScene) unregisteredFinal(t *testing.T) *sip.Response {
	t.Helper()

	for {
		res, _ := s.ue.RecvResponse()
		if !res.IsProvisional() {
			return res
		}
	}
}

func enabledEmergency(c *Config) {
	withEmergency(newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true }))(c)
}

// TS 24.229 clause 5.2.10.2
// TS 29.214 clause A.5
// TS 23.003 clause 13.4B
func TestUnregisteredEmergencyCall(t *testing.T) {
	var ecscf *siptest.Socket

	pcrf := newFakePCRF(t)
	pcrf.answerWith(answerIdentities([]rx.SubscriptionID{
		{Type: rx.SubscriptionIDIMSI, Data: unregisteredIMSI}, {Type: rx.SubscriptionIDE164, Data: unregisteredMSISDN},
	}, unregisteredIMEISV))

	s, _ := newIPsecRegScene(t, pcrf.config(0), enabledEmergency, withHomePLMN, withECSCF(t, &ecscf))

	s.ue.Send(sip.UDP, s.pcscf, s.anonymousInvite("urn:service:sos"))

	_, aar := pcrf.aar()
	if aar.ServiceURN != "sos" || aar.AFRequestedData != rx.AFRequestedEPCLevelIdentities {
		t.Errorf("AAR Service-URN %q, AF-Requested-Data %d, want sos and the EPC-level identities", aar.ServiceURN, aar.AFRequestedData)
	}

	got, f := ecscf.RecvRequest()

	want := []string{"<tel:+" + unregisteredMSISDN + ">", "<sip:" + unregisteredIMSI + "@ims.mnc001.mcc001.3gppnetwork.org>"}
	if pai := got.Header.Values("P-Asserted-Identity"); !slices.Equal(pai, want) {
		t.Errorf("P-Asserted-Identity = %q, want %q", pai, want)
	}

	if got.Header.Has("P-Preferred-Identity") || got.URI.String() != "urn:service:sos" {
		t.Errorf("P-Preferred-Identity %q, Request-URI %s, want none and the URN", got.Header.Values("P-Preferred-Identity"), got.URI)
	}

	if cv := got.Header.Get("P-Charging-Vector"); strings.Contains(cv, "orig-ioi") {
		t.Errorf("P-Charging-Vector = %q, want no orig-ioi", cv)
	}

	ok := sip.NewResponse(got, 200, "")
	_ = ok.Header.SetToTag(sip.NewTag())
	ok.Header.Set("Contact", "<sip:psap@"+ecscf.Addr().String()+">")

	for _, rr := range got.Header.Values("Record-Route") {
		ok.Header.Add("Record-Route", rr)
	}

	ecscf.Send(f.Transport, f.Remote, ok)

	if res := s.unregisteredFinal(t); res.StatusCode != 200 {
		t.Fatalf("final %s, want 200", res.StartLine())
	}

	routes, _ := got.Header.Addresses("Record-Route")
	if len(routes) == 0 {
		t.Fatal("no Record-Route from the P-CSCF")
	}

	bye := siptest.NewRequest("BYE", "sip:"+s.ue.Addr().String(), sip.UDP, ecscf.Addr())
	bye.Header.Set("Call-ID", got.Header.CallID())
	bye.Header.Set("From", ok.Header.Get("To"))
	bye.Header.Set("To", got.Header.Get("From"))

	for _, r := range routes {
		bye.Header.Add("Route", "<"+r.URI.String()+">")
	}

	ecscf.Send(sip.UDP, s.pcscf, bye)

	if in, _ := s.ue.RecvRequest(); in.Method != "BYE" {
		t.Fatalf("UE got %s, want the BYE on its unprotected flow", in.StartLine())
	}
}

// TS 24.229 clause 5.2.10.2
func TestUnregisteredEmergencyCallWithoutIdentities(t *testing.T) {
	var ecscf *siptest.Socket

	pcrf := newFakePCRF(t)
	s, _ := newIPsecRegScene(t, pcrf.config(0), enabledEmergency, withHomePLMN, withECSCF(t, &ecscf))

	s.ue.Send(sip.UDP, s.pcscf, s.anonymousInvite("urn:service:sos.police"))
	pcrf.aar()

	got, _ := ecscf.RecvRequest()

	if got.Header.Has("P-Asserted-Identity") {
		t.Errorf("P-Asserted-Identity = %q, want none", got.Header.Values("P-Asserted-Identity"))
	}

	if ppi := got.Header.Values("P-Preferred-Identity"); len(ppi) != 1 {
		t.Errorf("P-Preferred-Identity = %q, want the UE's kept", ppi)
	}
}

// TS 23.003 clause 13.2
func TestUnregisteredIdentitiesOfAVisitor(t *testing.T) {
	ids := unregisteredIdentities(&policy.Identities{IMSI: "208150000000001"}, settings.PLMN{MCC: "001", MNC: "01"})
	if len(ids) != 0 {
		t.Fatalf("identities %q, want none for an IMSI of another network", ids)
	}
}

// TS 24.229 clause 5.2.10.5
func TestUnregisteredEmergencyCallWhileDisabled(t *testing.T) {
	s, _ := newIPsecRegScene(t, withEmergency(newEmergencySettings(nil)))

	s.ue.Send(sip.UDP, s.pcscf, s.anonymousInvite("urn:service:sos"))

	if res := s.unregisteredFinal(t); res.StatusCode != 380 {
		t.Fatalf("final %s, want 380", res.StartLine())
	}

	s.scscf.RecvNone(quiet)
}

// TS 24.229 clause 5.2.10.2
func TestUnregisteredNonEmergencyRefused(t *testing.T) {
	var ecscf *siptest.Socket

	s, _ := newIPsecRegScene(t, enabledEmergency, withECSCF(t, &ecscf))

	for _, r := range []*sip.Request{
		s.anonymousInvite("sip:bob@" + homeDomain),
		func() *sip.Request {
			m := s.anonymousInvite("urn:service:sos")
			m.Method = "MESSAGE"
			m.Header.Set("CSeq", "1 MESSAGE")

			return m
		}(),
	} {
		s.ue.Send(sip.UDP, s.pcscf, r)
	}

	ecscf.RecvNone(quiet)
	s.scscf.RecvNone(quiet)
}
