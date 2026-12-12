package signin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/ellanetworks/ims/internal/mcptt/registrar"
	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/internal/oidc"
	"github.com/ellanetworks/ims/sip"
)

// TS 33.180 clause B.4.2.2
const Scope = "3gpp:mc:ptt_service"

// TS 33.180 clause B.2.2.2
const leeway = 30 * time.Second

const (
	timeout    = 5 * time.Second
	failureTTL = 15 * time.Second
)

var (
	ErrProvider = errors.New("signin: the identity provider")
	ErrAudience = errors.New("signin: the token is not for this audience")
	ErrScope    = errors.New("signin: the token lacks the scope " + Scope)
	ErrClient   = errors.New("signin: the token is for another client")
)

type Tokens struct {
	Now func() time.Time

	mu      sync.Mutex
	current *fetch
	failed  *failure
}

type fetch struct {
	key  string
	done chan struct{}
	v    *gooidc.IDTokenVerifier
	err  error
}

type failure struct {
	key string
	at  time.Time
	err error
}

var _ registrar.TokenCheck = (*Tokens)(nil)

// TS 33.180 clause 5.1.3.1
// TS 33.180 clause B.11.2
// RFC 7519 section 7.2
func (t *Tokens) Authorise(ctx context.Context, cfg *settings.Snapshot, token string, impus []sip.URI) (*settings.User, error) {
	si := cfg.SignIn()
	if !si.Enabled {
		return registrar.Unvalidated{}.Authorise(ctx, cfg, token, impus)
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	v, err := t.verifier(ctx, si)
	if err != nil {
		return nil, err
	}

	tok, err := v.Verify(ctx, token)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", registrar.ErrToken, err)
	}

	var claims struct {
		Scope    string `json:"scope"`
		ClientID string `json:"client_id"`
		MCPTTID  string `json:"mcptt_id"`
	}

	if err := tok.Claims(&claims); err != nil {
		return nil, fmt.Errorf("%w: %w", registrar.ErrToken, err)
	}

	switch {
	case !slices.Contains(tok.Audience, si.Audience):
		return nil, fmt.Errorf("%w: %v", ErrAudience, tok.Audience)
	case !slices.Contains(strings.Fields(claims.Scope), Scope):
		return nil, fmt.Errorf("%w: %q", ErrScope, claims.Scope)
	case !slices.Contains(si.ClientIDs, claims.ClientID):
		return nil, fmt.Errorf("%w: %q", ErrClient, claims.ClientID)
	}

	id, err := sip.ParseURI(claims.MCPTTID)
	if err != nil {
		return nil, fmt.Errorf("%w: mcptt_id: %w", registrar.ErrToken, err)
	}

	u := cfg.User(id)
	if u == nil {
		return nil, fmt.Errorf("%w: %s", registrar.ErrUnknown, id)
	}

	return u, nil
}

func (t *Tokens) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}

	return time.Now()
}

func (t *Tokens) verifier(ctx context.Context, si settings.SignIn) (*gooidc.IDTokenVerifier, error) {
	key := si.Issuer + "\x00" + si.CACertificate
	now := t.now()

	t.mu.Lock()

	if f := t.failed; f != nil && f.key == key && now.Sub(f.at) < failureTTL && !now.Before(f.at) {
		t.mu.Unlock()
		return nil, f.err
	}

	f := t.current
	if f == nil || f.key != key {
		f = &fetch{key: key, done: make(chan struct{})}
		t.current = f

		go t.fetch(f, si.Issuer, si.CACertificate)
	}

	t.mu.Unlock()

	select {
	case <-f.done:
		return f.v, f.err
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", ErrProvider, ctx.Err())
	}
}

func (t *Tokens) fetch(f *fetch, issuer, caCertificate string) {
	f.v, f.err = t.newVerifier(issuer, caCertificate)

	if f.err != nil {
		t.mu.Lock()

		if t.current == f {
			t.current = nil
		}

		t.failed = &failure{key: f.key, at: t.now(), err: f.err}
		t.mu.Unlock()
	}

	close(f.done)
}

func (t *Tokens) newVerifier(issuer, caCertificate string) (*gooidc.IDTokenVerifier, error) {
	client, err := oidc.HTTPClient(caCertificate)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProvider, err)
	}

	p, err := gooidc.NewProvider(gooidc.ClientContext(context.Background(), client), issuer)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProvider, err)
	}

	return p.Verifier(&gooidc.Config{
		SkipClientIDCheck:    true,
		SupportedSigningAlgs: oidc.SigningAlgorithms(),
		Now:                  func() time.Time { return t.now().Add(-leeway) },
	}), nil
}
