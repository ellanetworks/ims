package server

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/ims/internal/api"
	"github.com/ellanetworks/ims/internal/as"
	"github.com/ellanetworks/ims/internal/callrecords"
	"github.com/ellanetworks/ims/internal/cluster"
	"github.com/ellanetworks/ims/internal/config"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/echo"
	"github.com/ellanetworks/ims/internal/ibcf"
	"github.com/ellanetworks/ims/internal/ipsmgw"
	"github.com/ellanetworks/ims/internal/mcptt"
	mcpttserver "github.com/ellanetworks/ims/internal/mcptt/server"
	"github.com/ellanetworks/ims/internal/oidc"
	"github.com/ellanetworks/ims/internal/pcscf"
	"github.com/ellanetworks/ims/internal/scscf"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/internal/sipcapture"
	"github.com/ellanetworks/ims/internal/tracing"
	"github.com/ellanetworks/ims/internal/trunkmon"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/transaction"
	"github.com/ellanetworks/ims/ui"
	"github.com/ellanetworks/ims/version"
	"go.opentelemetry.io/otel/trace"
)

var ErrAlreadyStarted = errors.New("server: already started")

const (
	tracerName = "github.com/ellanetworks/ims/internal/server"
	roleIMS    = "ims"
)

const trunkMediaTimeout = 60 * time.Second

const (
	ShutdownTimeout = mcpttStopTime + pcscf.DefaultPolicyTimeout + diameterDisconnectTime + recordsFlushTime +
		tracesFlushTime + time.Second

	mcpttStopTime = 5 * time.Second

	// RFC 6733 section 5.4
	diameterDisconnectTime = 2 * time.Second
	recordsFlushTime       = 2 * time.Second
	tracesFlushTime        = 2 * time.Second
)

type Server struct {
	Config config.Config
	Logger *slog.Logger

	IPsec pcscf.Kernel

	DiameterHandshakeTimeout time.Duration

	MinExpires       time.Duration
	ReauthInterval   time.Duration
	ReauthExpires    time.Duration
	NoAnswerTimeout  time.Duration
	MediaLossTimeout time.Duration
	GroupNoAnswer    time.Duration

	TrunkMediaTimeout      time.Duration
	TrunkKeepaliveFailures int

	ASTimeout        time.Duration
	PruneInterval    time.Duration
	MCPTTOrphanAfter time.Duration
	BcryptCost       int
	TracerProvider   trace.TracerProvider

	tracerProvider  trace.TracerProvider
	shutdownTracing func(context.Context) error
	detached        tracing.Detached

	database    *db.DB
	node        *cluster.Node
	draining    atomic.Bool
	records     *callrecords.Recorder
	sipMessages *sipcapture.Recorder
	stopCapture context.CancelFunc
	captureDone chan struct{}
	metrics     *metrics
	stopPrune   context.CancelFunc
	pruneDone   chan struct{}
	stopSweep   context.CancelFunc
	sweepDone   chan struct{}
	readiness   *readiness
	stopReady   context.CancelFunc
	events      *events
	stopEvents  func()
	readyDone   chan struct{}
	settings    *settings.Live
	apiServer   *http.Server
	apiListener net.Listener
	apiTLS      *tls.Config
	handler     atomic.Pointer[http.Handler]
	errs        chan error
	stopForming context.CancelFunc
	forming     sync.WaitGroup
	drain       *drainer
	stopDrain   context.CancelFunc
	drainDone   chan struct{}
	refusing    atomic.Bool

	mu      sync.Mutex
	running bool

	mcptt           atomic.Pointer[mcptt.AS]
	mcpttCluster    *mcpttCluster
	ases            builtinASs
	peers           *peerDirectory
	mcpttHomeDomain string
	mcpttHosts      []string

	ipsmgw           atomic.Pointer[ipsmgw.AS]
	ipsmgwHomeDomain string
	ipsmgwPLMN       string
	ipsmgwHosts      []string

	echo      atomic.Pointer[echo.AS]
	echoHosts []string

	trunks *trunkmon.Monitor

	core       atomic.Pointer[core]
	stopFollow context.CancelFunc
	followDone chan struct{}

	sipFailed chan struct{}
}

type core struct {
	settings    settings.Settings
	node        *diameter.Node
	diameterLns []diameter.Listener
	realms      *realms
	policy      *policyFunction
	sip         *sipServer

	failed *atomic.Bool
}

func (s *Server) Err() <-chan error {
	return s.errs
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	(*s.handler.Load()).ServeHTTP(w, r)
}

func (s *Server) setHandler(h http.Handler) {
	s.handler.Store(&h)
}

func (s *Server) Start(ctx context.Context) error {
	if s.apiServer != nil {
		return ErrAlreadyStarted
	}

	if s.Logger == nil {
		s.Logger = slog.Default()
	}

	cfg := s.Config

	tlsConfig, err := apiTLS(cfg.API.TLS)
	if err != nil {
		return err
	}

	if err := s.startTracing(ctx); err != nil {
		return err
	}

	s.detached = tracing.NewDetached(s.tracerProvider, tracerName, roleIMS)

	var apiLC net.ListenConfig

	apiLn, err := apiLC.Listen(ctx, "tcp", netip.AddrPortFrom(cfg.API.Address, uint16(cfg.API.Port)).String())
	if err != nil {
		s.stopTracing(ctx)
		return fmt.Errorf("listen for the API: %w", err)
	}

	database, err := db.Open(ctx, cfg.DB.Path, db.WithTracerProvider(s.tracerProvider))
	if err != nil {
		_ = apiLn.Close()

		s.stopTracing(ctx)

		return err
	}

	clusterCfg := cluster.Config{
		Dir: filepath.Join(filepath.Dir(cfg.DB.Path), "raft"), Version: version.Get().Version, Now: time.Now,
		Logger: s.Logger, DiameterLabel: cfg.Diameter.HostLabel, TracerProvider: s.tracerProvider,
		Encryption: encryptionConfig(cfg.Encryption),
	}

	if c := cfg.Cluster; c != nil {
		clusterCfg.Address = netip.AddrPortFrom(c.Address, uint16(c.Port)).String()
		clusterCfg.Advertise = c.AdvertiseAddress()
		clusterCfg.Join = c.JoinAddresses()
		clusterCfg.BootstrapExpect = c.BootstrapExpect
		clusterCfg.SecretFile = c.SecretFile
		clusterCfg.APIAddress = apiAddress(cfg, apiLn.Addr())
	}

	events := subscribeEvents(database)

	node, err := cluster.Open(ctx, clusterCfg, database)
	if err != nil {
		_ = apiLn.Close()
		_ = database.Close()

		s.stopTracing(ctx)

		return err
	}

	s.Config.Diameter.HostLabel = node.DiameterLabel()

	closeStore := func() {
		if err := errors.Join(node.Close(), database.Close()); err != nil {
			s.Logger.ErrorContext(ctx, "failed to close the database", slog.Any("error", err))
		}
	}

	s.database, s.node, s.events = database, node, events
	s.records = callrecords.New(callrecords.Config{Store: database, NodeID: node.ID(), Logger: s.Logger})
	s.sipMessages = sipcapture.New(sipcapture.Config{
		Store: database, Settings: s.sipMessageSettings, Trunk: s.trunkOf, Logger: s.Logger,
	})

	s.metrics, err = newMetrics(database, node, s.records, func() ([]settings.Peer, []diameter.PeerStatus) {
		if s.settings == nil {
			return nil, nil
		}

		return s.settings.Get().Peers, coreView{s}.Peers()
	}, func() []settings.Trunk {
		if s.settings == nil {
			return nil
		}

		return s.settings.Get().Trunks
	})
	if err != nil {
		_ = apiLn.Close()
		_ = s.records.Close(ctx)

		closeStore()

		s.stopTracing(ctx)

		return err
	}

	s.readiness = &readiness{node: node, stopping: s.draining.Load, metrics: s.metrics.readiness, logger: s.Logger}

	readyCtx, stopReady := context.WithCancel(context.WithoutCancel(ctx))
	s.stopReady, s.readyDone = stopReady, make(chan struct{})

	go func() {
		defer close(s.readyDone)

		s.readiness.run(readyCtx)
	}()

	s.apiListener, s.apiTLS = apiLn, tlsConfig
	s.apiServer = &http.Server{
		Handler:           s,
		ErrorLog:          slog.NewLogLogger(s.Logger.Handler(), slog.LevelWarn),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       time.Minute,
		WriteTimeout:      time.Minute,
		IdleTimeout:       2 * time.Minute,
		TLSConfig:         tlsConfig,
	}

	s.errs = make(chan error, 1)
	s.stopForming = func() {}

	s.setHandler(api.NewLimitedHandler(s.baseAPIConfig(), s.unavailable))

	formed := node.Formed()
	if cfg.Cluster != nil {
		formed = nil
	}

	select {
	case <-node.Removed():
		s.serveAPI()
		s.Logger.WarnContext(ctx, "ims started fenced: this node was removed from the cluster; delete its data "+
			"directory to join it again", slog.String("api", apiLn.Addr().String()))

		return nil
	case <-formed:
		if err := s.finish(ctx); err != nil {
			stopReady()
			<-s.readyDone

			_ = apiLn.Close()
			_ = s.records.Close(ctx)

			closeStore()

			s.stopTracing(ctx)

			s.apiServer, s.apiListener = nil, nil

			return err
		}

		s.serveAPI()

		return nil
	default:
	}

	s.serveAPI()

	formCtx, stopForming := context.WithCancel(context.WithoutCancel(ctx))
	s.stopForming = stopForming

	s.Logger.InfoContext(ctx, "ims waiting for the cluster", slog.String("api", apiLn.Addr().String()),
		slog.Int("expected", clusterCfg.BootstrapExpect))

	s.forming.Go(func() {
		select {
		case <-formCtx.Done():
			return
		case <-node.Formed():
		}

		err := s.finish(formCtx)

		switch {
		case err == nil, formCtx.Err() != nil:
		case errors.Is(err, cluster.ErrRemoved):
			s.Logger.WarnContext(formCtx, "this node was removed from the cluster: delete its data directory to join it again")
		default:
			s.Logger.ErrorContext(formCtx, "failed to start after the cluster formed", slog.Any("error", err))

			s.errs <- err
		}
	})

	return nil
}

func (s *Server) baseAPIConfig() api.Config {
	return api.Config{
		Backups:        s.node,
		Cluster:        s.node,
		Frontend:       ui.FS(),
		Ready:          s.readiness.checks,
		Metrics:        s.metrics.registry,
		Requests:       s.metrics.requests,
		Auth:           s.database,
		SecureCookie:   s.apiTLS != nil,
		EncryptionKey:  s.Config.Encryption.Key.Type,
		TracerProvider: s.tracerProvider,
		Now:            time.Now,
		Logger:         s.Logger,
	}
}

func (s *Server) unavailable() (int, string) {
	f := s.node.Formation()

	switch f.State {
	case cluster.FormationRemoved:
		return http.StatusGone, cluster.ErrRemoved.Error()
	case cluster.FormationMember:
		return http.StatusServiceUnavailable, "The node is starting: see /readyz"
	}

	message := "The cluster is forming"
	if f.Expected > 0 {
		message += fmt.Sprintf(": found %d of %d nodes", f.Found, f.Expected)
	}

	if f.Detail != "" {
		message += " (" + f.Detail + ")"
	}

	return http.StatusServiceUnavailable, message
}

func (s *Server) serveAPI() {
	if s.apiTLS != nil {
		go func() { _ = s.apiServer.ServeTLS(s.apiListener, "", "") }()
	} else {
		go func() { _ = s.apiServer.Serve(s.apiListener) }()
	}
}

func (s *Server) finish(ctx context.Context) error {
	cfg, database, node := s.Config, s.database, s.node

	initial, err := database.GetSettings(ctx)
	if err != nil {
		return err
	}

	secrets, err := newSecrets(ctx, database, s.Logger)
	if err != nil {
		return err
	}

	oidcSettings, err := database.GetOIDC(ctx)
	if err != nil {
		return err
	}

	s.metrics.registry.MustRegister(s.sipMessages.Collectors()...)

	live := settings.NewLive(database, initial, func(ctx context.Context, st settings.Settings) error {
		return checkSettings(ctx, cfg, st)
	})

	s.records.CloseOrphans()

	s.settings = live
	s.sipMessages.Apply(live.Get().SIPMessages)
	s.sipFailed = make(chan struct{}, 1)
	s.ases = builtinASs{network: transaction.NewNetwork(), resolver: &as.Resolver{DNS: &sip.Resolver{}}}
	s.peers = &peerDirectory{
		self: node.ID(), database: database, operator: func() settings.Operator { return live.Get().Operator },
		fallback: s.ases.resolver, logger: s.Logger,
		onPeers: s.sipMessages.SetInternal,
	}
	s.peers.refresh(ctx)

	s.guardTrunks(ctx, live)

	if cfg.IBCF != nil {
		if s.trunks, err = trunkmon.Start(trunkmon.Config{
			Settings: runtimeSettings{live},
			Resolve:  ibcf.SystemResolve,
			Sender:   ibcfSender{s},
			Metrics:  s.metrics.trunks,
			Failures: s.TrunkKeepaliveFailures,
			Logger:   s.Logger,
		}); err != nil {
			return err
		}
	}

	if cfg.MCPTT != nil {
		if err := s.startMCPTT(ctx, initial.Operator.HomeDomains()); err != nil {
			s.stopTrunks(ctx)
			return err
		}
	}

	if err := s.startIPSMGW(ctx, initial.Operator); err != nil {
		s.stopMCPTT(ctx)
		s.stopTrunks(ctx)

		return err
	}

	if err := s.startEcho(ctx, initial.Operator.HomeDomains()); err != nil {
		s.stopIPSMGW(ctx)
		s.stopMCPTT(ctx)
		s.stopTrunks(ctx)

		return err
	}

	if err := s.waitForLabel(ctx); err != nil {
		s.stopEcho(ctx)
		s.stopIPSMGW(ctx)
		s.stopMCPTT(ctx)
		s.stopTrunks(ctx)

		return err
	}

	c, err := s.startCore(ctx, initial)
	if err != nil {
		s.stopEcho(ctx)
		s.stopIPSMGW(ctx)
		s.stopMCPTT(ctx)
		s.stopTrunks(ctx)

		return err
	}

	s.core.Store(c)
	s.resubscribeMCPTT(ctx)
	s.resubscribeIPSMGW(ctx)
	s.reprobeTrunks()

	base := context.WithoutCancel(ctx)

	view := coreView{s}
	oidcLive := oidc.NewLive(database, oidcSettings)
	apiCfg := s.baseAPIConfig()
	apiCfg.Settings = live
	apiCfg.Diameter = view
	apiCfg.DiameterLabel = s.Config.Diameter.HostLabel
	apiCfg.SIP = view
	apiCfg.Registrations = view
	apiCfg.Policy = view
	apiCfg.CallRecords = database
	apiCfg.SIPMessages = database
	apiCfg.SIPTrunks = s.trunkStates()
	apiCfg.OIDC = oidcLive
	apiCfg.Encryption = node
	apiCfg.JWTSecret = secrets.jwt
	apiCfg.OIDCCookieKey = secrets.cookieKey
	apiCfg.BcryptCost = s.BcryptCost

	if cfg.MCPTT != nil {
		apiCfg.MCPTT = mcpttView{s}
		apiCfg.MCPTTState = mcpttView{s}
		apiCfg.MCPTTStatus = mcpttView{s}.Status
	}

	followCtx, stop := context.WithCancel(base)
	s.stopFollow, s.followDone = stop, make(chan struct{})

	go s.follow(followCtx)

	captureCtx, stopCapture := context.WithCancel(base)
	s.stopCapture, s.captureDone = stopCapture, make(chan struct{})

	go func() {
		defer close(s.captureDone)

		s.sipMessages.Run(captureCtx)
	}()

	pruneCtx, stopPrune := context.WithCancel(base)
	s.stopPrune, s.pruneDone = stopPrune, make(chan struct{})

	go func() {
		defer close(s.pruneDone)

		callrecords.Prune(pruneCtx, callrecords.PruneConfig{
			Store: database, Retention: func() time.Duration { return live.Get().CallRecords.Retention() },
			EmergencyRetention: func() time.Duration { return live.Get().CallRecords.EmergencyRetention() },
			Interval:           s.PruneInterval, Logger: s.Logger,
			Active: func() bool {
				leading, _ := node.Leader()
				return leading
			},
		})
	}()

	sweepCtx, stopSweep := context.WithCancel(base)
	s.stopSweep, s.sweepDone = stopSweep, make(chan struct{})

	go func() {
		defer close(s.sweepDone)

		if cfg.MCPTT != nil && cfg.Cluster != nil {
			mcpttSweep{
				database: database, node: node, after: cmp.Or(s.MCPTTOrphanAfter, mcpttserver.DefaultSessionInterval), logger: s.Logger,
			}.run(sweepCtx)
		}
	}()

	drainCtx, stopDrain := context.WithCancel(base)
	s.drain = &drainer{node: node, store: database, refusing: &s.refusing, logger: s.Logger, wake: make(chan struct{}, 1)}
	s.stopDrain, s.drainDone = stopDrain, make(chan struct{})

	go func() {
		defer close(s.drainDone)

		s.drain.run(drainCtx)
	}()

	reloads := newReloader(database, secrets, oidcLive, node.KeysChanged(), s.Logger)
	s.stopEvents = s.followEvents(base, s.events, database, reloads)

	s.setHandler(api.NewHandler(apiCfg))

	s.mu.Lock()
	s.running = true
	s.mu.Unlock()

	go s.fenceOnRemoval(base, node)

	v := version.Get()
	attrs := []any{
		slog.String("version", v.Version), slog.String("revision", v.Revision),
		slog.String("api", s.apiListener.Addr().String()), slog.Bool("tls", s.apiTLS != nil),
		slog.String("node", node.ID()), slog.Bool("clustered", node.Clustered()),
	}
	s.Logger.InfoContext(ctx, "ims started", append(attrs, c.attrs()...)...)

	return nil
}

func (s *Server) startCore(ctx context.Context, st settings.Settings) (*core, error) {
	cfg := s.Config

	diameterLns, err := listenDiameter(ctx, cfg.Diameter, st)
	if err != nil {
		return nil, err
	}

	cxh := newCxHandler(s.Logger)
	rxh := newRxHandler(s.Logger)

	node, err := newDiameterNode(cfg.Diameter, st, s.DiameterHandshakeTimeout, cxh, rxh, ipsmgwHandler{s.ipsmgw.Load},
		s.tracerProvider, s.Logger)
	if err != nil {
		closeListeners(diameterLns)
		return nil, fmt.Errorf("start Diameter: %w", err)
	}

	for _, ln := range diameterLns {
		go func() {
			if err := node.Serve(ln); !errors.Is(err, diameter.ErrClosed) && !errors.Is(err, net.ErrClosed) {
				s.Logger.Warn("Diameter listener stopped", slog.String("address", ln.Addr().String()), slog.Any("error", err))
			}
		}()
	}

	rlm := newRealms(st)

	pf, err := newPolicyFunction(ctx, cfg, st, node, rlm, s.metrics, s.tracerProvider, s.Logger)
	if err != nil {
		_ = node.Shutdown(ctx)
		return nil, err
	}

	failed := new(atomic.Bool)

	sipFailed := func(netip.AddrPort, error) {
		failed.Store(true)

		select {
		case s.sipFailed <- struct{}{}:
		default:
		}
	}

	sipServer, err := startSIP(ctx, cfg, st, s.settings.Runtime, s.settings.Changed, s.trunkStates(), s.numbering, s.timers(), node, rlm, cxh, rxh, pf, s.database, s.records,
		s.sipMessages, s.metrics, s.IPsec, s.refusing.Load, sipFailed, s.ases, s.peers, s.tracerProvider, s.Logger)
	if err != nil {
		_ = pf.close(ctx)
		_ = node.Shutdown(ctx)

		return nil, fmt.Errorf("start SIP: %w", err)
	}

	pf.serve(s.Logger)

	s.node.SetSCSCFAddresses(sipServer.bound(roleSCSCF))

	return &core{settings: st, node: node, diameterLns: diameterLns, realms: rlm, policy: pf, sip: sipServer, failed: failed}, nil
}

func (s *Server) numbering() scscf.Numbering {
	n := s.settings.Get().Operator.Numbering

	return scscf.Numbering{
		CountryCode:         n.CountryCode,
		NationalPrefix:      n.NationalPrefix,
		InternationalPrefix: n.InternationalPrefix,
		MinNationalDigits:   n.MinNationalDigits,
	}
}

func (s *Server) follow(ctx context.Context) {
	defer close(s.followDone)

	backoff := minRetry
	number := s.settings.Get().IPSMGW.Number

	var causes []trace.SpanContext

	for {
		changed := s.settings.Changed()

		st, taken := s.settings.Take()
		causes = append(causes, taken...)
		causes = causes[max(0, len(causes)-maxCauses):]

		var retry <-chan time.Time

		if ctx.Err() == nil {
			s.apply(ctx, st, number != st.IPSMGW.Number, causes)
			number = st.IPSMGW.Number

			if s.core.Load() == nil {
				retry = time.After(backoff)
				backoff = min(2*backoff, maxRetry)
			} else {
				backoff = minRetry
				causes = nil
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-retry:
		case <-s.sipFailed:
		}
	}
}

func (s *Server) apply(ctx context.Context, st settings.Settings, numberChanged bool, causes []trace.SpanContext) {
	current := s.coreSettings()
	c := s.core.Load()
	failed := c != nil && c.failed.Load()

	if !numberChanged && !failed && current.SameCore(st) {
		return
	}

	name := "apply settings"
	if failed {
		name = "restart core"
	}

	ctx, span := s.detached.Start(ctx, name, causes...)

	var err error

	defer func() { tracing.End(span, err) }()

	if numberChanged {
		s.ipsmgwNumberChanged(ctx)
	}

	switch {
	case failed:
		err = s.restartCore(ctx, st, "for a failed SIP listener")
	case current.SameCore(st):
	case c != nil && current.SameNode(st):
		err = s.reconfigureNode(ctx, st)
	default:
		err = s.restartCore(ctx, st, "for the new settings")
	}
}

const maxCauses = 32

const (
	minRetry = time.Second
	maxRetry = 30 * time.Second
)

func (s *Server) reconfigureNode(ctx context.Context, st settings.Settings) error {
	c := s.core.Load()

	err := c.node.SetPeers(diameterPeers(st, c.settings))
	if err == nil {
		c.realms.set(st)
		err = c.node.SetPeers(diameterPeers(st))
	}

	if err != nil {
		s.Logger.ErrorContext(ctx, "failed to reconfigure the Diameter peers", slog.Any("error", err))
		return s.restartCore(ctx, st, "for the new settings")
	}

	next := *c
	next.settings = st
	s.core.Store(&next)

	s.Logger.InfoContext(ctx, "reconfigured the Diameter peers", slog.Int("diameter_peers", len(st.Peers)),
		slog.String("cx_realm", st.Realm(settings.ApplicationCx)), slog.String("rx_realm", st.Realm(settings.ApplicationRx)))

	return nil
}

func (s *Server) coreSettings() settings.Settings {
	if c := s.core.Load(); c != nil {
		return c.settings
	}

	return settings.Settings{}
}

func (s *Server) restartCore(ctx context.Context, st settings.Settings, why string) error {
	s.Logger.InfoContext(ctx, "restarting "+why,
		slog.String("home_domain", st.Operator.HomeDomain()), slog.Int("diameter_peers", len(st.Peers)),
		slog.String("policy", string(st.Policy.Interface)))

	renamed := s.mcptt.Load() != nil && s.mcpttHomeDomain != st.Operator.HomeDomain()
	if renamed {
		stopCtx, cancel := context.WithTimeout(ctx, mcpttStopTime)
		s.stopMCPTT(stopCtx)
		cancel()
	}

	renamedIPSMGW := s.ipsmgw.Load() != nil && (s.ipsmgwHomeDomain != st.Operator.HomeDomain() || s.ipsmgwPLMN != st.Operator.PLMN())
	if renamedIPSMGW {
		stopCtx, cancel := context.WithTimeout(ctx, mcpttStopTime)
		s.stopIPSMGW(stopCtx)
		cancel()
	}

	if c := s.core.Swap(nil); c != nil {
		stopCtx, cancel := context.WithTimeout(ctx, ShutdownTimeout)
		c.shutdown(stopCtx, s.Logger)
		cancel()
	}

	s.records.CloseOpen()

	if renamed {
		if err := s.startMCPTT(ctx, st.Operator.HomeDomains()); err != nil {
			s.Logger.ErrorContext(ctx, "failed to restart MCPTT for the new home domain", slog.Any("error", err))
		}
	}

	if renamedIPSMGW {
		if err := s.startIPSMGW(ctx, st.Operator); err != nil {
			s.Logger.ErrorContext(ctx, "failed to restart the IP-SM-GW for the new home domain", slog.Any("error", err))
		}
	}

	c, err := s.startCore(ctx, st)
	if err != nil {
		s.Logger.ErrorContext(ctx, "failed to restart "+why, slog.Any("error", err))
		return err
	}

	s.core.Store(c)
	s.routeMCPTT(st.Operator.HomeDomains())
	s.routeIPSMGW(st.Operator.HomeDomains())
	s.routeEcho(st.Operator.HomeDomains())
	s.resubscribeMCPTT(ctx)
	s.resubscribeIPSMGW(ctx)
	s.reprobeTrunks()
	s.Logger.InfoContext(ctx, "restarted "+why, c.attrs()...)

	return nil
}

func (c *core) attrs() []any {
	sipAttrs := make([]string, 0, len(c.sip.Listeners()))
	for _, l := range c.sip.Listeners() {
		sipAttrs = append(sipAttrs, l.Role+" "+l.Address.String())
	}

	diameterAttrs := make([]string, 0, len(c.diameterLns))
	for _, ln := range c.diameterLns {
		diameterAttrs = append(diameterAttrs, ln.Addr().Network()+" "+ln.Addr().String())
	}

	attrs := []any{
		slog.String("home_domain", c.settings.Operator.HomeDomain()), slog.Any("sip", sipAttrs),
		slog.Any("diameter", diameterAttrs),
	}
	if a := c.policy.address(); a != "" {
		attrs = append(attrs, slog.String("n5_notify", a))
	}

	return attrs
}

func (c *core) shutdown(ctx context.Context, logger *slog.Logger) {
	sipCtx, cancel := before(ctx, diameterDisconnectTime)
	defer cancel()

	if err := c.sip.Close(sipCtx); err != nil {
		logger.WarnContext(ctx, "failed to stop SIP cleanly", slog.Any("error", err))
	}

	if err := c.policy.close(sipCtx); err != nil {
		logger.WarnContext(ctx, "failed to stop the N5 notification server cleanly", slog.Any("error", err))
	}

	if err := c.node.ShutdownWithCause(ctx, diameter.DisconnectCauseRebooting); err != nil {
		logger.WarnContext(ctx, "failed to stop Diameter cleanly", slog.Any("error", err))
	}
}

func (s *Server) APIAddr() net.Addr {
	if s.apiListener == nil {
		return nil
	}

	return s.apiListener.Addr()
}

func (s *Server) Shutdown(ctx context.Context) {
	if s.apiServer == nil {
		return
	}

	s.Logger.InfoContext(ctx, "ims stopping")

	s.draining.Store(true)

	s.stopForming()
	s.forming.Wait()

	s.mu.Lock()
	running := s.running
	s.mu.Unlock()

	if running {
		if err := s.node.HandOver(); err != nil {
			s.Logger.WarnContext(ctx, "failed to hand the leadership over", slog.Any("error", err))
		}
	}

	if err := s.apiServer.Shutdown(ctx); err != nil {
		s.Logger.WarnContext(ctx, "failed to stop the API cleanly", slog.Any("error", err))
	}

	if running {
		s.stopRunning(ctx)
	}

	recordsCtx, cancel := before(ctx, tracesFlushTime)
	if err := s.records.Close(recordsCtx); err != nil {
		s.Logger.WarnContext(ctx, "failed to save the call records", slog.Any("error", err))
	}

	cancel()

	s.stopReady()
	<-s.readyDone

	if err := errors.Join(s.node.Close(), s.database.Close()); err != nil {
		s.Logger.WarnContext(ctx, "failed to close the database", slog.Any("error", err))
	}

	s.stopTracing(ctx)
}

func (s *Server) stopRunning(ctx context.Context) {
	s.stopEvents()

	s.stopDrain()
	<-s.drainDone

	s.stopFollow()
	<-s.followDone

	s.stopTrunks(ctx)

	leaving := s.leaving(ctx)

	mcpttCtx, cancel := before(ctx, ShutdownTimeout-mcpttStopTime)
	s.stopMCPTT(mcpttCtx)
	s.stopIPSMGWAs(mcpttCtx, leaving)
	s.stopEcho(mcpttCtx)
	cancel()

	if c := s.core.Swap(nil); c != nil {
		coreCtx, cancel := before(ctx, recordsFlushTime+tracesFlushTime)
		c.shutdown(coreCtx, s.Logger)
		cancel()
	}

	s.stopPrune()
	<-s.pruneDone

	s.stopCapture()
	<-s.captureDone

	s.stopSweep()
	<-s.sweepDone
}

func (s *Server) stopTrunks(ctx context.Context) {
	if s.trunks == nil {
		return
	}

	if err := s.trunks.Shutdown(ctx); err != nil {
		s.Logger.WarnContext(ctx, "failed to stop the SIP trunk monitor cleanly", slog.Any("error", err))
	}
}

func (s *Server) startTracing(ctx context.Context) error {
	s.shutdownTracing = func(context.Context) error { return nil }

	switch {
	case s.TracerProvider != nil:
		s.tracerProvider = s.TracerProvider
		return nil
	case !s.Config.Telemetry.Enabled:
		return nil
	}

	tp, err := tracing.NewProvider(ctx, s.Config.Telemetry.OTLPEndpoint, version.Get().Version, s.Logger)
	if err != nil {
		return fmt.Errorf("start tracing: %w", err)
	}

	s.tracerProvider, s.shutdownTracing = tp, tp.Shutdown

	return nil
}

func (s *Server) stopTracing(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tracesFlushTime)
	defer cancel()

	if err := s.shutdownTracing(ctx); err != nil {
		s.Logger.WarnContext(ctx, "failed to export the last spans", slog.Any("error", err))
	}
}

func before(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return context.WithCancel(ctx)
	}

	return context.WithDeadline(ctx, deadline.Add(-d))
}

func (s *Server) timers() timers {
	return timers{
		minExpires:       s.MinExpires,
		reauthInterval:   s.ReauthInterval,
		reauthExpires:    s.ReauthExpires,
		noAnswer:         s.NoAnswerTimeout,
		mediaLossTimeout: s.MediaLossTimeout,
		groupNoAnswer:    s.GroupNoAnswer,
		asTimeout:        s.ASTimeout,
		trunkMedia:       cmp.Or(s.TrunkMediaTimeout, trunkMediaTimeout),
	}
}

type coreView struct {
	s *Server
}

func (v coreView) Identity() diameter.Identity {
	if c := v.s.core.Load(); c != nil {
		return c.node.Identity()
	}

	return diameter.Identity{}
}

func (v coreView) Peers() []diameter.PeerStatus {
	if c := v.s.core.Load(); c != nil {
		return c.node.Peers()
	}

	return nil
}

func (v coreView) Listeners() []api.SIPEndpoint {
	if c := v.s.core.Load(); c != nil {
		return c.sip.Listeners()
	}

	return nil
}

func (v coreView) Reauthenticate(ctx context.Context, impi string) error {
	if c := v.s.core.Load(); c != nil {
		return c.sip.Reauthenticate(ctx, impi)
	}

	return api.ErrUnavailable
}

func (v coreView) PolicyStatus() api.PolicyStatus {
	if c := v.s.core.Load(); c != nil {
		return c.policy.PolicyStatus()
	}

	return api.PolicyStatus{}
}

func apiTLS(c *config.APITLS) (*tls.Config, error) {
	if c == nil {
		return nil, nil //nolint:nilnil
	}

	cert, err := tls.LoadX509KeyPair(c.Cert, c.Key)
	if err != nil {
		return nil, fmt.Errorf("load the API certificate: %w", err)
	}

	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}, nil
}

func (s *Server) sipMessageSettings() settings.SIPMessages {
	if s.settings == nil {
		return settings.DefaultSIPMessages()
	}

	return s.settings.Get().SIPMessages
}

func (s *Server) trunkOf(f sip.Flow) string {
	c := s.core.Load()
	if c == nil || c.sip == nil || c.sip.ibcf == nil {
		return ""
	}

	return c.sip.ibcf.TrunkID(f)
}
