package pcscf

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ellanetworks/ims/internal/callrecords"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/imsxml"
	"github.com/ellanetworks/ims/sip/siptest"
)

type emergencySettings struct {
	mu sync.Mutex
	e  settings.Emergency
}

func (s *emergencySettings) list() emergency.List {
	s.mu.Lock()
	defer s.mu.Unlock()

	return emergency.NewList(s.e, homedomain.New(homeDomain))
}

func (s *emergencySettings) set(edit func(*settings.Emergency)) {
	s.mu.Lock()
	defer s.mu.Unlock()

	edit(&s.e)
}

func withEmergency(e *emergencySettings) func(*Config) {
	return func(c *Config) { c.Emergency = e.list }
}

func newEmergencySettings(edit func(*settings.Emergency)) *emergencySettings {
	s := &emergencySettings{e: settings.DefaultEmergency()}
	if edit != nil {
		s.set(edit)
	}

	return s
}

// TS 24.229 clause 5.2.10.5
func wantAlternativeService(t *testing.T, s *ipsecScene, res *sip.Response, token, urn, action string) {
	t.Helper()

	wantStatus(t, res, 380)

	if pai := res.Header.Values("P-Asserted-Identity"); !slices.Equal(pai, []string{"<sip:" + token + "@" + s.pcscf.String() + ";lr;ob>"}) {
		t.Errorf("P-Asserted-Identity = %q, want the Path of the registration", pai)
	}

	if contact := res.Header.Values("Contact"); !slices.Equal(contact, []string{"<" + urn + ">"}) {
		t.Errorf("Contact = %q, want <%s>", contact, urn)
	}

	if ct := res.Header.Get("Content-Type"); ct != imsxml.ContentType {
		t.Errorf("Content-Type = %q, want %s", ct, imsxml.ContentType)
	}

	doc, err := imsxml.Decode(res.Body)
	if err != nil {
		t.Fatalf("body %q: %v", res.Body, err)
	}

	a := doc.AlternativeService
	if doc.Version != "1" || a == nil || !slices.Equal(a.Types, []string{imsxml.TypeEmergency}) || a.Reason == "" ||
		a.Action != action {
		t.Errorf("body = %q, want version 1, type emergency, a reason and action %q", res.Body, action)
	}
}

func emergencyInvite(t *testing.T, s *ipsecScene, u *ue, uri string) *sip.Request {
	t.Helper()

	return s.ueInvite(u, func(r *sip.Request) {
		r.URI = mustURI(t, uri)
		r.Header.Set("To", "<"+uri+">")
	})
}

func TestEmergencyCallIsRefused(t *testing.T) {
	var rec *callrecords.Recorder

	s, u := newIPsecRegScene(t, func(c *Config) {
		rec = callrecords.New(callrecords.Config{Store: c.Registrations.(*db.DB)})
		c.Records = rec
	})

	t.Cleanup(func() { _ = rec.Close(context.Background()) })

	token, _ := s.registerOverIPsec(u)

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "urn:service:sos.police"))
	wantAlternativeService(t, s, lastResponse(t, u), token, "urn:service:sos.police", "")
	s.scscf.RecvNone(quiet)

	r := s.callRecord(t, rec)
	if r.SIPStatus != 380 || r.RequestedParty != "urn:service:sos.police" || r.EndedBy != db.PartyNetwork {
		t.Errorf("record %+v, want a 380 from the network to the emergency URN", r)
	}
}

// TS 24.229 clause 5.2.10.4
// TS 24.229 clause 5.2.10.5
func TestEmergencyIdentifiersWhileDisabled(t *testing.T) {
	for uri, urn := range map[string]string{
		"urn:service:sos":                                       "urn:service:sos",
		"URN:Service:SOS.Fire":                                  "urn:service:sos.fire",
		"urn:service:sos.coast-guard":                           "urn:service:sos",
		"urn:service:sos.ecall.manual":                          "urn:service:sos",
		"tel:911":                                               "urn:service:sos",
		"tel:1-1-2;phone-context=" + homeDomain:                 "urn:service:sos",
		"sip:911@" + homeDomain + ";user=phone":                 "urn:service:sos",
		"sip:112;phone-context=x@" + homeDomain + ";user=phone": "urn:service:sos",
		"sip:112@" + homeDomain:                                 "urn:service:sos",
	} {
		t.Run(uri, func(t *testing.T) {
			s, u := newIPsecRegScene(t)
			token, _ := s.registerOverIPsec(u)

			u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, uri))
			wantAlternativeService(t, s, lastResponse(t, u), token, urn, "")
			s.scscf.RecvNone(quiet)
		})
	}
}

func TestNotEmergencyIdentifiers(t *testing.T) {
	for _, uri := range []string{
		"tel:+911",
		"tel:+15559110000",
		"tel:9110",
		"sip:911@example.com",
		"sip:sos@" + homeDomain,
		"urn:service:counseling",
	} {
		t.Run(uri, func(t *testing.T) {
			s, u := newIPsecRegScene(t)
			s.registerOverIPsec(u)

			u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, uri))

			if req, _ := s.scscf.RecvRequest(); req.Method != "INVITE" || req.URI.String() != mustURI(t, uri).String() {
				t.Fatalf("S-CSCF got %s %s, want the INVITE to %s", req.Method, req.URI, uri)
			}
		})
	}
}

// TS 24.229 clause 5.2.10.1
// TS 24.229 clause 5.2.10.5
func TestEmergencyNumberAsksForEmergencyRegistration(t *testing.T) {
	e := newEmergencySettings(func(e *settings.Emergency) {
		e.Enabled = true
		e.Numbers = append(e.Numbers, settings.EmergencyNumber{
			Number: "999", ServiceURN: settings.SOSURN + ".police", Action: settings.EmergencyAlternativeService,
		})
	})

	s, u := newIPsecRegScene(t, withEmergency(e))
	token, _ := s.registerOverIPsec(u)

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "tel:999"))
	wantAlternativeService(t, s, lastResponse(t, u), token, "urn:service:sos.police", imsxml.ActionEmergencyRegistration)
	s.scscf.RecvNone(quiet)

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "tel:911"))
	wantAlternativeService(t, s, lastResponse(t, u), token, settings.SOSURN, "")
	s.scscf.RecvNone(quiet)
}

func TestEmergencyNumbersFollowTheSettings(t *testing.T) {
	e := newEmergencySettings(nil)
	s, u := newIPsecRegScene(t, withEmergency(e))
	s.registerOverIPsec(u)

	e.set(func(e *settings.Emergency) { e.Numbers = e.Numbers[:1] })

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "tel:911"))

	if req, _ := s.scscf.RecvRequest(); req.Method != "INVITE" {
		t.Fatalf("S-CSCF got %s, want the INVITE to 911 once 911 is no longer an emergency number", req.Method)
	}
}

func TestEmergencyStandaloneRequestIsRefused(t *testing.T) {
	s, u := newIPsecRegScene(t)
	token, _ := s.registerOverIPsec(u)

	r := siptest.NewRequest("MESSAGE", "urn:service:sos", sip.UDP, u.us.Addr())
	r.Header.Set("From", "<"+testTel+">;tag="+sip.NewTag())
	r.Header.Add("Route", "<sip:"+s.ps.String()+";lr>, "+s.serviceRoute())
	u.uc.Send(sip.UDP, s.ps, r)

	wantAlternativeService(t, s, first(u.us.RecvResponse()), token, settings.SOSURN, "")
	s.scscf.RecvNone(quiet)
}

// TS 24.341 clause 5.3.1.2
func TestShortMessageToAnEmergencyNumberIsNotIntercepted(t *testing.T) {
	s, u := newIPsecRegScene(t)
	s.registerOverIPsec(u)

	const serviceCentre = "tel:+15550000100"

	r := siptest.NewRequest("MESSAGE", serviceCentre, sip.UDP, u.us.Addr())
	r.Header.Set("From", "<"+testTel+">;tag="+sip.NewTag())
	r.Header.Set("To", "<"+serviceCentre+">")
	r.Header.Add("Route", "<sip:"+s.ps.String()+";lr>, "+s.serviceRoute())
	r.SetBody("application/vnd.3gpp.sms", []byte{0x00, 0x01, 0x02, 0x03, 0x91, 0x19, 0xf1})
	u.uc.Send(sip.UDP, s.ps, r)

	if req, _ := s.scscf.RecvRequest(); req.Method != "MESSAGE" || req.URI.String() != serviceCentre {
		t.Fatalf("S-CSCF got %s %s, want the MESSAGE to the service centre", req.Method, req.URI)
	}
}

func (s *ipsecScene) registerEmergencyOverIPsec(u *ue) string {
	s.t.Helper()

	s.ue.Send(sip.UDP, s.pcscf, u.register(s.t, s.ue.Addr(), "", func(r *sip.Request) {
		r.Header.Set("Contact", "<sip:ue@"+s.ue.Addr().String()+";sos>")
	}))

	req, f, _ := s.forwarded()
	s.answer(req, f, 401)

	res, _ := s.ue.RecvResponse()
	wantStatus(s.t, res, 401)

	server := s.securityServer(res)

	u.uc.Send(sip.UDP, s.ps, u.register(s.t, u.us.Addr(), "c4c4", func(r *sip.Request) {
		r.Header.Add("Security-Verify", server.String())
		r.Header.Set("Contact", "<sip:ue@"+u.us.Addr().String()+";sos>")
	}))

	req, f, _ = s.forwarded()
	path := onlyPath(s.t, req)

	answerRegister(s.icscf, s.scscf.Addr(), req, f, 600)
	wantStatus(s.t, first(u.us.RecvResponse()), 200)

	s.icscf.RecvNone(quiet)

	return path.User
}

// TS 24.229 clause 5.2.10.1
func TestEmergencyRegistrationIsMarked(t *testing.T) {
	e := newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })
	s, u := newIPsecRegScene(t, withEmergency(e))
	token := s.registerEmergencyOverIPsec(u)

	regs, err := s.store.ListPCSCFRegistrations(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	i := slices.IndexFunc(regs, func(r db.PCSCFRegistration) bool { return r.FlowToken == token })
	if i < 0 || !regs[i].Emergency {
		t.Fatalf("registrations %+v, want the emergency registration marked", regs)
	}
}

// TS 24.229 clause 5.2.10.3
func TestEmergencyRegistrationOnlyCarriesEmergencyRequests(t *testing.T) {
	e := newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })
	s, u := newIPsecRegScene(t, withEmergency(e))
	token := s.registerEmergencyOverIPsec(u)

	for _, uri := range []string{callee, "urn:service:counseling", "sip:" + homeDomain} {
		u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, uri))

		if res := lastResponse(t, u); res.StatusCode != 403 {
			t.Errorf("INVITE %s over the emergency registration = %q, want 403", uri, res.StartLine())
		}
	}

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "tel:911"))
	wantAlternativeService(t, s, lastResponse(t, u), token, settings.SOSURN, "")
	s.scscf.RecvNone(quiet)
}

// TS 24.229 clause 5.2.10.3
func TestEmergencyRegistrationIgnoresAlternativeServiceNumbers(t *testing.T) {
	e := newEmergencySettings(func(e *settings.Emergency) {
		e.Enabled = true
		e.Numbers[0].Action = settings.EmergencyAlternativeService
	})
	s, u := newIPsecRegScene(t, withEmergency(e))
	token := s.registerEmergencyOverIPsec(u)

	u.uc.Send(sip.UDP, s.ps, emergencyInvite(t, s, u, "tel:112"))
	wantAlternativeService(t, s, lastResponse(t, u), token, settings.SOSURN, "")
}

// TS 23.167 clause 6.1
func TestEmergencyRegisterWhileDisabled(t *testing.T) {
	s, u := newIPsecRegScene(t)

	s.ue.Send(sip.UDP, s.pcscf, u.register(t, s.ue.Addr(), "", func(r *sip.Request) {
		r.Header.Set("Contact", "<sip:ue@"+s.ue.Addr().String()+";sos>")
	}))

	res, _ := s.ue.RecvResponse()
	wantStatus(t, res, 403)

	if len(res.Body) != 0 || res.Header.Has("Content-Type") {
		t.Errorf("403 has a body %q, want none", res.Body)
	}

	s.icscf.RecvNone(quiet)
}

func TestDrainingKeepsAcceptingEmergencyRegistrations(t *testing.T) {
	e := newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })
	s, u := newIPsecRegScene(t, withEmergency(e), func(c *Config) { c.RefusingRegistrations = func() bool { return true } })

	s.ue.Send(sip.UDP, s.pcscf, u.register(t, s.ue.Addr(), "", nil))
	wantStatus(t, first(s.ue.RecvResponse()), 305)

	s.ue.Send(sip.UDP, s.pcscf, u.register(t, s.ue.Addr(), "", func(r *sip.Request) {
		r.Header.Set("Contact", "<sip:ue@"+s.ue.Addr().String()+";sos>")
	}))

	if req, _, _ := s.forwarded(); !strings.Contains(req.Header.Get("Contact"), ";sos") {
		t.Fatalf("forwarded Contact %q, want the emergency REGISTER", req.Header.Get("Contact"))
	}
}

// TS 24.229 clause 5.1.6.2
// TS 24.229 clause 5.2.10.1
func TestEmergencyAndNormalRegistrationsFromOneAddress(t *testing.T) {
	e := newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })
	s, u := newIPsecRegScene(t, withEmergency(e))
	normalToken, _ := s.registerOverIPsec(u)

	eu := newUEAt(t, ueAddr, 25700)
	emergencyToken := s.registerEmergencyOverIPsec(eu)

	if normalToken == emergencyToken {
		t.Fatalf("both registrations got the flow token %s", normalToken)
	}

	regs, err := s.store.ListPCSCFRegistrations(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(regs) != 2 || regs[0].Emergency == regs[1].Emergency {
		t.Fatalf("registrations %+v, want one normal and one emergency", regs)
	}

	for _, r := range regs {
		if !r.Emergency && len(r.ServiceRoute) == 0 {
			t.Errorf("normal registration %+v lost its Service-Route", r)
		}
	}

	established := 0

	for _, sa := range s.stored() {
		if sa.State == db.SecurityAssociationEstablished {
			established++
		}
	}

	if established != 2 {
		t.Fatalf("security associations %+v, want both registrations' established", s.stored())
	}

	u.uc.Send(sip.UDP, s.ps, s.ueInvite(u, nil))

	if req, _ := s.scscf.RecvRequest(); req.Method != "INVITE" {
		t.Fatalf("S-CSCF got %s, want the normal registration's INVITE", req.Method)
	}

	eu.uc.Send(sip.UDP, s.ps, s.ueInvite(eu, nil))

	if res := lastResponse(t, eu); res.StatusCode != 403 {
		t.Fatalf("INVITE over the emergency registration = %q, want 403", res.StartLine())
	}
}

// TS 24.229 clause 5.1.6.2
func TestEmergencyRegistrationKeepsTheOtherSecurityAssociations(t *testing.T) {
	e := newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })
	s, u := newIPsecRegScene(t, withEmergency(e))
	s.registerOverIPsec(u)

	before := s.stored()

	eu := newUEAt(t, ueAddr, 25700)
	s.registerEmergencyOverIPsec(eu)

	for _, sa := range s.stored() {
		for _, b := range before {
			if sa.ID == b.ID && !sa.ExpiresAt.Equal(b.ExpiresAt) {
				t.Fatalf("security association %d expires at %s, want %s unchanged", sa.ID, sa.ExpiresAt, b.ExpiresAt)
			}
		}
	}
}

// TS 24.229 clause 5.2.10.1
func TestEmergencyRegistrationLeavesTheRegEventSubscription(t *testing.T) {
	e := newEmergencySettings(func(e *settings.Emergency) { e.Enabled = true })
	s, u := newIPsecRegScene(t, withEmergency(e))
	s.registerOverIPsec(u)

	eu := newUEAt(t, ueAddr, 25700)
	s.registerEmergencyOverIPsec(eu)

	if !s.p.subs.has(testIMPI) {
		t.Fatal("the reg event subscription was dropped by the emergency registration")
	}
}
