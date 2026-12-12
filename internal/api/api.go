package api

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/cluster"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/oidc"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/internal/tracing"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

type Config struct {
	Settings       Settings
	Diameter       Diameter
	DiameterLabel  string
	SIPTrunks      settings.TrunkStates
	SIP            SIP
	Registrations  Registrations
	Policy         Policy
	CallRecords    CallRecords
	SIPMessages    SIPMessages
	Backups        Backups
	Frontend       fs.FS
	Ready          func(ctx context.Context, withCluster bool) []cluster.Check
	Metrics        prometheus.Gatherer
	Requests       *RequestMetrics
	MCPTT          MCPTTSettings
	MCPTTState     MCPTTState
	MCPTTStatus    func() MCPTTStatus
	Auth           AuthStore
	OIDC           OIDC
	Cluster        Cluster
	Encryption     Encryption
	EncryptionKey  string
	JWTSecret      func() []byte
	OIDCCookieKey  func() []byte
	SecureCookie   bool
	BcryptCost     int
	TracerProvider trace.TracerProvider
	Now            func() time.Time
	Logger         *slog.Logger
}

type Settings interface {
	Get() settings.Settings
	Usable(trunkID string) bool
	UpdateOperator(ctx context.Context, o settings.Operator) error
	CreatePeer(ctx context.Context, p settings.Peer) (settings.Peer, error)
	UpdatePeer(ctx context.Context, p settings.Peer) error
	DeletePeer(ctx context.Context, id string) error
	UpdateRoute(ctx context.Context, r settings.Route) error
	UpdatePolicy(ctx context.Context, p settings.Policy) error
	UpdateCallRecords(ctx context.Context, c settings.CallRecords) error
	UpdateSIPMessages(ctx context.Context, m settings.SIPMessages) error
	UpdateIPSMGW(ctx context.Context, g settings.IPSMGW) error
	CreateSMSRoute(ctx context.Context, r settings.SMSRoute) (settings.SMSRoute, error)
	UpdateSMSRoute(ctx context.Context, r settings.SMSRoute) error
	DeleteSMSRoute(ctx context.Context, id string) error
	CreateTrunk(ctx context.Context, t settings.Trunk) (settings.Trunk, error)
	UpdateTrunk(ctx context.Context, t settings.Trunk) error
	DeleteTrunk(ctx context.Context, id string) error
	CreateSIPRoute(ctx context.Context, r settings.SIPRoute) (settings.SIPRoute, error)
	UpdateSIPRoute(ctx context.Context, r settings.SIPRoute) error
	DeleteSIPRoute(ctx context.Context, id string) error
	UpdateEmergency(ctx context.Context, e settings.Emergency) error
	CreateEmergencyRoute(ctx context.Context, r settings.EmergencyRoute) (settings.EmergencyRoute, error)
	UpdateEmergencyRoute(ctx context.Context, r settings.EmergencyRoute) error
	DeleteEmergencyRoute(ctx context.Context, id string) error
	CreateCellLocation(ctx context.Context, l settings.CellLocation) (settings.CellLocation, error)
	UpdateCellLocation(ctx context.Context, l settings.CellLocation) (settings.CellLocation, error)
	DeleteCellLocation(ctx context.Context, id string) error
}

func NewHandler(cfg Config) http.Handler {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	a := newAuth(cfg)
	mux := http.NewServeMux()

	for _, rt := range routes(cfg, a) {
		h := rt.handler
		if rt.perm != public {
			h = a.authenticate(a.authorize(rt.perm, h))
		}

		mux.Handle(rt.pattern, cfg.Requests.instrument(rt.pattern, h))
	}

	if cfg.Frontend != nil {
		mux.Handle("GET /", Frontend(cfg.Frontend))
	}

	return traced(cfg, securityHeaders(cfg, http.NewCrossOriginProtection().Handler(mux)))
}

func NewLimitedHandler(cfg Config, unavailable func() (int, string)) http.Handler {
	mux := http.NewServeMux()

	for _, rt := range []route{
		{"GET /api/v1/livez", public, Livez()},
		{"GET /api/v1/readyz", public, Readyz(cfg)},
		{"GET /api/v1/status", public, GetStatus(cfg)},
		{"GET /api/v1/metrics", public, GetMetrics(cfg)},
		{"GET /api/v1/openapi.yaml", public, OpenAPISpec()},
	} {
		mux.Handle(rt.pattern, cfg.Requests.instrument(rt.pattern, rt.handler))
	}

	frontend := http.NotFoundHandler()
	if cfg.Frontend != nil {
		frontend = Frontend(cfg.Frontend)
	}

	return securityHeaders(cfg, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}

		if strings.HasPrefix(r.URL.Path, "/api/") {
			status, message := unavailable()
			writeError(r.Context(), w, status, message, nil, cfg.Logger)

			return
		}

		frontend.ServeHTTP(w, r)
	}))
}

var untraced = map[string]bool{"/api/v1/livez": true, "/api/v1/readyz": true, "/api/v1/metrics": true}

func traced(cfg Config, next http.Handler) http.Handler {
	if cfg.TracerProvider == nil {
		return next
	}

	route := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)

		if i := strings.IndexByte(r.Pattern, '/'); i >= 0 {
			trace.SpanFromContext(r.Context()).SetAttributes(semconv.HTTPRoute(r.Pattern[i:]))
		}
	})

	return otelhttp.NewHandler(route, "",
		otelhttp.WithTracerProvider(cfg.TracerProvider),
		otelhttp.WithPropagators(tracing.Propagator),
		otelhttp.WithPublicEndpointFn(func(*http.Request) bool { return true }),
		otelhttp.WithFilter(func(r *http.Request) bool {
			return strings.HasPrefix(r.URL.Path, "/api/") && !untraced[r.URL.Path] && !strings.HasPrefix(r.URL.Path, "/api/v1/pprof/")
		}),
	)
}

func securityHeaders(cfg Config, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")

		if cfg.SecureCookie {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}

		next.ServeHTTP(w, r)
	})
}

type route struct {
	pattern string
	perm    Permission
	handler http.Handler
}

func routes(cfg Config, a *auth) []route {
	return []route{
		{"GET /api/v1/livez", public, Livez()},
		{"GET /api/v1/readyz", public, Readyz(cfg)},
		{"GET /api/v1/status", public, GetStatus(cfg)},
		{"GET /api/v1/openapi.yaml", public, OpenAPISpec()},
		{"GET /api/v1/metrics", public, GetMetrics(cfg)},
		{"POST /api/v1/init", public, Initialize(a)},
		{"POST /api/v1/auth/login", public, Login(a)},
		{"POST /api/v1/auth/refresh", public, Refresh(a)},
		{"POST /api/v1/auth/logout", public, Logout(a)},
		{"GET /api/v1/auth/oidc", public, GetOIDCLogin(cfg)},
		{"GET /api/v1/auth/oidc/login", public, StartOIDCLogin(a)},
		{"GET " + oidc.CallbackPath, public, OIDCCallback(a)},

		{"GET /api/v1/cluster", PermReadCluster, GetCluster(cfg)},
		{"GET /api/v1/cluster/health", PermReadCluster, GetClusterHealth(cfg)},
		{"POST /api/v1/cluster/tokens", PermManageCluster, a.needsLogin(CreateJoinToken(a))},
		{"POST /api/v1/cluster/join", public, JoinCluster(a)},
		{"PUT /api/v1/cluster/members/{node_id}", PermManageCluster, a.needsLogin(UpdateMember(a))},
		{"DELETE /api/v1/cluster/members/{node_id}", PermManageCluster, a.needsLogin(RemoveMember(a))},
		{"POST /api/v1/cluster/members/{node_id}/drain", PermManageCluster, a.needsLogin(DrainMember(a, db.DrainDraining))},
		{"POST /api/v1/cluster/members/{node_id}/resume", PermManageCluster, a.needsLogin(DrainMember(a, db.DrainActive))},
		{"POST /api/v1/encryption/rotate", PermManageEncryption, a.needsLogin(RotateEncryptionKeys(a))},
		{"POST /api/v1/restore", PermBackup, a.needsLogin(Restore(a))},

		{"GET /api/v1/operator", PermReadOperator, GetOperator(cfg)},
		{"PUT /api/v1/operator", PermUpdateOperator, UpdateOperator(cfg)},
		{"GET /api/v1/diameter", PermReadDiameter, GetDiameterStatus(cfg)},
		{"GET /api/v1/diameter/peers", PermReadDiameter, ListDiameterPeers(cfg)},
		{"POST /api/v1/diameter/peers", PermUpdateDiameter, CreateDiameterPeer(cfg)},
		{"GET /api/v1/diameter/peers/{id}", PermReadDiameter, GetDiameterPeer(cfg)},
		{"PUT /api/v1/diameter/peers/{id}", PermUpdateDiameter, UpdateDiameterPeer(cfg)},
		{"DELETE /api/v1/diameter/peers/{id}", PermUpdateDiameter, DeleteDiameterPeer(cfg)},
		{"GET /api/v1/diameter/routes", PermReadDiameter, ListDiameterRoutes(cfg)},
		{"GET /api/v1/diameter/routes/{application}", PermReadDiameter, GetDiameterRoute(cfg)},
		{"PUT /api/v1/diameter/routes/{application}", PermUpdateDiameter, UpdateDiameterRoute(cfg)},
		{"GET /api/v1/policy", PermReadPolicy, GetPolicy(cfg)},
		{"PUT /api/v1/policy", PermUpdatePolicy, UpdatePolicy(cfg)},
		{"GET /api/v1/sip", PermReadSIP, GetSIPStatus(cfg)},
		{"GET /api/v1/sip-trunks", PermReadSIPTrunks, ListSIPTrunks(cfg)},
		{"POST /api/v1/sip-trunks", PermUpdateSIPTrunks, CreateSIPTrunk(cfg)},
		{"GET /api/v1/sip-trunks/{id}", PermReadSIPTrunks, GetSIPTrunk(cfg)},
		{"PUT /api/v1/sip-trunks/{id}", PermUpdateSIPTrunks, UpdateSIPTrunk(cfg)},
		{"DELETE /api/v1/sip-trunks/{id}", PermUpdateSIPTrunks, DeleteSIPTrunk(cfg)},
		{"GET /api/v1/sip-routes", PermReadSIPTrunks, ListSIPRoutes(cfg)},
		{"POST /api/v1/sip-routes", PermUpdateSIPTrunks, CreateSIPRoute(cfg)},
		{"GET /api/v1/sip-routes/{id}", PermReadSIPTrunks, GetSIPRoute(cfg)},
		{"PUT /api/v1/sip-routes/{id}", PermUpdateSIPTrunks, UpdateSIPRoute(cfg)},
		{"DELETE /api/v1/sip-routes/{id}", PermUpdateSIPTrunks, DeleteSIPRoute(cfg)},
		{"GET /api/v1/registrations", PermReadRegistrations, ListRegistrations(cfg)},
		{"POST /api/v1/registrations/{impi}/reauthenticate", PermReauthenticate, PostReauthentication(cfg)},
		{"GET /api/v1/mcptt", PermReadMCPTT, mcpttOnly(cfg, GetMCPTTStatus)},
		{"GET /api/v1/mcptt/service-configuration", PermReadMCPTT, mcpttOnly(cfg, GetMCPTTServiceConfiguration)},
		{"PUT /api/v1/mcptt/service-configuration", PermUpdateMCPTT, mcpttOnly(cfg, UpdateMCPTTServiceConfiguration)},
		{"GET /api/v1/mcptt/sign-in", PermReadMCPTT, mcpttOnly(cfg, GetMCPTTSignIn)},
		{"PUT /api/v1/mcptt/sign-in", PermUpdateMCPTTSignIn, mcpttOnly(cfg, UpdateMCPTTSignIn(a))},
		{"GET /api/v1/mcptt/users", PermReadMCPTT, mcpttOnly(cfg, ListMCPTTUsers)},
		{"POST /api/v1/mcptt/users", PermUpdateMCPTT, mcpttOnly(cfg, CreateMCPTTUser)},
		{"GET /api/v1/mcptt/users/{mcptt_id}", PermReadMCPTT, mcpttOnly(cfg, GetMCPTTUser)},
		{"PUT /api/v1/mcptt/users/{mcptt_id}", PermUpdateMCPTT, mcpttOnly(cfg, UpdateMCPTTUser)},
		{"DELETE /api/v1/mcptt/users/{mcptt_id}", PermUpdateMCPTT, mcpttOnly(cfg, DeleteMCPTTUser)},
		{"GET /api/v1/mcptt/groups", PermReadMCPTT, mcpttOnly(cfg, ListMCPTTGroups)},
		{"POST /api/v1/mcptt/groups", PermUpdateMCPTT, mcpttOnly(cfg, CreateMCPTTGroup)},
		{"GET /api/v1/mcptt/groups/{group_id}", PermReadMCPTT, mcpttOnly(cfg, GetMCPTTGroup)},
		{"PUT /api/v1/mcptt/groups/{group_id}", PermUpdateMCPTT, mcpttOnly(cfg, UpdateMCPTTGroup)},
		{"DELETE /api/v1/mcptt/groups/{group_id}", PermUpdateMCPTT, mcpttOnly(cfg, DeleteMCPTTGroup)},
		{"PUT /api/v1/mcptt/groups/{group_id}/members/{mcptt_id}", PermUpdateMCPTT, mcpttOnly(cfg, PutMCPTTMember)},
		{"DELETE /api/v1/mcptt/groups/{group_id}/members/{mcptt_id}", PermUpdateMCPTT, mcpttOnly(cfg, DeleteMCPTTMember)},
		{"GET /api/v1/mcptt/registrations", PermReadMCPTT, mcpttOnly(cfg, ListMCPTTRegistrations)},
		{"GET /api/v1/mcptt/unauthorised-registrations", PermReadMCPTT, mcpttOnly(cfg, ListMCPTTUnauthorisedRegistrations)},
		{"GET /api/v1/mcptt/affiliations", PermReadMCPTT, mcpttOnly(cfg, ListMCPTTAffiliations)},
		{"GET /api/v1/mcptt/calls", PermReadMCPTT, mcpttOnly(cfg, ListMCPTTCalls)},
		{"GET /api/v1/mcptt/calls/{call_id}", PermReadMCPTT, mcpttOnly(cfg, GetMCPTTCall)},
		{"GET /api/v1/call-records", PermReadCallRecords, ListCallRecords(cfg)},
		{"GET /api/v1/call-records/counts", PermReadCallRecords, CountCallRecords(cfg)},
		{"GET /api/v1/call-records/retention", PermReadCallRecordRetention, GetCallRecordRetention(cfg)},
		{"PUT /api/v1/call-records/retention", PermUpdateCallRecordRetention, UpdateCallRecordRetention(cfg)},
		{"GET /api/v1/call-records/{id}", PermReadCallRecords, GetCallRecord(cfg)},
		{"GET /api/v1/sip-messages", PermReadSIPMessages, ListSIPMessages(a)},
		{"DELETE /api/v1/sip-messages", PermClearSIPMessages, ClearSIPMessages(a)},
		{"GET /api/v1/sip-messages/settings", PermReadSIPMessageSettings, GetSIPMessageSettings(cfg)},
		{"PUT /api/v1/sip-messages/settings", PermUpdateSIPMessageSettings, UpdateSIPMessageSettings(a)},
		{"GET /api/v1/sip-messages/{id}", PermReadSIPMessages, GetSIPMessage(a)},
		{"GET /api/v1/ip-sm-gw", PermReadIPSMGW, GetIPSMGW(cfg)},
		{"PUT /api/v1/ip-sm-gw", PermUpdateIPSMGW, UpdateIPSMGW(cfg)},
		{"GET /api/v1/ip-sm-gw/routes", PermReadIPSMGW, ListSMSRoutes(cfg)},
		{"POST /api/v1/ip-sm-gw/routes", PermUpdateIPSMGW, CreateSMSRoute(cfg)},
		{"GET /api/v1/ip-sm-gw/routes/{id}", PermReadIPSMGW, GetSMSRoute(cfg)},
		{"PUT /api/v1/ip-sm-gw/routes/{id}", PermUpdateIPSMGW, UpdateSMSRoute(cfg)},
		{"DELETE /api/v1/ip-sm-gw/routes/{id}", PermUpdateIPSMGW, DeleteSMSRoute(cfg)},
		{"GET /api/v1/emergency", PermReadEmergency, GetEmergency(cfg)},
		{"PUT /api/v1/emergency", PermUpdateEmergency, UpdateEmergency(cfg)},
		{"GET /api/v1/emergency-routes", PermReadEmergency, ListEmergencyRoutes(cfg)},
		{"POST /api/v1/emergency-routes", PermUpdateEmergency, CreateEmergencyRoute(cfg)},
		{"GET /api/v1/emergency-routes/{id}", PermReadEmergency, GetEmergencyRoute(cfg)},
		{"PUT /api/v1/emergency-routes/{id}", PermUpdateEmergency, UpdateEmergencyRoute(cfg)},
		{"DELETE /api/v1/emergency-routes/{id}", PermUpdateEmergency, DeleteEmergencyRoute(cfg)},
		{"GET /api/v1/cell-locations", PermReadEmergency, ListCellLocations(cfg)},
		{"POST /api/v1/cell-locations", PermUpdateEmergency, CreateCellLocation(cfg)},
		{"GET /api/v1/cell-locations/{id}", PermReadEmergency, GetCellLocation(cfg)},
		{"PUT /api/v1/cell-locations/{id}", PermUpdateEmergency, UpdateCellLocation(cfg)},
		{"DELETE /api/v1/cell-locations/{id}", PermUpdateEmergency, DeleteCellLocation(cfg)},
		{"GET /api/v1/backup", PermBackup, Backup(a)},
		{"GET /api/v1/oidc", PermReadOIDC, GetOIDC(cfg)},
		{"PUT /api/v1/oidc", PermUpdateOIDC, a.needsLogin(UpdateOIDC(a))},

		{"GET /api/v1/users/me", PermSelf, GetMyUser(a)},
		{"PUT /api/v1/users/me/password", PermSelf, a.needsLogin(UpdateMyPassword(a))},
		{"GET /api/v1/users/me/api-tokens", PermSelf, ListAPITokens(a, myself(cfg))},
		{"POST /api/v1/users/me/api-tokens", PermSelf, a.needsLogin(CreateAPIToken(a, myself(cfg)))},
		{"DELETE /api/v1/users/me/api-tokens/{id}", PermSelf, DeleteAPIToken(a, myself(cfg))},

		{"GET /api/v1/users", PermManageUsers, a.needsLogin(ListUsers(a))},
		{"POST /api/v1/users", PermManageUsers, a.needsLogin(CreateUser(a))},
		{"GET /api/v1/users/{email}", PermManageUsers, a.needsLogin(GetUser(a))},
		{"PUT /api/v1/users/{email}", PermManageUsers, a.needsLogin(UpdateUser(a))},
		{"DELETE /api/v1/users/{email}", PermManageUsers, a.needsLogin(DeleteUser(a))},
		{"PUT /api/v1/users/{email}/password", PermManageUsers, a.needsLogin(UpdateUserPassword(a))},
		{"DELETE /api/v1/users/{email}/password", PermManageUsers, a.needsLogin(DeleteUserPassword(a))},
		{"DELETE /api/v1/users/{email}/oidc", PermManageUsers, a.needsLogin(DeleteUserOIDCLink(a))},
		{"GET /api/v1/users/{email}/api-tokens", PermManageUsers, a.needsLogin(ListAPITokens(a, userOfPath(cfg)))},
		{"POST /api/v1/users/{email}/api-tokens", PermManageUsers, a.needsLogin(CreateAPIToken(a, userOfPath(cfg)))},
		{"DELETE /api/v1/users/{email}/api-tokens/{id}", PermManageUsers, a.needsLogin(DeleteAPIToken(a, userOfPath(cfg)))},

		{"GET /api/v1/pprof/{$}", PermReadProfiles, http.HandlerFunc(pprof.Index)},
		{"GET /api/v1/pprof/allocs", PermReadProfiles, pprof.Handler("allocs")},
		{"GET /api/v1/pprof/goroutine", PermReadProfiles, pprof.Handler("goroutine")},
		{"GET /api/v1/pprof/goroutineleak", PermReadProfiles, pprof.Handler("goroutineleak")},
		{"GET /api/v1/pprof/heap", PermReadProfiles, pprof.Handler("heap")},
		{"GET /api/v1/pprof/threadcreate", PermReadProfiles, pprof.Handler("threadcreate")},
		{"GET /api/v1/pprof/cmdline", PermReadProfiles, http.HandlerFunc(pprof.Cmdline)},
		{"GET /api/v1/pprof/profile", PermReadProfiles, http.HandlerFunc(pprof.Profile)},
		{"GET /api/v1/pprof/symbol", PermReadProfiles, http.HandlerFunc(pprof.Symbol)},
		{"POST /api/v1/pprof/symbol", PermReadProfiles, http.HandlerFunc(pprof.Symbol)},
		{"GET /api/v1/pprof/trace", PermReadProfiles, http.HandlerFunc(pprof.Trace)},
	}
}
