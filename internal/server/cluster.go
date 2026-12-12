package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ellanetworks/ims/internal/api"
	"github.com/ellanetworks/ims/internal/cluster"
	"github.com/ellanetworks/ims/internal/config"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/encryption"
	"github.com/ellanetworks/ims/internal/icscf"
	"github.com/ellanetworks/ims/internal/oidc"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/internal/trust"
	"github.com/ellanetworks/ims/sip"
)

type secrets struct {
	d       *db.DB
	current atomic.Pointer[db.Secrets]
}

func newSecrets(ctx context.Context, d *db.DB, logger *slog.Logger) (*secrets, error) {
	s := &secrets{d: d}

	v, err := d.Secrets(ctx)

	switch {
	case errors.Is(err, encryption.ErrLocked):
		logger.WarnContext(ctx, "the secrets stay unavailable until this node unlocks its encryption keys")
	case errors.Is(err, encryption.ErrAuthentication), errors.Is(err, encryption.ErrMalformed),
		errors.Is(err, encryption.ErrNotEncrypted):
		logger.ErrorContext(ctx, "a cluster secret cannot be decrypted: logins fail until the encryption keys are "+
			"rotated, which replaces it", slog.Any("error", err))
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, err
	default:
		s.current.Store(&v)
	}

	return s, nil
}

func (s *secrets) reload(ctx context.Context, replaced bool) error {
	v, err := s.d.Secrets(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		if replaced || errors.Is(err, encryption.ErrLocked) {
			s.current.Store(nil)
		}

		return err
	}

	s.current.Store(&v)

	return nil
}

func (s *secrets) get() *db.Secrets {
	if v := s.current.Load(); v != nil {
		return v
	}

	if err := s.reload(context.Background(), true); err != nil {
		return nil
	}

	return s.current.Load()
}

func (s *secrets) jwt() []byte {
	if v := s.get(); v != nil {
		return v.JWT
	}

	return nil
}

func (s *secrets) cookieKey() []byte {
	if v := s.get(); v != nil {
		return v.OIDCCookieKey
	}

	return nil
}

func (s *Server) fenceOnRemoval(ctx context.Context, node *cluster.Node) {
	select {
	case <-ctx.Done():
		return
	case <-node.Removed():
	}

	s.mu.Lock()
	running := s.running
	s.running = false
	s.mu.Unlock()

	if !running {
		return
	}

	s.Logger.WarnContext(ctx, "removed from the cluster: closing SIP and Diameter, so that phones and peers move to the other nodes")

	s.setHandler(api.NewLimitedHandler(s.baseAPIConfig(), s.unavailable))
	s.stopRunning(ctx)
}

const labelCheckInterval = 200 * time.Millisecond

// RFC 6733 section 4.3.1
func (s *Server) waitForLabel(ctx context.Context) error {
	ticker := time.NewTicker(labelCheckInterval)
	defer ticker.Stop()

	logged := false

	for {
		_, err := s.node.CommittedLabel(ctx)
		if err == nil {
			return nil
		}

		if !logged {
			s.Logger.WarnContext(ctx, "Diameter and SIP wait for the cluster to record this node's Diameter host label",
				slog.Any("error", err))

			logged = true
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.node.Removed():
			return cluster.ErrRemoved
		case <-ticker.C:
		}
	}
}

func apiAddress(cfg config.Config, listening net.Addr) string {
	if cfg.Cluster == nil {
		return ""
	}

	scheme := "http"
	if cfg.API.TLS != nil {
		scheme = "https"
	}

	host := cfg.API.Address.Unmap().String()

	if !cfg.API.Address.IsValid() || cfg.API.Address.IsUnspecified() {
		h, _, err := net.SplitHostPort(cfg.Cluster.AdvertiseAddress())
		if err != nil {
			return ""
		}

		host = h
	}

	_, port, err := net.SplitHostPort(listening.String())
	if err != nil {
		return ""
	}

	return scheme + "://" + net.JoinHostPort(host, port)
}

type peerDirectory struct {
	self     string
	database *db.DB
	operator func() settings.Operator
	fallback icscf.Resolver
	logger   *slog.Logger
	onPeers  func([]netip.Addr)

	hosts  atomic.Pointer[map[string][]sip.Server]
	addrs  atomic.Pointer[[]netip.Addr]
	mcptt  atomic.Pointer[map[string][]netip.AddrPort]
	domain atomic.Pointer[trust.Domain]
}

func (p *peerDirectory) refresh(ctx context.Context) {
	members, err := p.database.Members(ctx)
	if err != nil {
		p.logger.ErrorContext(ctx, "failed to read the cluster members", slog.Any("error", err))
		return
	}

	op := p.operator()
	hosts := map[string][]sip.Server{}
	mcptt := map[string][]netip.AddrPort{}

	var addrs []netip.Addr

	for _, m := range members {
		if m.NodeID == p.self {
			continue
		}

		var servers []sip.Server

		for _, s := range m.SCSCFAddresses {
			a, err := netip.ParseAddrPort(s)
			if err != nil {
				continue
			}

			servers = append(servers, sip.Server{Transport: sip.TCP, Addr: a}, sip.Server{Transport: sip.UDP, Addr: a})

			if !slices.Contains(addrs, a.Addr().Unmap()) {
				addrs = append(addrs, a.Addr().Unmap())
			}
		}

		if len(servers) > 0 {
			hosts[canonicalHost(op.SCSCFHost(m.DiameterLabel))] = servers
		}

		for _, s := range m.MCPTTAddresses {
			a, err := netip.ParseAddrPort(s)
			if err != nil {
				continue
			}

			a = netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
			mcptt[m.NodeID] = append(mcptt[m.NodeID], a)

			if !slices.Contains(addrs, a.Addr()) {
				addrs = append(addrs, a.Addr())
			}
		}
	}

	p.hosts.Store(&hosts)
	p.addrs.Store(&addrs)
	p.mcptt.Store(&mcptt)

	if d := p.domain.Load(); d != nil {
		d.SetPeers(addrs)
	}

	if p.onPeers != nil {
		p.onPeers(addrs)
	}
}

func (p *peerDirectory) bind(d *trust.Domain) {
	p.domain.Store(d)

	if addrs := p.addrs.Load(); addrs != nil {
		d.SetPeers(*addrs)
	}
}

func (p *peerDirectory) peer(a netip.Addr) bool {
	addrs := p.addrs.Load()

	return addrs != nil && slices.Contains(*addrs, a.Unmap())
}

func (p *peerDirectory) mcpttOf(node string) []netip.AddrPort {
	if m := p.mcptt.Load(); m != nil {
		return (*m)[node]
	}

	return nil
}

// RFC 3263 section 4
func (p *peerDirectory) Resolve(ctx context.Context, u sip.URI) ([]sip.Server, error) {
	if hosts := p.hosts.Load(); hosts != nil && u.IsSIP() && !u.IsSIPS() {
		if servers := (*hosts)[canonicalHost(u.Host)]; len(servers) > 0 {
			v, ok := u.Params.Get("transport")
			if !ok {
				return servers, nil
			}

			return slices.DeleteFunc(slices.Clone(servers), func(s sip.Server) bool {
				return !strings.EqualFold(string(s.Transport), v)
			}), nil
		}
	}

	return p.fallback.Resolve(ctx, u)
}

func canonicalHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func encryptionConfig(e config.Encryption) cluster.EncryptionConfig {
	out := cluster.EncryptionConfig{Key: keySource(e.Key)}

	if p := e.PreviousKey; p != nil {
		previous := keySource(*p)
		out.Previous = &previous
	}

	return out
}

func keySource(k config.EncryptionKey) cluster.KeySource {
	out := cluster.KeySource{Type: k.Type, Path: k.File.Path}

	if p := k.PKCS11; p != nil {
		out.PKCS11 = &encryption.PKCS11Config{
			Library: p.Library, TokenLabel: p.TokenLabel, Slot: p.Slot, PINFile: p.PINFile, KeyLabel: p.KeyLabel,
			Mechanism: p.Mechanism,
		}
	}

	return out
}

type reloader struct {
	d          *db.DB
	secrets    *secrets
	oidc       *oidc.Live
	logger     *slog.Logger
	keys       <-chan struct{}
	wake       chan struct{}
	secretsDue atomic.Bool
	oidcDue    atomic.Bool
	replaced   atomic.Bool
}

func newReloader(d *db.DB, s *secrets, o *oidc.Live, keys <-chan struct{}, logger *slog.Logger) *reloader {
	return &reloader{d: d, secrets: s, oidc: o, keys: keys, logger: logger, wake: make(chan struct{}, 1)}
}

func (r *reloader) request(secrets, oidc, replaced bool) {
	if !secrets && !oidc {
		return
	}

	if secrets {
		r.secretsDue.Store(true)
	}

	if oidc {
		r.oidcDue.Store(true)
	}

	if replaced {
		r.replaced.Store(true)
	}

	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *reloader) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.keys:
			r.request(true, true, false)
			continue
		case <-r.wake:
		}

		replaced := r.replaced.Swap(false)

		if r.secretsDue.Swap(false) {
			if err := r.secrets.reload(ctx, replaced); err != nil && !errors.Is(err, encryption.ErrLocked) {
				r.logger.ErrorContext(ctx, "failed to reload the secrets", slog.Any("error", err))
			}
		}

		if r.oidcDue.Swap(false) {
			if err := r.oidc.Reload(ctx, r.d.GetOIDC); err != nil {
				r.logger.ErrorContext(ctx, "failed to reload the OIDC settings", slog.Any("error", err))
			}
		}
	}
}
