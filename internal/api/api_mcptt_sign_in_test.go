package api

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/ellanetworks/ims/internal/db"
	mcpttsettings "github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/go-jose/go-jose/v4"
)

type signInIDP struct {
	issuer string
	ca     string
	down   atomic.Bool
}

func newSignInIDP(t *testing.T) *signInIDP {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	p := &signInIDP{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}

		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer": p.issuer, "authorization_endpoint": p.issuer + "/auth", "token_endpoint": p.issuer + "/token",
				"jwks_uri": p.issuer + "/keys", "response_types_supported": []string{"code"},
				"id_token_signing_alg_values_supported": []string{"ES256"},
			})
		case "/keys":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
				{Key: key.Public(), KeyID: "sig", Algorithm: "ES256", Use: "sig"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	p.issuer = srv.URL
	p.ca = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))

	return p
}

func newSignInEnv(t *testing.T) *mcpttEnv {
	t.Helper()

	e := newMCPTTEnv(t)

	for target := e.db.Schema() + 1; target <= db.SchemaVersion(); target++ {
		if err := e.db.Migrate(t.Context(), target); err != nil {
			t.Fatal(err)
		}
	}

	return e
}

func signInBody(t *testing.T, s MCPTTSignIn) string {
	t.Helper()

	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func TestMCPTTSignIn(t *testing.T) {
	e := newSignInEnv(t)
	idp := newSignInIDP(t)

	var got MCPTTSignIn

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/sign-in", "", &got)

	if !reflect.DeepEqual(got, MCPTTSignIn{ClientIDs: []string{}}) {
		t.Fatalf("default = %+v", got)
	}

	on := MCPTTSignIn{
		Enabled: true, Issuer: idp.issuer, ClientIDs: []string{"ella-mcptt"}, Audience: "ella-ims", CACertificate: idp.ca,
	}

	e.ok(http.StatusOK, "PUT", "/api/v1/mcptt/sign-in", signInBody(t, on), &got)

	if !reflect.DeepEqual(got, on) {
		t.Fatalf("stored = %+v, want %+v", got, on)
	}

	if s := e.live.Get().SignIn; !s.Enabled || s.Issuer != idp.issuer {
		t.Fatalf("live = %+v", s)
	}

	e.ok(http.StatusCreated, "POST", "/api/v1/mcptt/users", `{"mcptt_id": "sip:carol@mcptt.example.com", "impus": []}`, nil)

	off := on
	off.Enabled = false

	e.fails(http.StatusConflict, "PUT", "/api/v1/mcptt/sign-in", signInBody(t, off),
		"the user sip:carol@mcptt.example.com: impus: needs at least one IMPU unless sign-in is enabled")

	e.ok(http.StatusOK, "PUT", "/api/v1/mcptt/users/sip:carol@mcptt.example.com", `{"impus": ["sip:carol@ims.example.com"]}`, nil)
	e.ok(http.StatusOK, "PUT", "/api/v1/mcptt/sign-in", signInBody(t, off), &got)

	if !reflect.DeepEqual(got, off) {
		t.Fatalf("stored = %+v, want %+v", got, off)
	}

	stored, err := e.db.GetMCPTTSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	want := mcpttsettings.SignIn{Issuer: idp.issuer, ClientIDs: []string{"ella-mcptt"}, Audience: "ella-ims", CACertificate: idp.ca}
	if !reflect.DeepEqual(stored.SignIn, want) {
		t.Fatalf("database = %+v, want %+v", stored.SignIn, want)
	}
}

func TestMCPTTSignInRefused(t *testing.T) {
	e := newSignInEnv(t)
	idp := newSignInIDP(t)

	valid := MCPTTSignIn{
		Enabled: true, Issuer: idp.issuer, ClientIDs: []string{"ella-mcptt"}, Audience: "ella-ims", CACertificate: idp.ca,
	}

	with := func(f func(*MCPTTSignIn)) string {
		s := valid
		s.ClientIDs = append([]string(nil), valid.ClientIDs...)
		f(&s)

		return signInBody(t, s)
	}

	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"http issuer", 400, with(func(s *MCPTTSignIn) { s.Issuer = "http://idp.example.com" }), "issuer must be an https URL"},
		{"no issuer", 400, with(func(s *MCPTTSignIn) { s.Issuer = "" }), "issuer is required"},
		{
			"no client", 400, with(func(s *MCPTTSignIn) { s.ClientIDs = nil }),
			"client_ids: needs at least one client ID when sign-in is enabled",
		},
		{"twice", 400, with(func(s *MCPTTSignIn) { s.ClientIDs = []string{"a", "a"} }), "client_ids[1]: a is listed twice"},
		{"no audience", 400, with(func(s *MCPTTSignIn) { s.Audience = "" }), "audience: is required when sign-in is enabled"},
		{
			"unknown field", 400, `{"enabled": false, "issuer": "", "client_ids": [], "audience": "", "ca_certificate": "", "x": 1}`,
			"Invalid request data",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, res := e.do("PUT", "/api/v1/mcptt/sign-in", tc.body)

			var msg string

			_ = json.Unmarshal(res, &msg)

			if code != tc.status || msg != tc.want {
				t.Errorf("%d %q, want %d %q", code, msg, tc.status, tc.want)
			}
		})
	}

	t.Run("untrusted certificate", func(t *testing.T) {
		code, _ := e.do("PUT", "/api/v1/mcptt/sign-in", with(func(s *MCPTTSignIn) { s.CACertificate = "" }))
		if code != http.StatusBadGateway {
			t.Errorf("status = %d, want 502", code)
		}
	})

	t.Run("provider down", func(t *testing.T) {
		idp.down.Store(true)

		code, _ := e.do("PUT", "/api/v1/mcptt/sign-in", signInBody(t, valid))
		if code != http.StatusBadGateway {
			t.Errorf("status = %d, want 502", code)
		}
	})

	if s := e.live.Get().SignIn; s.Enabled {
		t.Fatalf("a refused change was applied: %+v", s)
	}
}
