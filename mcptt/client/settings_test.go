package client_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ellanetworks/ims/mcptt/client"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/pocsettings"
)

func tokenOf(t *testing.T, req *sip.Request) (string, string) {
	t.Helper()

	part, ok, err := req.Content().Find(mcpttinfo.ContentType)
	if !ok || err != nil {
		return "", ""
	}

	info, err := mcpttinfo.Decode(part.Body)
	if err != nil || info.Params == nil {
		t.Fatalf("mcptt-info %s", part.Body)
	}

	token, _ := info.Params.AccessToken.Text()
	id, _ := info.Params.ClientID.Text()

	return token, id
}

// TS 24.379 clause 7.2.1A
// TS 24.379 clause 7.2.2
// TS 33.180 clause 5.1.3.2.1
func TestAuthorisationPublish(t *testing.T) {
	e := newEnv(t)
	s := e.registrarESC()
	a := e.user("alice", 1, s.addr, func(cfg *client.Config) { cfg.SignIn, cfg.Manual, cfg.Token = true, true, "t0" })

	if len(a.RegisterBodies()) != 1 {
		t.Fatal("REGISTER without the configured token")
	}

	a.SetIdentity(sip.URI{}, "")

	if bodies := a.RegisterBodies(); len(bodies) != 0 {
		t.Fatalf("REGISTER bodies after a sign-out: %v", bodies)
	}

	var r results

	if err := a.Authorise(context.Background(), r.done); !errors.Is(err, client.ErrNoToken) {
		t.Fatalf("authorisation without a token: %v", err)
	}

	a.SetIdentity(mustURI(t, "sip:carol@"+domain), "t1")

	if a.MCPTTID().String() != "sip:carol@"+domain || len(a.RegisterBodies()) != 1 {
		t.Fatal("identity not set")
	}

	if err := a.Authorise(context.Background(), r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	reqs := s.take("PUBLISH")
	if got := r.take(); len(reqs) != 1 || len(got) != 1 || got[0] != 200 {
		t.Fatalf("authorisation: %d PUBLISHes, results %v", len(reqs), got)
	}

	req := reqs[0]
	if token, id := tokenOf(t, req); req.Header.Get("Event") != pocsettings.Event || req.Header.Get("Expires") != "4294967295" ||
		token != "t1" || id != "urn:uuid:00000000-0000-1000-8000-000000000001" {
		t.Errorf("PUBLISH %s", req)
	}

	part, ok, err := req.Content().Find(pocsettings.ContentType)
	if !ok || err != nil {
		t.Fatal("no poc-settings")
	}

	doc, err := pocsettings.Decode(part.Body)
	if err != nil || len(doc.Entities) != 1 || doc.Entities[0].AnswerMode == nil || doc.Entities[0].AnswerMode.AnswerMode != pocsettings.Manual {
		t.Errorf("poc-settings %s", part.Body)
	}

	if err := a.SignOff(context.Background(), r.done); err != nil {
		t.Fatal(err)
	}

	if err := a.SignOff(context.Background(), r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	reqs = s.take("PUBLISH")
	if got := r.take(); len(reqs) != 2 || len(got) != 2 {
		t.Fatalf("sign-off: %d PUBLISHes, results %v", len(reqs), got)
	}

	if reqs[0].Header.Get("Expires") != "0" || reqs[0].Header.Get("SIP-If-Match") != "e1" || len(reqs[0].Body) != 0 {
		t.Errorf("sign-off %s", reqs[0])
	}

	if _, id := tokenOf(t, reqs[1]); reqs[1].Header.Get("Expires") != "0" || reqs[1].Header.Has("SIP-If-Match") ||
		id != "urn:uuid:00000000-0000-1000-8000-000000000001" {
		t.Errorf("sign-off without an entity-tag %s", reqs[1])
	}
}

func (s *registrarESC) loseNext() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.lose = true
}

func settingsOf(t *testing.T, req *sip.Request) pocsettings.Settings {
	t.Helper()

	part, ok, err := req.Content().Find(pocsettings.ContentType)
	if !ok || err != nil {
		t.Fatalf("no poc-settings in %s", req)
	}

	doc, err := pocsettings.Decode(part.Body)
	if err != nil || len(doc.Entities) != 1 {
		t.Fatalf("poc-settings %s: %v", part.Body, err)
	}

	return doc
}

// TS 24.379 clause 7.2.2
// TS 24.379 clause 7.4.1.2.2
func TestAuthorisationSettings(t *testing.T) {
	e := newEnv(t)
	s := e.registrarESC()
	a := e.user("alice", 1, s.addr, func(cfg *client.Config) { cfg.SignIn, cfg.Token, cfg.ProfileIndex = true, "t0", 2 })

	var r results

	if err := a.Authorise(context.Background(), r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	reqs := s.take("PUBLISH")
	if len(reqs) != 1 {
		t.Fatalf("%d PUBLISHes", len(reqs))
	}

	other := settingsOf(t, reqs[0]).Entities[0].Other
	if len(other) != 2 {
		t.Fatalf("entity children %d, want 2", len(other))
	}

	const ns = "urn:3gpp:mcsSettings:1.0"

	index, multiplex := other[0], other[1]
	if index.Name.Space != ns || index.Name.Local != "selected-user-profile-index" || len(index.Elements()) != 1 {
		t.Fatalf("selected-user-profile-index %+v", index)
	}

	if v := index.Elements()[0]; v.Name.Space != ns || v.Name.Local != "user-profile-index" || v.Text() != "2" {
		t.Errorf("user-profile-index %+v", v)
	}

	if multiplex.Name.Space != ns || multiplex.Name.Local != "multiplex-support" || multiplex.Text() != "false" {
		t.Errorf("multiplex-support %+v", multiplex)
	}
}

// RFC 3903 section 4.4
// RFC 3903 section 5
func TestAuthorisationModify(t *testing.T) {
	e := newEnv(t)
	s := e.registrarESC()
	a := e.user("alice", 1, s.addr, func(cfg *client.Config) { cfg.SignIn, cfg.Token = true, "t0" })

	var r results

	authorise := func(token string) []*sip.Request {
		t.Helper()

		a.SetToken(token)

		if err := a.Authorise(context.Background(), r.done); err != nil {
			t.Fatal(err)
		}

		e.n.Quiesce()

		if got := r.take(); len(got) != 1 || got[0] != 200 {
			t.Fatalf("%s: results %v", token, got)
		}

		return s.take("PUBLISH")
	}

	if reqs := authorise("t0"); len(reqs) != 1 || reqs[0].Header.Has("SIP-If-Match") {
		t.Fatalf("initial %v", reqs)
	}

	reqs := authorise("t1")
	if len(reqs) != 1 || reqs[0].Header.Get("SIP-If-Match") != "e1" {
		t.Fatalf("modify %v", reqs)
	}

	if token, _ := tokenOf(t, reqs[0]); token != "t1" || settingsOf(t, reqs[0]).Entities[0].AnswerMode == nil {
		t.Errorf("modify %s", reqs[0])
	}

	s.loseNext()

	reqs = authorise("t2")
	if len(reqs) != 2 || reqs[0].Header.Get("SIP-If-Match") != "e2" || reqs[1].Header.Has("SIP-If-Match") {
		t.Fatalf("modify after a lost publication %v", reqs)
	}

	if token, _ := tokenOf(t, reqs[1]); token != "t2" || settingsOf(t, reqs[1]).Entities[0].AnswerMode == nil {
		t.Errorf("initial publication after the 412 %s", reqs[1])
	}

	if reqs = authorise("t3"); len(reqs) != 1 || reqs[0].Header.Get("SIP-If-Match") != "e3" {
		t.Errorf("modify with the new entity-tag %v", reqs)
	}
}

// RFC 3903 section 4.3
// RFC 3903 section 5
func TestAuthorisationRefresh(t *testing.T) {
	e := newEnv(t)
	s := e.registrarESC()
	a := e.user("alice", 1, s.addr, func(cfg *client.Config) { cfg.SignIn, cfg.Token = true, "t0" })

	var r results

	if err := a.Authorise(context.Background(), r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()
	s.take("PUBLISH")
	r.take()

	e.n.Advance(31 * time.Second)

	reqs := s.take("PUBLISH")
	if len(reqs) != 1 || reqs[0].Header.Get("SIP-If-Match") != "e1" || len(reqs[0].Body) != 0 {
		t.Fatalf("refresh %v", reqs)
	}

	if es := a.expect(t, "authorisation"); es[0].Response == nil || es[0].Response.StatusCode != 200 {
		t.Fatalf("refresh %+v", es[0])
	}

	s.loseNext()
	e.n.Advance(31 * time.Second)

	reqs = s.take("PUBLISH")
	if len(reqs) != 2 || reqs[0].Header.Get("SIP-If-Match") != "e2" || reqs[1].Header.Has("SIP-If-Match") {
		t.Fatalf("refresh of a lost publication %v", reqs)
	}

	if token, _ := tokenOf(t, reqs[1]); token != "t0" {
		t.Errorf("initial publication after the 412 %s", reqs[1])
	}

	if es := a.expect(t, "authorisation"); es[0].Response == nil || es[0].Response.StatusCode != 200 {
		t.Fatalf("re-publication %+v", es[0])
	}

	if err := a.SignOff(context.Background(), r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	if reqs = s.take("PUBLISH"); len(reqs) != 1 || reqs[0].Header.Get("SIP-If-Match") != "e3" {
		t.Fatalf("sign-off %v", reqs)
	}

	e.n.Advance(time.Hour)

	if reqs = s.take("PUBLISH"); len(reqs) != 0 {
		t.Errorf("refresh after the sign-off %v", reqs)
	}

	a.expect(t)
}

// RFC 3903 section 5
// TS 24.379 clause 7.3.5
func TestSignOffStaleETag(t *testing.T) {
	e := newEnv(t)
	s := e.registrarESC()
	a := e.user("alice", 1, s.addr, func(cfg *client.Config) { cfg.SignIn, cfg.Token = true, "t0" })

	var r results

	if err := a.Authorise(context.Background(), r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()
	s.take("PUBLISH")
	r.take()

	s.loseNext()

	if err := a.SignOff(context.Background(), r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	reqs := s.take("PUBLISH")
	if got := r.take(); len(reqs) != 2 || len(got) != 1 || got[0] != 200 {
		t.Fatalf("sign-off: %d PUBLISHes, results %v", len(reqs), got)
	}

	if reqs[0].Header.Get("SIP-If-Match") != "e1" || reqs[0].Header.Get("Expires") != "0" {
		t.Errorf("sign-off %s", reqs[0])
	}

	if _, id := tokenOf(t, reqs[1]); reqs[1].Header.Has("SIP-If-Match") || reqs[1].Header.Get("Expires") != "0" ||
		id != "urn:uuid:00000000-0000-1000-8000-000000000001" {
		t.Errorf("sign-off after the 412 %s", reqs[1])
	}
}

// TS 24.379 clause 9.2.1.2
func TestIdentitySwitchDropsAffiliation(t *testing.T) {
	e := newEnv(t)
	s := e.registrarESC()
	a := e.user("alice", 1, s.addr, func(cfg *client.Config) { cfg.SignIn, cfg.Token = true, "t0" })

	var r results

	if err := a.Affiliate(context.Background(), []sip.URI{mustURI(t, fire)}, r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	a.SetIdentity(mustURI(t, a.id), "t1")

	if err := a.Affiliate(context.Background(), []sip.URI{mustURI(t, fire)}, r.done); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	if reqs := s.take("PUBLISH"); len(reqs) != 2 || reqs[1].Header.Get("SIP-If-Match") != "e1" {
		t.Fatalf("affiliation of the same user %v", reqs)
	}

	a.SetIdentity(mustURI(t, "sip:carol@"+domain), "t2")

	if err := a.Affiliate(context.Background(), nil, r.done); !errors.Is(err, client.ErrNotPublished) {
		t.Errorf("de-affiliation of another user's publication: %v", err)
	}
}

func TestIdentitySwitchPublishesAgain(t *testing.T) {
	e := newEnv(t)
	s := e.registrarESC()
	a := e.user("alice", 1, s.addr, func(cfg *client.Config) { cfg.SignIn, cfg.Token = true, "t0" })

	var r results

	authorise := func() []*sip.Request {
		t.Helper()

		if err := a.Authorise(context.Background(), r.done); err != nil {
			t.Fatal(err)
		}

		e.n.Quiesce()
		r.take()

		return s.take("PUBLISH")
	}

	if reqs := authorise(); len(reqs) != 1 || reqs[0].Header.Has("SIP-If-Match") {
		t.Fatalf("initial %v", reqs)
	}

	a.SetIdentity(mustURI(t, "sip:carol@"+domain), "t1")

	if reqs := authorise(); len(reqs) != 1 || reqs[0].Header.Has("SIP-If-Match") {
		t.Fatalf("another user's first authorisation %v", reqs)
	}
}
