package registrar

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/pocsettings"
	"github.com/ellanetworks/ims/sip/siptest"
	"github.com/ellanetworks/ims/sip/transaction"
	"github.com/ellanetworks/ims/sip/ua"
)

const psi = "sip:mcptt-participating@mcptt.example.com"

type fixed struct{ s *settings.Snapshot }

func (f fixed) Current() *settings.Snapshot { return f.s }

type hooked struct {
	Unvalidated

	hook func()
}

func (h *hooked) Authorise(ctx context.Context, cfg *settings.Snapshot, token string, impus []sip.URI) (*settings.User, error) {
	if h.hook != nil {
		h.hook()
	}

	return h.Unvalidated.Authorise(ctx, cfg, token, impus)
}

type publisher struct {
	t      *testing.T
	g      *Registrar
	p      *siptest.Peer
	addr   netip.AddrPort
	impu   sip.URI
	tokens *hooked
}

func newPublisher(t *testing.T, mode Mode) *publisher {
	t.Helper()

	n := siptest.NewNet(t)
	addr := n.Addr()

	snap, err := settings.New(settings.Settings{
		System:               settings.System{ParticipatingPSI: psi, ControllingPSI: "sip:mcptt-controlling@mcptt.example.com"},
		ServiceConfiguration: settings.ServiceConfiguration{Domain: "mcptt.example.com"},
		Users:                []settings.User{{MCPTTUserID: "sip:alice@mcptt.example.com", IMPUs: []string{"sip:a@ims.example.com"}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	pub := &publisher{t: t, impu: uri(t, "sip:a@ims.example.com"), tokens: &hooked{}}

	a, err := ua.New(ua.Config{
		Transaction: n.Config(transaction.Config{}),
		Contact:     sip.Address{URI: sip.URI{Scheme: "sip", Host: addr.Addr().String(), Port: addr.Port()}},
		Prepare:     func(context.Context, *sip.Request) error { return nil },
		Allow:       append(slices.Clone(ua.Methods), "PUBLISH"),
		OnRequest: func(ctx context.Context, r *ua.Request) {
			pub.g.HandleSettings(ctx, r, []sip.URI{pub.impu})
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := a.Layer().Serve(addr); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { n.Await(func() { _ = a.Shutdown(context.Background()) }, 2*64*transaction.DefaultT1) })

	st := a.NewStrand()
	pub.g = New(Config{
		Source: fixed{snap}, Mode: mode, StrandOf: func(string) *ua.Strand { return st }, Tokens: pub.tokens,
		Affiliations: &reconfigured{}, Clock: a.Layer().Clock(), Logger: slog.New(slog.DiscardHandler),
	})
	pub.p = n.Peer()
	pub.addr = addr

	return pub
}

func (pub *publisher) send(expires int, etag string, bodies ...sip.BodyPart) *sip.Response {
	pub.t.Helper()

	req := siptest.NewRequest("PUBLISH", psi, sip.UDP, pub.p.Addr())
	req.Header.Set("Event", pocsettings.Event)
	req.Header.Set("Expires", fmt.Sprint(expires))

	if etag != "" {
		req.Header.Set("SIP-If-Match", etag)
	}

	req.SetBodies(bodies...)

	pub.p.Send(sip.UDP, pub.addr, req)

	for {
		res, _ := pub.p.RecvResponse()
		if res.StatusCode != 100 {
			return res
		}
	}
}

func (pub *publisher) bind(client, etag string, expires time.Time, reg ueReg, contacts ...string) *binding {
	pub.t.Helper()

	g := pub.g
	now := g.cfg.Clock.Now()
	alice := uri(pub.t, "sip:alice@mcptt.example.com")

	b := &binding{
		key: bindingKey{settings.Key(pub.impu), client}, reg: reg, direct: len(contacts) > 0,
		Binding: Binding{IMPU: pub.impu, IMPUs: []sip.URI{pub.impu}, Expires: now.Add(time.Hour), Settings: Settings{ETag: etag, Expires: expires}},
	}

	if client != "" {
		b.user, b.MCPTTID, b.ClientID = settings.Key(alice), alice, client
	}

	for _, c := range contacts {
		b.contacts = append(b.contacts, contact{addr: sip.Address{URI: uri(pub.t, c)}, expires: now.Add(time.Hour)})
	}

	var ch change

	g.mu.Lock()
	g.bind(b, &ch)
	g.mu.Unlock()

	return b
}

func (pub *publisher) client(client string) *binding {
	pub.g.mu.Lock()
	defer pub.g.mu.Unlock()

	return pub.g.clients[client]
}

func accessToken(id string) string {
	enc := base64.RawURLEncoding.EncodeToString

	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc([]byte(`{"mcptt_id":"`+id+`"}`)) + ".c2ln"
}

func authorising(client string) sip.BodyPart {
	return sip.NewBodyPart(mcpttinfo.ContentType, []byte(`<mcpttinfo xmlns="urn:3gpp:ns:mcpttInfo:1.0"><mcptt-Params>`+
		`<mcptt-access-token type="Normal"><mcpttString>`+accessToken("sip:alice@mcptt.example.com")+`</mcpttString></mcptt-access-token>`+
		`<mcptt-client-id type="Normal"><mcpttString>`+client+`</mcpttString></mcptt-client-id></mcptt-Params></mcpttinfo>`))
}

func answering(mode pocsettings.AnswerMode) sip.BodyPart {
	return sip.NewBodyPart(pocsettings.ContentType, []byte(`<poc-settings xmlns="`+pocsettings.Namespace+
		`"><entity id="sip:a@ims.example.com"><am-settings><answer-mode>`+string(mode)+`</answer-mode></am-settings></entity></poc-settings>`))
}

// RFC 3903 section 6
func TestPublishPreconditionOfCurrentPublication(t *testing.T) {
	pub := newPublisher(t, ThroughIMS)
	now := pub.g.cfg.Clock.Now()

	replaced := pub.bind("c1", "e1", now.Add(time.Hour), ueReg{token: "t1"})
	current := pub.bind("c1", "e2", now.Add(time.Hour), ueReg{token: "t1"})
	pub.bind("c2", "e3", now.Add(-time.Second), ueReg{token: "t1"})

	if pub.client("c1") != current || replaced.Settings.ETag != "e1" {
		t.Fatal("binding not replaced")
	}

	for _, tc := range []struct {
		name    string
		expires int
		etag    string
	}{
		{"refresh of a replaced publication", 600, "e1"},
		{"modify of a replaced publication", 600, "e1"},
		{"removal of a replaced publication", 0, "e1"},
		{"refresh of an expired publication", 600, "e3"},
		{"removal of an expired publication", 0, "e3"},
	} {
		var bodies []sip.BodyPart
		if tc.name == "modify of a replaced publication" {
			bodies = append(bodies, answering(pocsettings.Manual))
		}

		if res := pub.send(tc.expires, tc.etag, bodies...); res.StatusCode != 412 {
			t.Errorf("%s: %d", tc.name, res.StatusCode)
		}
	}

	if b := pub.client("c1"); b != current || b.Settings.ETag != "e2" || b.Settings.AnswerMode != "" || replaced.Settings.ETag != "e1" {
		t.Fatalf("publication changed: %+v", b.Settings)
	}

	if pub.client("c2") == nil {
		t.Fatal("removed by an expired entity-tag")
	}
}

// RFC 3903 section 4.3
// RFC 3903 section 4.4
// TS 24.379 clause 7.3.3
func TestPublishModify(t *testing.T) {
	pub := newPublisher(t, ThroughIMS)
	pub.bind("c1", "e1", pub.g.cfg.Clock.Now().Add(time.Hour), ueReg{token: "t1"})

	res := pub.send(600, "e1", answering(pocsettings.Manual))
	etag := res.Header.Get("SIP-ETag")

	if res.StatusCode != 200 || etag == "" || etag == "e1" || res.Header.Get("Expires") != "600" {
		t.Fatalf("modify: %d %v", res.StatusCode, res.Header)
	}

	if b := pub.client("c1"); b.Settings.ETag != etag || !b.AnswersManually(pub.g.cfg.Clock.Now()) {
		t.Fatalf("not modified: %+v", b.Settings)
	}

	refreshed := pub.send(600, etag)
	if refreshed.StatusCode != 200 || refreshed.Header.Get("SIP-ETag") == etag {
		t.Fatalf("refresh: %d %v", refreshed.StatusCode, refreshed.Header)
	}

	if b := pub.client("c1"); b.Settings.ETag != refreshed.Header.Get("SIP-ETag") || !b.AnswersManually(pub.g.cfg.Clock.Now()) {
		t.Fatalf("answer mode not kept on refresh: %+v", b.Settings)
	}

	if res := pub.send(600, etag, answering(pocsettings.Automatic)); res.StatusCode != 412 {
		t.Fatalf("modify with a former entity-tag: %d", res.StatusCode)
	}

	if res := pub.send(600, refreshed.Header.Get("SIP-ETag"), answering(pocsettings.Automatic)); res.StatusCode != 200 {
		t.Fatalf("modify to automatic: %d", res.StatusCode)
	}

	if pub.client("c1").AnswersManually(pub.g.cfg.Clock.Now()) {
		t.Fatal("answer mode not modified")
	}
}

// TS 24.379 clause 7.3.3
// TS 24.379 clause 7.3.4
// RFC 3903 section 6
func TestPublishWithoutSettings(t *testing.T) {
	pub := newPublisher(t, ThroughIMS)
	b := pub.bind("c1", "e1", pub.g.cfg.Clock.Now().Add(time.Hour), ueReg{token: "t1"})
	b.Settings.AnswerMode = pocsettings.Manual

	settingsOnly := sip.NewBodyPart(mcpttinfo.ContentType, []byte(`<mcpttinfo xmlns="urn:3gpp:ns:mcpttInfo:1.0"><mcptt-Params>`+
		`<mcptt-request-uri type="Normal"><mcpttURI>sip:alice@mcptt.example.com</mcpttURI></mcptt-request-uri>`+
		`<mcptt-client-id type="Normal"><mcpttString>c1</mcpttString></mcptt-client-id></mcptt-Params></mcpttinfo>`))

	for _, tc := range []struct {
		name string
		etag string
		body sip.BodyPart
	}{
		{"settings only", "", settingsOnly},
		{"authorisation", "", authorising("c2")},
		{"modify", "e1", sip.NewBodyPart("text/plain", []byte("x"))},
	} {
		res := pub.send(600, tc.etag, tc.body)
		if res.StatusCode != 415 || res.Header.Get("Accept") != accepted {
			t.Errorf("%s: %d %v", tc.name, res.StatusCode, res.Header)
		}
	}

	if b := pub.client("c1"); b.Settings.ETag != "e1" || b.Settings.AnswerMode != pocsettings.Manual || pub.client("c2") != nil {
		t.Fatalf("state changed: %+v", b.Settings)
	}

	if res := pub.send(0, "", settingsOnly); res.StatusCode != 200 || pub.client("c1") != nil {
		t.Fatalf("removal: %d", res.StatusCode)
	}
}

// TS 24.379 clause 7.3.3
func TestPublishAuthorisationRegistrationChanged(t *testing.T) {
	for _, tc := range []struct {
		name  string
		impus []string
		code  int
	}{
		{"same IMPUs", []string{"sip:a@ims.example.com"}, 200},
		{"other IMPUs", []string{"sip:a@ims.example.com", "tel:+15550100"}, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub := newPublisher(t, ThroughIMS)
			src := pub.bind("", "", time.Time{}, ueReg{token: "t1"})

			var again *binding

			pub.tokens.hook = func() {
				g := pub.g

				var ch change

				g.mu.Lock()
				defer g.mu.Unlock()

				again = src.registration()
				again.key = src.key
				again.reg.token = "t2"
				again.IMPUs = nil

				for _, s := range tc.impus {
					again.IMPUs = append(again.IMPUs, uri(t, s))
				}

				g.unbind(src, &ch, "")
				g.put(again)
			}

			res := pub.send(600, "", authorising("c1"), answering(pocsettings.Automatic))
			if res.StatusCode != tc.code {
				t.Fatalf("authorisation PUBLISH: %d", res.StatusCode)
			}

			b := pub.client("c1")

			switch tc.code {
			case 200:
				if b == nil || b.reg.token != "t2" {
					t.Fatalf("binding %+v", b)
				}
			default:
				if b != nil || res.Header.Get("Retry-After") == "" {
					t.Fatalf("bound %+v, %v", b, res.Header)
				}
			}
		})
	}
}

// TS 24.229 clause 5.7.1.3B
// TS 24.379 clause 7.3.3
func TestPublishAuthorisationOfOneOfSeveralUEs(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mode     Mode
		bind     func(pub *publisher)
		code     int
		contacts []string
	}{
		{"UEs of distinct tokens", ThroughIMS, func(pub *publisher) {
			pub.bind("c1", "", time.Time{}, ueReg{token: "t1"})
			pub.bind("", "", time.Time{}, ueReg{token: "t2"})
		}, 403, nil},
		{"one UE of two clients", ThroughIMS, func(pub *publisher) {
			pub.bind("c1", "", time.Time{}, ueReg{token: "t1"})
			pub.bind("c3", "", time.Time{}, ueReg{token: "t1"})
		}, 200, nil},
		{"UEs of distinct contacts", Direct, func(pub *publisher) {
			pub.bind("c1", "", time.Time{}, ueReg{}, "sip:ue1@192.0.2.1")
			pub.bind("", "", time.Time{}, ueReg{}, "sip:ue2@192.0.2.2")
		}, 403, nil},
		{"one UE of a contact", Direct, func(pub *publisher) {
			pub.bind("c1", "", time.Time{}, ueReg{}, "sip:ue1@192.0.2.1")
			pub.bind("c3", "", time.Time{}, ueReg{}, "sip:ue1@192.0.2.1")
		}, 200, []string{"sip:ue1@192.0.2.1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pub := newPublisher(t, tc.mode)
			tc.bind(pub)

			res := pub.send(600, "", authorising("c2"), answering(pocsettings.Automatic))
			if res.StatusCode != tc.code {
				t.Fatalf("authorisation PUBLISH: %d", res.StatusCode)
			}

			b := pub.client("c2")

			switch tc.code {
			case 200:
				if b == nil {
					t.Fatal("not bound")
				}

				var contacts []string
				for _, c := range b.contacts {
					contacts = append(contacts, c.addr.URI.String())
				}

				if !slices.Equal(contacts, tc.contacts) {
					t.Fatalf("contacts %v", contacts)
				}
			default:
				if ws, err := res.Header.Warnings(); b != nil || err != nil || len(ws) != 1 {
					t.Fatalf("bound %+v, %v", b, res.Header)
				}
			}
		})
	}
}
