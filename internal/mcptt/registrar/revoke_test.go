package registrar

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/siptest"
	"github.com/ellanetworks/ims/sip/transaction"
	"github.com/ellanetworks/ims/sip/ua"
)

type reconfigured struct {
	mu    sync.Mutex
	calls []reconfiguration
}

func (r *reconfigured) ImplicitConfigured(context.Context, time.Time, *settings.User, string) {}

func (r *reconfigured) Reconfigure(_ context.Context, _ time.Time, before, user *settings.User, client string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls = append(r.calls, reconfiguration{before: before, user: user, client: client})
}

func (r *reconfigured) LogOff(context.Context, time.Time, sip.URI, string) {}

func TestRevokeReconfigures(t *testing.T) {
	n := siptest.NewNet(t)
	addr := n.Addr()

	a, err := ua.New(ua.Config{
		Transaction: n.Config(transaction.Config{}),
		Contact:     sip.Address{URI: sip.URI{Scheme: "sip", Host: addr.Addr().String(), Port: addr.Port()}},
		Prepare:     func(context.Context, *sip.Request) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { n.Await(func() { _ = a.Shutdown(context.Background()) }, 2*64*transaction.DefaultT1) })

	snapshot := func(implicit ...string) *settings.Snapshot {
		t.Helper()

		s, err := settings.New(settings.Settings{
			System: settings.System{
				ParticipatingPSI: "sip:mcptt-participating@mcptt.example.com",
				ControllingPSI:   "sip:mcptt-controlling@mcptt.example.com",
			},
			ServiceConfiguration: settings.ServiceConfiguration{Domain: "mcptt.example.com"},
			Users: []settings.User{{
				MCPTTUserID: "sip:alice@mcptt.example.com", IMPUs: []string{"sip:a@ims.example.com"},
				ImplicitAffiliations: implicit,
			}},
			Groups: []settings.Group{{
				URI: "sip:fire@mcptt.example.com", InviteMembers: true, TNG3: 10 * time.Minute,
				List: settings.List{Entries: []settings.Entry{{URI: "sip:alice@mcptt.example.com"}}},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}

		return s
	}

	rec := &reconfigured{}
	st := a.NewStrand()
	g := New(Config{Mode: ThroughIMS, StrandOf: func(string) *ua.Strand { return st }, Affiliations: rec, Clock: a.Layer().Clock()})
	now := g.cfg.Clock.Now()
	alice, impu := uri(t, "sip:alice@mcptt.example.com"), uri(t, "sip:a@ims.example.com")

	for client, expires := range map[string]time.Time{"live": now.Add(time.Hour), "expired": now.Add(-10 * time.Second)} {
		var ch change

		g.bind(&binding{
			key: bindingKey{settings.Key(impu), client}, user: settings.Key(alice),
			Binding: Binding{MCPTTID: alice, ClientID: client, IMPU: impu, IMPUs: []sip.URI{impu}, Expires: expires},
		}, &ch)
	}

	before, after := snapshot(), snapshot("sip:fire@mcptt.example.com")
	g.Revoke(context.Background(), before, after)
	n.Quiesce()

	rec.mu.Lock()
	defer rec.mu.Unlock()

	if len(rec.calls) != 1 {
		t.Fatalf("reconfigured %d clients, want 1: %+v", len(rec.calls), rec.calls)
	}

	if c := rec.calls[0]; c.client != "live" || c.before != before.User(alice) || c.user != after.User(alice) {
		t.Errorf("reconfigured %+v", c)
	}
}

// TS 33.180 clause 5.1.3.2.1
func TestRevokeSignIn(t *testing.T) {
	on := settings.SignIn{Enabled: true, Issuer: "https://idp.example.com", ClientIDs: []string{"c"}, Audience: "a"}
	moved := on
	moved.Issuer = "https://other.example.com"

	for _, tc := range []struct {
		name          string
		before, after settings.SignIn
		impus         []string
		kept          bool
	}{
		{"stays off", settings.SignIn{}, settings.SignIn{}, []string{"sip:a@ims.example.com"}, true},
		{"IMPU removed while off", settings.SignIn{}, settings.SignIn{}, []string{"sip:b@ims.example.com"}, false},
		{"turned on", settings.SignIn{}, on, []string{"sip:a@ims.example.com"}, false},
		{"stays on", on, on, nil, true},
		{"issuer changed", on, moved, nil, false},
		{"turned off with the IMPU", on, settings.SignIn{}, []string{"sip:a@ims.example.com"}, true},
		{"turned off without the IMPU", on, settings.SignIn{}, []string{"sip:b@ims.example.com"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := siptest.NewNet(t)
			addr := n.Addr()

			a, err := ua.New(ua.Config{
				Transaction: n.Config(transaction.Config{}),
				Contact:     sip.Address{URI: sip.URI{Scheme: "sip", Host: addr.Addr().String(), Port: addr.Port()}},
				Prepare:     func(context.Context, *sip.Request) error { return nil },
			})
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { n.Await(func() { _ = a.Shutdown(context.Background()) }, 2*64*transaction.DefaultT1) })

			snapshot := func(si settings.SignIn, impus []string) *settings.Snapshot {
				t.Helper()

				s, err := settings.New(settings.Settings{
					System: settings.System{
						ParticipatingPSI: "sip:mcptt-participating@mcptt.example.com",
						ControllingPSI:   "sip:mcptt-controlling@mcptt.example.com",
					},
					ServiceConfiguration: settings.ServiceConfiguration{Domain: "mcptt.example.com"},
					Users:                []settings.User{{MCPTTUserID: "sip:alice@mcptt.example.com", IMPUs: impus}},
					SignIn:               si,
				})
				if err != nil {
					t.Fatal(err)
				}

				return s
			}

			before := []string{"sip:a@ims.example.com"}
			if tc.before.Enabled {
				before = nil
			}

			st := a.NewStrand()
			g := New(Config{Mode: ThroughIMS, StrandOf: func(string) *ua.Strand { return st }, Affiliations: &reconfigured{}, Clock: a.Layer().Clock()})
			alice, impu := uri(t, "sip:alice@mcptt.example.com"), uri(t, "sip:a@ims.example.com")

			var ch change

			g.bind(&binding{
				key: bindingKey{settings.Key(impu), "c"}, user: settings.Key(alice),
				Binding: Binding{MCPTTID: alice, ClientID: "c", IMPU: impu, IMPUs: []sip.URI{impu}, Expires: g.cfg.Clock.Now().Add(time.Hour)},
			}, &ch)

			g.Revoke(context.Background(), snapshot(tc.before, before), snapshot(tc.after, tc.impus))
			n.Quiesce()

			g.mu.Lock()
			kept, registered := g.clients["c"] != nil, len(g.impus[settings.Key(impu)]) == 1
			g.mu.Unlock()

			if kept != tc.kept || !registered {
				t.Fatalf("kept = %t, registered = %t, want %t, true", kept, registered, tc.kept)
			}
		})
	}
}
