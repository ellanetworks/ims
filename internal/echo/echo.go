package echo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/ellanetworks/ims/internal/as"
	"github.com/ellanetworks/ims/internal/config"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/transaction"
	"github.com/ellanetworks/ims/sip/ua"
)

const (
	Port = config.EchoPort

	// RFC 4028 section 4
	sessionInterval = 1800 * time.Second
)

func Host(homeDomain string) string { return "echo." + homeDomain }

type Config struct {
	Addresses   []netip.Addr
	Transaction transaction.Config
	Logger      *slog.Logger

	MinPort, MaxPort int
}

type AS struct {
	agent   *ua.Agent
	clock   transaction.Clock
	locals  []netip.AddrPort
	trusted []netip.Prefix
	pools   []*portPool
	log     *slog.Logger

	mu    sync.Mutex
	calls map[*call]struct{}
	down  bool
}

func Start(ctx context.Context, cfg Config) (*AS, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	logger = logger.With(slog.String("role", "echo"))

	if len(cfg.Addresses) == 0 {
		return nil, errors.New("start the echo server: no SIP address to listen on")
	}

	if cfg.MinPort == 0 && cfg.MaxPort == 0 {
		cfg.MinPort, cfg.MaxPort = config.EchoMediaMinPort, config.EchoMediaMaxPort
	}

	a := &AS{log: logger, calls: map[*call]struct{}{}}

	for _, addr := range cfg.Addresses {
		a.locals = append(a.locals, netip.AddrPortFrom(addr, Port))
		a.trusted = append(a.trusted, netip.PrefixFrom(addr, addr.BitLen()))
		a.pools = append(a.pools, newPortPool(addr, cfg.MinPort, cfg.MaxPort))
	}

	tc := cfg.Transaction
	tc.Logger, tc.Filter = logger, a.trustDomain
	tc.TraceContext = func(f sip.Flow) bool { return a.isTrusted(f.Remote.Addr()) }

	agent, err := ua.New(ua.Config{
		Transaction:  tc,
		Prepare:      as.Prepare(context.WithoutCancel(ctx), a.locals, &sip.Resolver{}),
		Contact:      sip.Address{URI: sip.URI{Scheme: "sip", Host: sip.FormatHost(a.locals[0].Addr()), Port: a.locals[0].Port()}},
		Supported:    []string{sip.OptionTagPrecondition},
		Understood:   []string{sip.OptionTagPrecondition},
		SessionTimer: ua.SessionTimer{Interval: sessionInterval, Refresher: sip.RefresherUAC},
		Logger:       logger,
		OnInvite:     a.onInvite,
		OnRequest:    a.onRequest,
	})
	if err != nil {
		return nil, err
	}

	a.agent, a.clock = agent, agent.Layer().Clock()

	for _, l := range a.locals {
		if err := agent.Layer().Serve(l); err != nil {
			return nil, errors.Join(fmt.Errorf("serve the echo server in memory: %w", err), agent.Shutdown(ctx))
		}
	}

	logger.InfoContext(ctx, "echo server started", slog.Int("min_port", cfg.MinPort), slog.Int("max_port", cfg.MaxPort))

	return a, nil
}

func (a *AS) Servers() []sip.Server {
	servers := make([]sip.Server, len(a.locals))
	for i, l := range a.locals {
		servers[i] = sip.Server{Transport: sip.UDP, Addr: l}
	}

	return servers
}

func (a *AS) Shutdown(ctx context.Context) error {
	a.mu.Lock()
	a.down = true

	calls := make([]*call, 0, len(a.calls))
	for c := range a.calls {
		calls = append(calls, c)
	}
	a.mu.Unlock()

	var wg sync.WaitGroup

	for _, c := range calls {
		wg.Go(func() { c.hangUp(ctx) })
	}

	wg.Wait()

	return a.agent.Shutdown(ctx)
}

func (a *AS) pool(remote netip.Addr) *portPool {
	i := slices.IndexFunc(a.pools, func(p *portPool) bool { return p.addr.Is4() == remote.Unmap().Is4() })
	if i < 0 {
		return nil
	}

	return a.pools[i]
}

func (a *AS) track(c *call) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.down {
		return false
	}

	a.calls[c] = struct{}{}

	return true
}

func (a *AS) untrack(c *call) {
	a.mu.Lock()
	defer a.mu.Unlock()

	delete(a.calls, c)
}

func (a *AS) onRequest(_ context.Context, r *ua.Request) {
	switch r.Message().Method {
	case "OPTIONS":
		_ = r.Respond(ua.Reply{Code: 200, Header: a.agent.Capabilities()})
	default:
		_ = r.Reject(405, sip.Field{Name: "Allow", Value: a.agent.Capabilities().Get("Allow")})
	}
}

func (a *AS) isTrusted(addr netip.Addr) bool {
	addr = addr.Unmap()

	return slices.ContainsFunc(a.trusted, func(p netip.Prefix) bool { return p.Contains(addr) })
}

var errUntrusted = errors.New("echo: from outside the IMS")

// TS 24.229 clause 4.4.1
func (a *AS) trustDomain(m sip.Message) error {
	if req, ok := m.(*sip.Request); ok && !a.isTrusted(req.Flow.Remote.Addr()) {
		a.log.Warn("request from outside the trust domain", slog.String("method", req.Method),
			slog.String("source", req.Flow.Remote.String()))

		return &sip.StatusError{StatusCode: 403, Err: errUntrusted}
	}

	return nil
}
