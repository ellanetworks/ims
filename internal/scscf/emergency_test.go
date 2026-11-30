package scscf

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/cx"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/siptest"
)

func (h *harness) newEmergencyUE() *ue {
	u := h.newUE()
	u.contact += ";sos"

	return u
}

func (u *ue) emergencyOptions(o registerOptions) registerOptions {
	o.contact = "<" + u.contact + ">"
	return o
}

func responseContacts(t *testing.T, res *sip.Response) []string {
	t.Helper()

	cs, err := res.Header.Contacts()
	if err != nil {
		t.Fatalf("Contact: %v", err)
	}

	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.URI.String())
	}

	return out
}

func (h *harness) bindings() []db.Binding {
	h.t.Helper()

	var out []db.Binding

	for _, reg := range h.registrations(testIMPI) {
		out = append(out, liveAt(reg.Bindings, h.clock.Now())...)
	}

	return out
}

func (h *harness) wantBindings(normalCount, emergencyCount int) {
	h.t.Helper()

	b := h.bindings()
	if len(normal(b)) != normalCount || len(emergencyOnes(b)) != emergencyCount {
		h.t.Fatalf("bindings %+v, want %d normal and %d emergency", b, normalCount, emergencyCount)
	}
}

// TS 24.229 clause 5.4.8.2
// TS 29.228 annex G
func TestEmergencyRegistrationAlone(t *testing.T) {
	h := newHarness(t)
	e := h.newEmergencyUE()

	res := e.register(e.emergencyOptions(registerOptions{}))

	if sar := h.hss.wantSAR(t, cx.AssignmentUnregisteredUser); !slices.Equal(sar.PublicIdentities, []string{testIMPU}) {
		t.Fatalf("SAR = %+v, want UNREGISTERED_USER for %s", sar, testIMPU)
	}

	if res.Header.Has("Service-Route") {
		t.Errorf("Service-Route = %q, want none", res.Header.Values("Service-Route"))
	}

	if got := responseContacts(t, res); !slices.Equal(got, []string{e.contact}) {
		t.Errorf("Contact = %v, want only %s", got, e.contact)
	}

	if b := h.bindings(); len(b) != 1 || !b[0].Emergency {
		t.Fatalf("bindings %+v, want one emergency binding", b)
	}

	h.clock.Advance(3600*time.Second + sweepInterval)

	h.hss.wantSAR(t, cx.AssignmentTimeoutDeregistration)
	h.wantUnregistered()
}

// TS 24.229 clause 5.4.8.2
// TS 29.228 annex G
func TestEmergencyRegistrationBesideNormal(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	e := h.newEmergencyUE()

	u.register(registerOptions{})
	h.hss.wantSAR(t, cx.AssignmentRegistration)

	res := e.register(e.emergencyOptions(registerOptions{}))

	h.hss.noCx(t)

	if got := responseContacts(t, res); !slices.Equal(got, []string{e.contact}) {
		t.Errorf("emergency 200 Contact = %v, want only %s", got, e.contact)
	}

	h.wantBindings(1, 1)

	res = u.register(registerOptions{})

	h.hss.nextSAR(t)

	if got := responseContacts(t, res); slices.Contains(got, e.contact) {
		t.Errorf("normal 200 Contact = %v, want no emergency contact", got)
	}

	h.wantBindings(1, 1)
}

// TS 24.229 clause 5.4.8.2
func TestNewEmergencyRegistrationReplacesTheOld(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	first, second := h.newEmergencyUE(), h.newEmergencyUE()

	u.register(registerOptions{})
	h.hss.nextSAR(t)

	first.register(first.emergencyOptions(registerOptions{}))
	second.register(second.emergencyOptions(registerOptions{}))
	h.hss.noCx(t)

	b := emergencyOnes(h.bindings())
	if len(b) != 1 || b[0].Contact.URI != second.contact {
		t.Fatalf("emergency bindings %+v, want only %s", b, second.contact)
	}

	h.wantBindings(1, 1)
}

// TS 24.229 clause 5.4.8.3
func TestEmergencyDeregistrationRefused(t *testing.T) {
	h := newHarness(t)
	e := h.newEmergencyUE()

	e.register(e.emergencyOptions(registerOptions{}))
	h.hss.nextSAR(t)

	wantStatus(t, e.send(e.emergencyOptions(registerOptions{expires: "0"})), 501)
	wantStatus(t, e.send(registerOptions{contact: "<" + e.contact + ">;expires=0"}), 501)

	h.wantBindings(0, 1)
	h.hss.noCx(t)
}

// TS 29.228 annex G
func TestNormalDeregistrationKeepsTheEmergencyOne(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	e := h.newEmergencyUE()

	u.register(registerOptions{})
	h.hss.nextSAR(t)
	e.register(e.emergencyOptions(registerOptions{}))

	nonce := u.challenged(registerOptions{expires: "0"})
	wantStatus(t, u.send(registerOptions{expires: "0", auth: u.protected(nonce, testVector.XRES)}), 200)

	h.hss.wantSAR(t, cx.AssignmentUnregisteredUser)
	h.wantBindings(0, 1)

	wantStatus(t, u.send(registerOptions{contact: "*", expires: "0", auth: u.protected(nonce, testVector.XRES)}), 481)
	h.wantBindings(0, 1)
}

// TS 29.228 annex G
func TestNormalExpiryKeepsTheEmergencyOne(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	e := h.newEmergencyUE()

	u.register(registerOptions{expires: "600"})
	h.hss.nextSAR(t)
	e.register(e.emergencyOptions(registerOptions{expires: "1200"}))

	h.clock.Advance(600*time.Second + sweepInterval)

	h.hss.wantSAR(t, cx.AssignmentUnregisteredUser)
	h.wantBindings(0, 1)

	h.clock.Advance(600 * time.Second)

	h.hss.wantSAR(t, cx.AssignmentTimeoutDeregistration)
	h.wantUnregistered()
}

// TS 29.228 annex G
func TestEmergencyExpiryLeavesTheNormalOne(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	e := h.newEmergencyUE()

	u.register(registerOptions{expires: "1200"})
	h.hss.nextSAR(t)
	e.register(e.emergencyOptions(registerOptions{expires: "600"}))

	h.clock.Advance(600*time.Second + sweepInterval)

	h.hss.noCx(t)
	h.wantBindings(1, 0)
}

// TS 24.229 clause 5.4.8.2
func TestEmergencyRegistrationExpiresFromTheSettings(t *testing.T) {
	h := newHarness(t)
	h.cfg.EmergencyExpires = func() time.Duration { return 900 * time.Second }
	h.restart()

	e := h.newEmergencyUE()
	res := e.register(e.emergencyOptions(registerOptions{expires: "86400"}))

	c, err := sip.ParseAddress(res.Header.Get("Contact"))
	if err != nil {
		t.Fatal(err)
	}

	if got, _ := c.Params.Get("expires"); got != "900" {
		t.Fatalf("expires = %s, want 900", got)
	}
}

// TS 23.167 clause 4.1
func TestEmergencyRegistrationOfABarredSet(t *testing.T) {
	h := newHarness(t)
	h.hss.set(func(f *fakeHSS) {
		for i := range f.subscriptions[0].ServiceProfiles {
			for j := range f.subscriptions[0].ServiceProfiles[i].PublicIdentities {
				f.subscriptions[0].ServiceProfiles[i].PublicIdentities[j].Barred = true
			}
		}
	})

	u := h.newUE()
	nonce := u.challenged(registerOptions{})
	wantStatus(t, u.send(registerOptions{auth: u.protected(nonce, testVector.XRES)}), 403)

	drainSARs(h)

	e := h.newEmergencyUE()
	res := e.register(e.emergencyOptions(registerOptions{}))

	h.hss.wantSAR(t, cx.AssignmentUnregisteredUser)

	if res.Header.Has("P-Associated-URI") {
		t.Errorf("P-Associated-URI = %q, want none for an all-barred set", res.Header.Values("P-Associated-URI"))
	}

	h.wantBindings(0, 1)
}

func drainSARs(h *harness) {
	for {
		select {
		case <-h.hss.sars:
		case <-time.After(50 * time.Millisecond):
			return
		}
	}
}

// TS 24.229 clause 5.4.8.2
func TestNoThirdPartyRegisterForEmergency(t *testing.T) {
	as := siptest.NewSocket(t, netip.AddrPortFrom(loopback, 0))

	h := newHarness(t)
	withRegisterAS(h, as, cx.DefaultHandlingSessionContinued)

	e := h.newEmergencyUE()
	e.register(e.emergencyOptions(registerOptions{}))

	as.RecvNone(100 * time.Millisecond)
}

// TS 24.229 clause 5.4.8.7
// TS 24.229 clause 5.4.2.1.2
func TestNoNotifyForEmergency(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	p := h.newPCSCF()

	ueSub, pcscfSub := h.subscribeBoth(u, p, registerOptions{})

	e := h.newEmergencyUE()
	e.register(e.emergencyOptions(registerOptions{expires: "120"}))
	ueSub.noNotify()
	pcscfSub.noNotify()

	h.clock.Advance(120*time.Second + sweepInterval)
	ueSub.noNotify()
	pcscfSub.noNotify()

	e.register(e.emergencyOptions(registerOptions{}))
	ueSub.noNotify()
	pcscfSub.noNotify()

	u.register(registerOptions{})
	ueSub.recvNotify()

	n := pcscfSub.recvNotify()
	for _, reg := range n.info.Registrations {
		for _, c := range reg.Contacts {
			if strings.Contains(c.URI, ";sos") {
				t.Fatalf("NOTIFY lists the emergency contact %s", c.URI)
			}
		}
	}
}

// TS 24.229 clause 5.4.8.6
func TestRegEventSubscribeFromAnEmergencyContact(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	u.register(registerOptions{})

	e := h.newEmergencyUE()
	e.register(e.emergencyOptions(registerOptions{}))

	s := h.ueSubscriber(e)
	s.contact = e.contact

	wantStatus(t, s.subscribe("600000"), 489)
}

// TS 24.229 clause 5.4.3.3
func TestTerminatingSkipsEmergencyContacts(t *testing.T) {
	sh := newSessionHarness(t)

	eterm := siptest.NewSocket(t, netip.AddrPortFrom(loopback, 0))
	e := sh.newEmergencyUE()
	e.path = "<sip:term@" + eterm.Addr().String() + ";lr>"
	e.register(e.emergencyOptions(registerOptions{}))

	sh.icscf.Send(sip.UDP, sh.scscf, sh.terminating("OPTIONS", testTel))

	got, f := sh.term.RecvRequest()
	if got.URI.String() != sh.ue.contact {
		t.Fatalf("Request-URI = %s, want the normal contact %s", got.URI, sh.ue.contact)
	}

	reply(t, sh.term, got, f, 200, "ue")
	final(t, sh.icscf)

	eterm.RecvNone(100 * time.Millisecond)
}

// TS 24.229 clause 5.4.3.3
// TS 29.228 annex G
func TestTerminatingToAnEmergencyOnlyUser(t *testing.T) {
	h := newHarness(t)
	sh := newSessionHarnessOn(t, h, nil)

	nonce := sh.ue.challenged(registerOptions{expires: "0"})
	wantStatus(t, sh.ue.send(registerOptions{expires: "0", auth: sh.ue.protected(nonce, testVector.XRES)}), 200)

	eterm := siptest.NewSocket(t, netip.AddrPortFrom(loopback, 0))
	e := h.newEmergencyUE()
	e.path = "<sip:term@" + eterm.Addr().String() + ";lr>"
	e.register(e.emergencyOptions(registerOptions{}))

	drainSARs(h)

	sh.icscf.Send(sip.UDP, sh.scscf, sh.terminating("INVITE", testTel))

	if res := final(t, sh.icscf); res.StatusCode != 480 {
		t.Fatalf("got %q, want 480", res.StartLine())
	}

	eterm.RecvNone(100 * time.Millisecond)
	h.hss.noCx(t)
}

// TS 29.228 clause 6.1.3
// TS 24.229 clause 5.4.8.4
func TestRTRKeepsEmergencyRegistrations(t *testing.T) {
	for _, reason := range []cx.ReasonCode{cx.ReasonPermanentTermination, cx.ReasonRemoveSCSCF} {
		t.Run(reason.String(), func(t *testing.T) {
			h := newHarness(t)
			u := h.newUE()
			e := h.newEmergencyUE()

			u.register(registerOptions{})
			h.hss.nextSAR(t)
			e.register(e.emergencyOptions(registerOptions{}))

			a, err := h.reg.Terminate(t.Context(), cx.RegistrationTerminationRequest{
				PrivateIdentity: testIMPI, Reason: cx.DeregistrationReason{Code: reason},
			})
			if err != nil {
				t.Fatal(err)
			}

			if a.Result.Code != diameter.ResultUnableToComply || len(a.EmergencyIdentities) != 4 {
				t.Fatalf("Terminate = %+v, want UNABLE_TO_COMPLY with the 4 identities of the set", a)
			}

			for _, id := range a.EmergencyIdentities {
				if id.PrivateIdentity != testIMPI {
					t.Errorf("emergency identity %+v, want the private identity %s", id, testIMPI)
				}
			}

			wantNormal := 1
			if reason == cx.ReasonPermanentTermination {
				wantNormal = 0
			}

			h.wantBindings(wantNormal, 1)
		})
	}
}

// TS 29.228 clause 6.1.3
func TestRTRLimitedSuccess(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	e := h.newEmergencyUE()

	u.register(registerOptions{})
	h.hss.nextSAR(t)

	second := h.newUE()
	second.impu = secondIMPU
	second.register(registerOptions{})
	h.hss.nextSAR(t)

	e.register(e.emergencyOptions(registerOptions{}))

	a, err := h.reg.Terminate(t.Context(), cx.RegistrationTerminationRequest{
		PrivateIdentity: testIMPI, Reason: cx.DeregistrationReason{Code: cx.ReasonPermanentTermination},
	})
	if err != nil {
		t.Fatal(err)
	}

	if a.Result.Code != diameter.ResultLimitedSuccess || len(a.EmergencyIdentities) != 4 {
		t.Fatalf("Terminate = %+v, want LIMITED_SUCCESS with the 4 identities of the emergency set", a)
	}
}

// TS 24.229 clause 5.4.8.5
func TestReauthenticationLeavesEmergencyRegistrations(t *testing.T) {
	h := newHarness(t)
	u := h.newUE()
	e := h.newEmergencyUE()

	u.register(registerOptions{})
	h.hss.nextSAR(t)
	e.register(e.emergencyOptions(registerOptions{}))

	before := emergencyOnes(h.bindings())[0].ExpiresAt

	if err := h.reg.Reauthenticate(t.Context(), testIMPI); err != nil {
		t.Fatal(err)
	}

	if after := emergencyOnes(h.bindings())[0].ExpiresAt; !after.Equal(before) {
		t.Fatalf("emergency binding expires at %s, want %s unchanged", after, before)
	}
}

func TestReauthenticateAnEmergencyOnlyUser(t *testing.T) {
	h := newHarness(t)
	e := h.newEmergencyUE()
	e.register(e.emergencyOptions(registerOptions{}))

	if err := h.reg.Reauthenticate(t.Context(), testIMPI); err == nil {
		t.Fatal("Reauthenticate of an emergency-only user succeeded, want ErrNotRegistered")
	}
}

// TS 29.228 annex G
// TS 23.380 clause 5.4.2.1
func TestPCSCFRestorationKeepsTheEmergencyRegistration(t *testing.T) {
	sh := newRestorationHarness(t, cx.FeaturePCSCFRestoration)

	e := sh.newEmergencyUE()
	e.register(e.emergencyOptions(registerOptions{}))

	wantStatus(t, sh.pcscfNotFound(t), 480)

	if sar := sh.hss.wantSAR(t, cx.AssignmentUnregisteredUser); !sar.PCSCFRestoration {
		t.Fatalf("SAR = %+v, want the restoration of the normal registration", sar)
	}

	eventually(t, "the normal contact removed", func() bool { return len(normal(sh.bindings())) == 0 })

	sh.wantBindings(0, 1)
	sh.hss.noCx(t)
}
