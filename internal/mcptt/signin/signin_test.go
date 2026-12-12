package signin

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/mcptt/registrar"
	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/go-jose/go-jose/v4"
)

const (
	alice    = "sip:alice@mcptt.example.com"
	audience = "ella-ims"
	clientID = "ella-mcptt"
)

type idp struct {
	srv   *httptest.Server
	key   *ecdsa.PrivateKey
	ca    string
	hits  atomic.Int64
	ready atomic.Bool
}

func newIDP(t *testing.T) *idp {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	p := &idp{key: key}
	p.ready.Store(true)

	p.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.hits.Add(1)

		if !p.ready.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}

		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer": p.srv.URL, "jwks_uri": p.srv.URL + "/jwks", "authorization_endpoint": p.srv.URL + "/auth",
				"token_endpoint": p.srv.URL + "/token", "id_token_signing_alg_values_supported": []string{"ES256"},
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
				{Key: &p.key.PublicKey, KeyID: "k1", Algorithm: "ES256", Use: "sig"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.srv.Close)

	p.ca = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.srv.Certificate().Raw}))

	return p
}

func (p *idp) claims(now time.Time) map[string]any {
	return map[string]any{
		"iss": p.srv.URL, "aud": []string{audience, "account"}, "exp": now.Add(5 * time.Minute).Unix(),
		"iat": now.Unix(), "scope": "openid " + Scope, "client_id": clientID, "mcptt_id": alice,
	}
}

func (p *idp) sign(t *testing.T, claims map[string]any) string {
	t.Helper()

	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: p.key},
		(&jose.SignerOptions{}).WithType("at+jwt").WithHeader("kid", "k1"))
	if err != nil {
		t.Fatal(err)
	}

	b, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}

	jws, err := s.Sign(b)
	if err != nil {
		t.Fatal(err)
	}

	out, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}

	return out
}

func raw(header, claims map[string]any, sign func(string) string) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}

	input := enc(header) + "." + enc(claims)

	return input + "." + sign(input)
}

func snapshot(t *testing.T, si settings.SignIn) *settings.Snapshot {
	t.Helper()

	s, err := settings.New(settings.Settings{
		System: settings.System{
			ParticipatingPSI: "sip:mcptt-participating@mcptt.example.com", ControllingPSI: "sip:mcptt-controlling@mcptt.example.com",
		},
		ServiceConfiguration: settings.ServiceConfiguration{Domain: "mcptt.example.com"},
		Users:                []settings.User{{MCPTTUserID: alice, IMPUs: []string{"sip:alice@ims.example.com"}}},
		SignIn:               si,
	})
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func impus(t *testing.T) []sip.URI {
	t.Helper()

	u, err := sip.ParseURI("sip:001010000000001@ims.mnc001.mcc001.3gppnetwork.org")
	if err != nil {
		t.Fatal(err)
	}

	return []sip.URI{u}
}

// TS 33.180 clause B.11.2
func TestAuthorise(t *testing.T) {
	p := newIDP(t)
	now := time.Now()
	cfg := snapshot(t, settings.SignIn{
		Enabled: true, Issuer: p.srv.URL, ClientIDs: []string{"other", clientID}, Audience: audience, CACertificate: p.ca,
	})
	tokens := &Tokens{Now: func() time.Time { return now }}

	with := func(k string, v any) string {
		c := p.claims(now)
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}

		return p.sign(t, c)
	}

	hs256 := raw(map[string]any{"alg": "HS256", "kid": "k1"}, p.claims(now), func(in string) string {
		m := hmac.New(sha256.New, []byte("secret"))
		m.Write([]byte(in))

		return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	})
	none := raw(map[string]any{"alg": "none"}, p.claims(now), func(string) string { return "" })

	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	forged := (&idp{srv: p.srv, key: other}).sign(t, p.claims(now))

	for _, tc := range []struct {
		name  string
		token string
		want  error
	}{
		{"valid", p.sign(t, p.claims(now)), nil},
		{"string audience", with("aud", audience), nil},
		{"within leeway", with("exp", now.Add(-20*time.Second).Unix()), nil},
		{"expired", with("exp", now.Add(-40*time.Second).Unix()), registrar.ErrToken},
		{"no expiry", with("exp", nil), registrar.ErrToken},
		{"other issuer", with("iss", "https://evil.example.com"), registrar.ErrToken},
		{"other audience", with("aud", "someone-else"), ErrAudience},
		{"no scope", with("scope", "openid"), ErrScope},
		{"scope prefix", with("scope", Scope+"x"), ErrScope},
		{"other client", with("client_id", "rogue"), ErrClient},
		{"no client", with("client_id", nil), ErrClient},
		{"unknown user", with("mcptt_id", "sip:mallory@mcptt.example.com"), registrar.ErrUnknown},
		{"no mcptt_id", with("mcptt_id", nil), registrar.ErrToken},
		{"forged signature", forged, registrar.ErrToken},
		{"HMAC", hs256, registrar.ErrToken},
		{"alg none", none, registrar.ErrToken},
		{"garbage", "a.b.c", registrar.ErrToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, err := tokens.Authorise(t.Context(), cfg, tc.token, impus(t))

			switch {
			case tc.want == nil && (err != nil || u == nil || u.ID().String() != alice):
				t.Fatalf("Authorise = %v, %v, want %s", u, err, alice)
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Fatalf("Authorise = %v, %v, want %v", u, err, tc.want)
			}
		})
	}
}

func TestAuthoriseOff(t *testing.T) {
	cfg := snapshot(t, settings.SignIn{})

	if _, err := (&Tokens{}).Authorise(t.Context(), cfg, "a.b.c", nil); !errors.Is(err, registrar.ErrToken) {
		t.Fatalf("Authorise = %v, want the unsigned check", err)
	}
}

func TestProviderFailure(t *testing.T) {
	p := newIDP(t)
	now := time.Now()
	cfg := snapshot(t, settings.SignIn{
		Enabled: true, Issuer: p.srv.URL, ClientIDs: []string{clientID}, Audience: audience, CACertificate: p.ca,
	})
	tokens := &Tokens{Now: func() time.Time { return now }}
	token := p.sign(t, p.claims(now))

	p.ready.Store(false)

	for range 3 {
		if _, err := tokens.Authorise(t.Context(), cfg, token, nil); !errors.Is(err, ErrProvider) {
			t.Fatalf("Authorise = %v, want ErrProvider", err)
		}
	}

	if n := p.hits.Load(); n != 1 {
		t.Fatalf("%d fetches while the failure is cached, want 1", n)
	}

	p.ready.Store(true)

	now = now.Add(failureTTL)

	if _, err := tokens.Authorise(t.Context(), cfg, p.sign(t, p.claims(now)), nil); err != nil {
		t.Fatalf("Authorise after the failure expired = %v", err)
	}
}

func TestUntrustedCertificate(t *testing.T) {
	p := newIDP(t)
	cfg := snapshot(t, settings.SignIn{Enabled: true, Issuer: p.srv.URL, ClientIDs: []string{clientID}, Audience: audience})

	_, err := (&Tokens{}).Authorise(t.Context(), cfg, p.sign(t, p.claims(time.Now())), nil)
	if !errors.Is(err, ErrProvider) || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("Authorise = %v, want a certificate error", err)
	}
}
