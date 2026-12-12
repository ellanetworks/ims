package server

import (
	"fmt"
	"slices"
	"testing"

	"github.com/ellanetworks/ims/internal/mcptt/registrar"
	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/mcptt/identity"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/pocsettings"
	"github.com/ellanetworks/ims/sip/siptest"
)

// TS 24.379 clause 7.2.1A
// TS 24.379 clause 7.2.2
func (c *client) settings(expires int, mode pocsettings.AnswerMode, bodies ...sip.BodyPart) *sip.Request {
	req := siptest.NewRequest("PUBLISH", psi, sip.UDP, c.p.Addr())
	req.Header.Set("From", "<"+c.impu+">;tag="+sip.NewTag())
	req.Header.Set("Event", pocsettings.Event)
	req.Header.Set("P-Preferred-Service", identity.ICSI)
	req.Header.Set("Expires", fmt.Sprint(expires))

	if mode != "" {
		bodies = append(bodies, sip.NewBodyPart(pocsettings.ContentType, []byte(`<poc-settings xmlns="`+pocsettings.Namespace+
			`"><entity id="`+c.impu+`"><am-settings><answer-mode>`+string(mode)+`</answer-mode></am-settings></entity></poc-settings>`)))
	}

	req.SetBodies(bodies...)

	return req
}

// TS 24.379 clause 7.2.3
func settingsInfo(id, client string) sip.BodyPart {
	return sip.NewBodyPart(mcpttinfo.ContentType, []byte(`<mcpttinfo xmlns="urn:3gpp:ns:mcpttInfo:1.0"><mcptt-Params>`+
		`<mcptt-request-uri type="Normal"><mcpttURI>`+id+`</mcpttURI></mcptt-request-uri>`+
		`<mcptt-client-id type="Normal"><mcpttString>`+client+`</mcpttString></mcptt-client-id></mcptt-Params></mcpttinfo>`))
}

func warned(res *sip.Response, text string) bool {
	ws, err := res.Header.Warnings()
	return err == nil && len(ws) == 1 && ws[0].Text == text
}

func (h *harness) unauthorised() []string {
	var out []string
	for _, b := range h.s.Registrar().Unauthorised() {
		out = append(out, settings.Key(b.IMPU))
	}

	return out
}

func (h *harness) pending(impu string) bool {
	return slices.Contains(h.unauthorised(), settings.Key(uri(h.t, impu)))
}

// TS 24.379 clause 7.3.3
// TS 24.379 clause 7.3.4
// TS 24.379 clause 7.3.5
// TS 33.180 clause 5.1.3.2.1
func TestAuthorisationByPublish(t *testing.T) {
	h := newHarness(t, registrar.ThroughIMS)
	s := h.scscf
	ue := h.client(aliceIM)

	if res := s.send(s.register(aliceIM, "t1", 600, ue.register("sip:ims.example.com", 600))); res.StatusCode != 200 {
		t.Fatalf("REGISTER without a token: %d", res.StatusCode)
	}

	if _, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1); ok || !h.pending(aliceIM) {
		t.Fatal("registered without a token: not kept unauthorised")
	}

	for _, tc := range []struct {
		name    string
		req     *sip.Request
		code    int
		warning string
	}{
		{"another user's token", s.forward(ue.settings(4294967295, pocsettings.Automatic, info(token(bob), client1)), aliceIM), 403, identity.WarnServiceAuthorisationFailed},
		{"no client ID", s.forward(ue.settings(4294967295, pocsettings.Automatic, info(token(alice), "")), aliceIM), 403, identity.WarnServiceAuthorisationFailed},
		{"settings before authorisation", s.forward(ue.settings(4294967295, pocsettings.Manual, settingsInfo(alice, client1)), aliceIM), 404, identity.WarnUserUnknown},
		{"not registered", s.forward(h.client(bobIM).settings(4294967295, pocsettings.Automatic, info(token(bob), client2)), bobIM), 500, ""},
		{"no P-Asserted-Identity", s.forward(ue.settings(4294967295, pocsettings.Automatic, info(token(alice), client1))), 403, ""},
		{"unknown entity-tag", with(s.forward(ue.settings(4294967295, "", info(token(alice), client1)), aliceIM), "SIP-If-Match", "x"), 412, ""},
		{"another event", with(s.forward(ue.settings(4294967295, "", info(token(alice), client1)), aliceIM), "Event", "conference"), 489, ""},
	} {
		res := s.send(tc.req)
		if res.StatusCode != tc.code || tc.warning != "" && !warned(res, tc.warning) {
			t.Errorf("%s: %d %v", tc.name, res.StatusCode, res.Header)
		}

		if tc.code == 500 && res.Header.Get("Retry-After") == "" {
			t.Errorf("%s: no Retry-After", tc.name)
		}
	}

	res := s.send(s.forward(ue.settings(4294967295, pocsettings.Manual, info(token(alice), client1)), aliceIM))
	if res.StatusCode != 200 || res.Header.Get("SIP-ETag") == "" || res.Header.Get("Expires") != "4294967295" {
		t.Fatalf("authorisation PUBLISH: %d %v", res.StatusCode, res.Header)
	}

	b, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1)
	if !ok || b.MCPTTID.String() != alice || !b.SCSCF.IsSIP() || !b.AnswersManually(h.now()) || h.pending(aliceIM) {
		t.Fatalf("binding %+v", b)
	}

	if !h.affiliated(alice, client1, fire) {
		t.Error("not implicitly affiliated")
	}

	refreshed := s.send(with(s.forward(ue.settings(4294967295, ""), aliceIM), "SIP-If-Match", res.Header.Get("SIP-ETag")))
	if refreshed.StatusCode != 200 || refreshed.Header.Get("SIP-ETag") == res.Header.Get("SIP-ETag") {
		t.Fatalf("refresh: %d %v", refreshed.StatusCode, refreshed.Header)
	}

	updated := s.send(s.forward(ue.settings(4294967295, pocsettings.Automatic, settingsInfo(alice, client1)), aliceIM))
	if updated.StatusCode != 200 {
		t.Fatalf("settings PUBLISH: %d", updated.StatusCode)
	}

	if b, _ := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1); b.AnswersManually(h.now()) {
		t.Error("answer mode not updated")
	}

	if res := s.send(s.forward(ue.settings(4294967295, pocsettings.Automatic, settingsInfo(bob, client1)), aliceIM)); res.StatusCode != 404 ||
		!warned(res, identity.WarnUserUnknown) {
		t.Errorf("settings of another user: %d", res.StatusCode)
	}

	if res := s.send(s.register(aliceIM, "t1", 600, ue.register("sip:ims.example.com", 600))); res.StatusCode != 200 {
		t.Fatalf("refreshing REGISTER: %d", res.StatusCode)
	}

	if _, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1); !ok {
		t.Fatal("authorisation lost on a REGISTER without a token")
	}

	if res := s.send(with(s.forward(ue.settings(0, ""), aliceIM), "SIP-If-Match", refreshed.Header.Get("SIP-ETag"))); res.StatusCode != 412 {
		t.Fatalf("Expires 0 with a replaced entity-tag: %d", res.StatusCode)
	}

	off := s.send(with(s.forward(ue.settings(0, ""), aliceIM), "SIP-If-Match", updated.Header.Get("SIP-ETag")))
	if off.StatusCode != 200 {
		t.Fatalf("PUBLISH with Expires 0: %d", off.StatusCode)
	}

	if _, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1); ok || h.affiliated(alice, client1, fire) ||
		!h.pending(aliceIM) {
		t.Fatal("not signed off, or the registration lost")
	}

	if res := s.send(s.forward(ue.settings(4294967295, pocsettings.Automatic, info(token(alice), client1)), aliceIM)); res.StatusCode != 200 {
		t.Fatalf("authorisation again: %d", res.StatusCode)
	}

	if _, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1); !ok {
		t.Fatal("not authorised again")
	}

	if res := s.send(s.register(aliceIM, "t1", 0, ue.register("sip:ims.example.com", 0))); res.StatusCode != 200 {
		t.Fatalf("de-REGISTER: %d", res.StatusCode)
	}

	if _, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1); ok || h.pending(aliceIM) {
		t.Fatal("kept after the de-registration")
	}
}

// TS 24.379 clause 7.3.5
func TestSignOffWithoutEntityTag(t *testing.T) {
	h := newHarness(t, registrar.ThroughIMS)
	s := h.scscf
	ue := h.client(aliceIM)

	if res := s.send(s.register(aliceIM, "t1", 600, ue.register("sip:ims.example.com", 600, info(token(alice), client1)))); res.StatusCode != 200 {
		t.Fatalf("REGISTER: %d", res.StatusCode)
	}

	if res := s.send(s.forward(ue.settings(0, ""), aliceIM)); res.StatusCode != 200 {
		t.Fatalf("PUBLISH with Expires 0: %d", res.StatusCode)
	}

	if _, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1); ok || !h.pending(aliceIM) {
		t.Fatal("not signed off, or the registration lost")
	}
}

// TS 24.379 clause 7.3.3
// TS 24.229 clause 5.7.1.1
func TestUnauthorisedRestored(t *testing.T) {
	st := newMemState()
	h := newHarnessOf(t, registrar.ThroughIMS, st)
	s := h.scscf
	s.regEvent = true
	ue := h.client(aliceIM)

	if res := s.send(s.register(aliceIM, "t2", 600, ue.register("sip:ims.example.com", 600, info(token(alice), client1)))); res.StatusCode != 200 {
		t.Fatalf("REGISTER: %d", res.StatusCode)
	}

	if res := s.send(s.forward(ue.settings(0, "", info("", client1)), aliceIM)); res.StatusCode != 200 {
		t.Fatalf("PUBLISH with Expires 0: %d", res.StatusCode)
	}

	s.pump()
	s.initial[aliceIM] = `<registration aor="` + aliceIM + `" id="r1" state="active">` + activeContact("t2") + `</registration>`

	h.restart(st)

	if !h.pending(aliceIM) {
		t.Fatal("unauthorised registration not restored")
	}

	res := s.send(s.forward(ue.settings(4294967295, pocsettings.Manual, info(token(alice), client1)), aliceIM))
	if res.StatusCode != 200 {
		t.Fatalf("authorisation PUBLISH: %d", res.StatusCode)
	}

	s.pump()
	h.restart(st)

	if b, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1); !ok || !b.AnswersManually(h.now()) || h.pending(aliceIM) {
		t.Fatalf("binding restored %+v", b)
	}
}

// TS 24.379 clause 7.3.2
// TS 24.379 clause 7.3.3
func TestAuthorisationAfterRefusedRegister(t *testing.T) {
	h := newHarness(t, registrar.ThroughIMS)
	s := h.scscf
	ue := h.client(bobIM)

	if res := s.send(s.register(bobIM, "t1", 600, ue.register("sip:ims.example.com", 600, info(token(alice), client2)))); res.StatusCode != 403 {
		t.Fatalf("REGISTER with another user's token: %d", res.StatusCode)
	}

	if !h.pending(bobIM) {
		t.Fatal("registration not kept")
	}

	if res := s.send(s.forward(ue.settings(4294967295, pocsettings.Automatic, info(token(bob), client2)), bobIM)); res.StatusCode != 200 {
		t.Fatalf("authorisation PUBLISH: %d", res.StatusCode)
	}
}

// TS 24.379 clause 7.3.3
// TS 24.379 clause 7.3.5
func TestDirectAuthorisationByPublish(t *testing.T) {
	h := newHarness(t, registrar.Direct)
	c := h.client(aliceIM)

	if res := c.send(c.register("sip:"+domain, 600)); res.StatusCode != 200 {
		t.Fatalf("REGISTER without a token: %d", res.StatusCode)
	}

	if res := c.send(c.settings(4294967295, pocsettings.Automatic, info(token(alice), client1))); res.StatusCode != 200 {
		t.Fatalf("authorisation PUBLISH: %d", res.StatusCode)
	}

	if bs := h.s.Registrar().Bindings(uri(t, alice)); len(bs) != 1 || len(bs[0].Contacts) != 1 || h.pending(aliceIM) {
		t.Fatalf("bindings %+v", bs)
	}

	if res := c.send(c.settings(0, "", info("", client1))); res.StatusCode != 200 {
		t.Fatalf("PUBLISH with Expires 0: %d", res.StatusCode)
	}

	if len(h.s.Registrar().Bindings(uri(t, alice))) != 0 || !h.pending(aliceIM) {
		t.Fatal("not signed off, or the registration lost")
	}

	res := c.send(c.register("sip:"+domain, 0))
	if contacts, _ := res.Header.Contacts(); res.StatusCode != 200 || len(contacts) != 0 || h.pending(aliceIM) {
		t.Fatalf("deregistration: %d %v", res.StatusCode, contacts)
	}
}

// TS 24.379 clause 7.3.3
// RFC 3903 section 4.4
// RFC 3903 section 6
func TestSettingsModifyByPublish(t *testing.T) {
	h := newHarness(t, registrar.ThroughIMS)
	s := h.scscf
	ue := h.client(aliceIM)

	if res := s.send(s.register(aliceIM, "t1", 600, ue.register("sip:ims.example.com", 600))); res.StatusCode != 200 {
		t.Fatalf("REGISTER: %d", res.StatusCode)
	}

	res := s.send(s.forward(ue.settings(4294967295, pocsettings.Manual, info(token(alice), client1)), aliceIM))
	if res.StatusCode != 200 {
		t.Fatalf("authorisation PUBLISH: %d", res.StatusCode)
	}

	manual := func() bool {
		b, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client1)
		return ok && b.AnswersManually(h.now())
	}

	if res := s.send(s.forward(ue.settings(4294967295, "", settingsInfo(alice, client2)), aliceIM)); res.StatusCode != 415 ||
		res.Header.Get("Accept") == "" || !manual() {
		t.Fatalf("settings PUBLISH without settings: %d %v", res.StatusCode, res.Header)
	}

	modified := s.send(with(s.forward(ue.settings(4294967295, pocsettings.Automatic), aliceIM), "SIP-If-Match", res.Header.Get("SIP-ETag")))
	if modified.StatusCode != 200 || modified.Header.Get("SIP-ETag") == res.Header.Get("SIP-ETag") || manual() {
		t.Fatalf("modify: %d %v", modified.StatusCode, modified.Header)
	}

	again := s.send(with(s.forward(ue.settings(4294967295, pocsettings.Manual), aliceIM), "SIP-If-Match", modified.Header.Get("SIP-ETag")))
	if again.StatusCode != 200 || !manual() {
		t.Fatalf("modify to manual: %d", again.StatusCode)
	}

	refreshed := s.send(with(s.forward(ue.settings(4294967295, ""), aliceIM), "SIP-If-Match", again.Header.Get("SIP-ETag")))
	if refreshed.StatusCode != 200 || !manual() {
		t.Fatalf("refresh: %d, manual %t", refreshed.StatusCode, manual())
	}

	if res := s.send(with(s.forward(ue.settings(4294967295, pocsettings.Automatic), aliceIM), "SIP-If-Match", again.Header.Get("SIP-ETag"))); res.StatusCode != 412 ||
		!manual() {
		t.Fatalf("modify with a former entity-tag: %d", res.StatusCode)
	}
}

// TS 24.229 clause 5.7.1.3B
// TS 24.379 clause 7.3.3
func TestAuthorisationByPublishOfOneOfSeveralUEs(t *testing.T) {
	h := newHarness(t, registrar.ThroughIMS)
	s := h.scscf
	ue1, ue2 := h.client(aliceIM), h.client(aliceIM)

	if res := s.send(s.register(aliceIM, "t1", 600, ue1.register("sip:ims.example.com", 600, info(token(alice), client1)))); res.StatusCode != 200 {
		t.Fatalf("UE 1: %d", res.StatusCode)
	}

	if res := s.send(s.register(aliceIM, "t2", 600, ue2.register("sip:ims.example.com", 600))); res.StatusCode != 200 || !h.pending(aliceIM) {
		t.Fatalf("UE 2: %d", res.StatusCode)
	}

	if res := s.send(s.forward(ue2.settings(4294967295, pocsettings.Automatic, info(token(alice), client2)), aliceIM)); res.StatusCode != 403 ||
		!warned(res, identity.WarnServiceAuthorisationFailed) {
		t.Fatalf("PUBLISH without a registration token: %d", res.StatusCode)
	}

	if _, ok := h.s.Registrar().Resolve(nil, []sip.URI{uri(t, aliceIM)}, client2); ok || !h.pending(aliceIM) {
		t.Fatal("bound to a guessed registration")
	}

	req := s.forward(ue2.settings(4294967295, pocsettings.Automatic, info(token(alice), client2)), aliceIM)
	req.Header.Set("Feature-Caps", `*;+g.3gpp.registration-token="t2"`)

	if res := s.send(req); res.StatusCode != 200 {
		t.Fatalf("PUBLISH with a registration token: %d", res.StatusCode)
	}

	if b, ok := h.s.Registrar().Resolve(featureCaps("t2"), []sip.URI{uri(t, aliceIM)}, client2); !ok || b.Token != "t2" || h.pending(aliceIM) {
		t.Fatalf("binding %+v", b)
	}
}
