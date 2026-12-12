package client_test

import (
	"context"
	"errors"
	"testing"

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
