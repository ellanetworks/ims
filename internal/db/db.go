package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ellanetworks/ims/internal/encryption"
	"github.com/mattn/go-sqlite3"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

var (
	ErrNotFound          = errors.New("not found")
	ErrLastPasswordAdmin = errors.New("the last admin with a password")
	ErrTooManyUsers      = errors.New("too many users")
	ErrNoPassword        = errors.New("the user has no password")
	ErrPreRelease        = errors.New("the database was created by Ella IMS before v0.1.0, which this version " +
		"cannot open: reinstall with a new data directory (see Upgrade)")
)

type DB struct {
	writer      *sql.DB
	readers     atomic.Pointer[sql.DB]
	local       *sql.DB
	localRead   *sql.DB
	sipMessages *sipMessageStore
	checkpoints *checkpointer
	path        string
	localPath   string
	metrics     metrics
	tracer      trace.Tracer
	proposer    atomic.Pointer[proposerRef]
	applyMu     sync.Mutex
	applied     atomic.Uint64
	appliedMu   sync.Mutex
	appliedCh   chan struct{}
	leaderTime  atomic.Int64
	schema      atomic.Int64
	subsMu      sync.Mutex
	subscribers []func(Events)
	keys        *encryption.Keys
}

const (
	tracerName          = "github.com/ellanetworks/ims/internal/db"
	baselineSchema      = 1
	echoSchema          = 2
	readConns           = 8
	localReadConns      = 4
	localFile           = "node.db"
	retiredReadersGrace = 30 * time.Second
)

var migrations = []string{
	`CREATE TABLE call_records (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		icid TEXT NOT NULL UNIQUE,
		session_id TEXT NOT NULL,
		calling_party TEXT,
		caller_impi TEXT,
		requested_party TEXT NOT NULL,
		called_party TEXT,
		callee_impi TEXT,
		requested_at INTEGER NOT NULL,
		delivery_start_at INTEGER,
		delivery_end_at INTEGER,
		sip_status INTEGER CHECK (sip_status BETWEEN 200 AND 699),
		outcome TEXT CHECK (outcome IN ('answered', 'cancelled', 'busy', 'rejected', 'no_answer', 'unavailable',
			'failed')),
		ended_by TEXT CHECK (ended_by IN ('caller', 'callee', 'network')),
		alerted INTEGER NOT NULL CHECK (alerted IN (0, 1)),
		media TEXT,
		incomplete INTEGER NOT NULL CHECK (incomplete IN (0, 1)),
		in_trunk_id TEXT,
		in_trunk_name TEXT,
		out_trunk_id TEXT,
		out_trunk_name TEXT,
		node_id TEXT NOT NULL,
		codecs TEXT,
		service_urn TEXT,
		cell TEXT,
		emergency_route TEXT,
		location_method TEXT,
		location_uncertainty_m REAL CHECK (location_uncertainty_m > 0),
		CHECK ((in_trunk_id IS NULL) = (in_trunk_name IS NULL)),
		CHECK ((out_trunk_id IS NULL) = (out_trunk_name IS NULL)),
		CHECK ((sip_status IS NULL) = (outcome IS NULL)),
		CHECK ((sip_status IS NULL) = (delivery_start_at IS NULL)),
		CHECK ((outcome = 'answered') = (sip_status BETWEEN 200 AND 299)),
		CHECK (ended_by IS NULL OR sip_status IS NOT NULL),
		CHECK (incomplete = 0 OR ended_by IS NULL),
		CHECK ((delivery_end_at IS NOT NULL) = (outcome = 'answered' AND ended_by IS NOT NULL))
	);
	CREATE INDEX call_records_requested_at ON call_records (requested_at, id);
	CREATE INDEX call_records_outcome ON call_records (outcome);
	CREATE INDEX call_records_session ON call_records (session_id, caller_impi);
	CREATE INDEX call_records_open ON call_records (node_id, id) WHERE ended_by IS NULL AND incomplete = 0;
	CREATE INDEX call_records_emergency ON call_records (requested_at, id) WHERE service_urn IS NOT NULL;
	CREATE TABLE operator (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		mcc TEXT NOT NULL,
		mnc TEXT NOT NULL,
		country_code TEXT NOT NULL,
		national_prefix TEXT NOT NULL,
		international_prefix TEXT NOT NULL,
		min_national_digits INTEGER NOT NULL CHECK (min_national_digits BETWEEN 0 AND 15),
		domain TEXT NOT NULL DEFAULT '' CHECK (domain = lower(domain))
	);
	INSERT INTO operator VALUES (1, '001', '01', '1', '1', '011', 7, '');
	CREATE TABLE diameter_peers (
		id TEXT PRIMARY KEY,
		host TEXT NOT NULL COLLATE NOCASE,
		address TEXT NOT NULL,
		port INTEGER NOT NULL,
		transport TEXT NOT NULL,
		applications TEXT NOT NULL,
		priority INTEGER NOT NULL CHECK (priority BETWEEN 0 AND 65535)
	);
	CREATE UNIQUE INDEX diameter_peers_host ON diameter_peers (host) WHERE host != '';
	CREATE TABLE diameter_routes (
		application TEXT PRIMARY KEY CHECK (application IN ('cx', 'rx', 'sh', 's6c')),
		realm TEXT NOT NULL
	);
	INSERT INTO diameter_routes VALUES ('cx', ''), ('rx', ''), ('sh', ''), ('s6c', '');
	CREATE TABLE policy (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		interface TEXT NOT NULL,
		pcf_uri TEXT NOT NULL
	);
	INSERT INTO policy VALUES (1, 'rx', '');
	CREATE TABLE call_record_settings (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		retention_days INTEGER NOT NULL,
		emergency_retention_days INTEGER NOT NULL DEFAULT 731
	);
	INSERT INTO call_record_settings VALUES (1, 90, 731);
	CREATE TABLE sip_trunks (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE COLLATE NOCASE,
		domain TEXT NOT NULL,
		trusted INTEGER NOT NULL CHECK (trusted IN (0, 1)),
		keepalive_interval_s INTEGER NOT NULL CHECK (keepalive_interval_s = 0 OR keepalive_interval_s BETWEEN 5 AND 3600),
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
		tls_required INTEGER NOT NULL CHECK (tls_required IN (0, 1)),
		emergency INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1))
	);
	CREATE TABLE sip_trunk_addresses (
		trunk_id TEXT NOT NULL REFERENCES sip_trunks (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		host TEXT NOT NULL,
		port INTEGER CHECK (port BETWEEN 1 AND 65535),
		transport TEXT CHECK (transport IN ('udp', 'tcp', 'tls')),
		PRIMARY KEY (trunk_id, position)
	) WITHOUT ROWID;
	CREATE TABLE sip_trunk_inbound_cidrs (
		trunk_id TEXT NOT NULL REFERENCES sip_trunks (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		cidr TEXT NOT NULL UNIQUE,
		PRIMARY KEY (trunk_id, position)
	) WITHOUT ROWID;
	CREATE TABLE sip_trunk_tls_ca_certificates (
		trunk_id TEXT NOT NULL REFERENCES sip_trunks (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		der BLOB NOT NULL CHECK (length(der) BETWEEN 1 AND 16384),
		PRIMARY KEY (trunk_id, position)
	) WITHOUT ROWID;
	CREATE TABLE sip_trunk_tls_pins (
		trunk_id TEXT NOT NULL REFERENCES sip_trunks (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		sha256 BLOB NOT NULL CHECK (length(sha256) = 32),
		PRIMARY KEY (trunk_id, position),
		UNIQUE (trunk_id, sha256)
	) WITHOUT ROWID;
	CREATE TABLE sip_trunk_tls_identities (
		trunk_id TEXT NOT NULL REFERENCES sip_trunks (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		identity TEXT NOT NULL,
		PRIMARY KEY (trunk_id, position)
	) WITHOUT ROWID;
	CREATE TABLE sip_routes (
		id TEXT PRIMARY KEY,
		prefix TEXT NOT NULL UNIQUE
	);
	CREATE TABLE sip_route_trunks (
		route_id TEXT NOT NULL REFERENCES sip_routes (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		trunk_id TEXT NOT NULL REFERENCES sip_trunks (id),
		PRIMARY KEY (route_id, position),
		UNIQUE (route_id, trunk_id)
	) WITHOUT ROWID;
	CREATE INDEX sip_route_trunks_trunk ON sip_route_trunks (trunk_id);
	-- The MCPTT application server (mcptt_*.go). Its settings, but its PSIs, which are of the home domain, and but what
	-- the server fixes to the defaults of the MCPTT settings package (the floor control timers but T2, a user's N2 and
	-- N6, a group's call rules and encodings, a member's priority and acknowledgement): an optional element absent
	-- from them is NULL, so that a later release's defaults apply; the domain of the organisation empty, the home
	-- domain's. A duration is in
	-- nanoseconds, of a column named _ns. Members and implicit affiliations reference rows by id: a user deleted
	-- leaves its groups, and an implicit affiliation is of a member of the group, which goes with its membership. key is the identity as the MCPTT settings
	-- package's Key has it, by which a user or group is found.
	CREATE TABLE mcptt_service_configuration (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		domain TEXT NOT NULL,
		time_limit_ns INTEGER
	);
	INSERT INTO mcptt_service_configuration VALUES (1, '', NULL);
	CREATE TABLE mcptt_users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		mcptt_id TEXT NOT NULL,
		key TEXT NOT NULL UNIQUE,
		alias TEXT NOT NULL
	);
	CREATE TABLE mcptt_user_impus (
		user_id INTEGER NOT NULL REFERENCES mcptt_users (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		impu TEXT NOT NULL,
		PRIMARY KEY (user_id, position)
	);
	CREATE TABLE mcptt_groups (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		uri TEXT NOT NULL,
		key TEXT NOT NULL UNIQUE,
		display_name TEXT NOT NULL,
		t4_ns INTEGER,
		tng3_ns INTEGER NOT NULL,
		release_on_initiator_leave INTEGER NOT NULL CHECK (release_on_initiator_leave IN (0, 1))
	);
	CREATE TABLE mcptt_group_members (
		group_id INTEGER NOT NULL REFERENCES mcptt_groups (id) ON DELETE CASCADE,
		user_id INTEGER NOT NULL REFERENCES mcptt_users (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		recvonly INTEGER NOT NULL CHECK (recvonly IN (0, 1)),
		PRIMARY KEY (group_id, user_id)
	);
	CREATE INDEX mcptt_group_members_user_id ON mcptt_group_members (user_id);
	CREATE TABLE mcptt_user_implicit_affiliations (
		user_id INTEGER NOT NULL,
		group_id INTEGER NOT NULL,
		position INTEGER NOT NULL,
		PRIMARY KEY (user_id, group_id),
		FOREIGN KEY (group_id, user_id) REFERENCES mcptt_group_members (group_id, user_id) ON DELETE CASCADE
	);
	CREATE INDEX mcptt_user_implicit_affiliations_group_id ON mcptt_user_implicit_affiliations (group_id);
	CREATE TABLE mcptt_group_affiliations (
		group_key TEXT NOT NULL,
		user_key TEXT NOT NULL,
		node_id TEXT NOT NULL,
		group_uri TEXT NOT NULL,
		mcptt_id TEXT NOT NULL,
		clients TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		PRIMARY KEY (group_key, user_key, node_id)
	) WITHOUT ROWID;
	CREATE INDEX mcptt_group_affiliations_node_id ON mcptt_group_affiliations (node_id);
	CREATE TABLE mcptt_group_calls (
		group_key TEXT PRIMARY KEY,
		group_uri TEXT NOT NULL,
		node_id TEXT NOT NULL,
		claim TEXT NOT NULL,
		started_at INTEGER NOT NULL
	) WITHOUT ROWID;
	CREATE INDEX mcptt_group_calls_node_id ON mcptt_group_calls (node_id);
	-- The IP-SM-GW (ipsmgw.go). Its number, empty until set; and its SMS routes, each of a service centre, empty for
	-- the default route, to the Diameter peers of its SMS-IWMSC.
	CREATE TABLE ip_sm_gw (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		number TEXT NOT NULL
	);
	INSERT INTO ip_sm_gw VALUES (1, '');
	CREATE TABLE sms_routes (
		id TEXT PRIMARY KEY,
		service_centre TEXT NOT NULL UNIQUE
	);
	CREATE TABLE sms_route_peers (
		route_id TEXT NOT NULL REFERENCES sms_routes (id) ON DELETE CASCADE,
		peer_id TEXT NOT NULL REFERENCES diameter_peers (id),
		PRIMARY KEY (route_id, peer_id)
	) WITHOUT ROWID;
	CREATE INDEX sms_route_peers_peer ON sms_route_peers (peer_id);
	-- The users of the API and the UI (users.go), their sessions in the UI (sessions.go), their API tokens
	-- (api_tokens.go), and the key that signs the access tokens (secrets.go). Only hashes of the secrets are stored.
	-- Times are Unix nanoseconds.
	CREATE TABLE users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		email TEXT NOT NULL UNIQUE COLLATE NOCASE,
		role_id INTEGER NOT NULL CHECK (role_id IN (1, 2, 3)),
		password_hash TEXT CHECK (password_hash != '')
	);
	CREATE TABLE user_identities (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
		issuer TEXT NOT NULL CHECK (issuer != ''),
		subject TEXT NOT NULL CHECK (length(CAST(subject AS BLOB)) BETWEEN 1 AND 255),
		email TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		last_login_at INTEGER NOT NULL,
		UNIQUE (issuer, subject),
		UNIQUE (user_id, issuer)
	);
	CREATE TABLE sessions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
		token_hash BLOB NOT NULL UNIQUE,
		method TEXT NOT NULL CHECK (method IN ('password', 'oidc')),
		identity_id INTEGER REFERENCES user_identities (id) ON DELETE CASCADE,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		CHECK ((method = 'oidc') = (identity_id IS NOT NULL))
	);
	CREATE INDEX sessions_user_id ON sessions (user_id, created_at);
	CREATE INDEX sessions_expires_at ON sessions (expires_at);
	CREATE INDEX sessions_identity_id ON sessions (identity_id);
	CREATE TABLE api_tokens (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		token_id TEXT NOT NULL UNIQUE,
		name TEXT NOT NULL,
		token_hash BLOB NOT NULL,
		user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
		created_at INTEGER NOT NULL,
		expires_at INTEGER,
		last_used_at INTEGER,
		UNIQUE (user_id, name)
	);
	CREATE TABLE jwt_secret (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		secret BLOB NOT NULL CHECK (length(secret) >= 32)
	);
	CREATE TABLE oidc (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
		external_url TEXT NOT NULL,
		issuer TEXT NOT NULL,
		client_id TEXT NOT NULL,
		client_secret BLOB CHECK (length(client_secret) > 0),
		display_name TEXT NOT NULL,
		scopes TEXT NOT NULL,
		session_lifetime INTEGER NOT NULL CHECK (session_lifetime > 0),
		trust_unverified_email INTEGER NOT NULL CHECK (trust_unverified_email IN (0, 1)),
		ca_certificate TEXT NOT NULL,
		groups_claim TEXT NOT NULL,
		CHECK (enabled = 0 OR external_url != '' AND issuer != '' AND client_id != '' AND display_name != ''
			AND scopes != '')
	);
	INSERT INTO oidc VALUES (1, 0, '', '', '', NULL, '', 'openid email profile', 86400000000000, 0, '', '');
	CREATE TABLE oidc_group_roles (
		position INTEGER PRIMARY KEY CHECK (position > 0),
		group_name TEXT NOT NULL UNIQUE CHECK (group_name != ''),
		role_id INTEGER NOT NULL CHECK (role_id IN (1, 2, 3))
	);
	CREATE TABLE oidc_cookie_key (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		key BLOB NOT NULL CHECK (length(key) >= 32)
	);
	CREATE TABLE oidc_used_states (
		state_hash BLOB PRIMARY KEY CHECK (length(state_hash) = 32),
		expires_at INTEGER NOT NULL
	) WITHOUT ROWID;
	CREATE INDEX oidc_used_states_expires_at ON oidc_used_states (expires_at);
	CREATE TABLE fsm_state (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		applied_index INTEGER NOT NULL,
		applied_term INTEGER NOT NULL,
		leader_time INTEGER NOT NULL,
		configuration BLOB,
		configuration_index INTEGER NOT NULL,
		durable_writes INTEGER NOT NULL
	);
	INSERT INTO fsm_state VALUES (1, 0, 0, 0, NULL, 0, 0);
	CREATE TABLE applied_requests (
		request_id BLOB PRIMARY KEY CHECK (length(request_id) = 16),
		result BLOB NOT NULL,
		applied_at INTEGER NOT NULL
	) WITHOUT ROWID;
	CREATE INDEX applied_requests_applied_at ON applied_requests (applied_at);
	CREATE TABLE cluster (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		cluster_id TEXT NOT NULL CHECK (length(cluster_id) = 36),
		join_key BLOB NOT NULL CHECK (length(join_key) >= 32)
	);
	CREATE TABLE cluster_members (
		node_id TEXT PRIMARY KEY CHECK (length(node_id) = 36),
		address TEXT NOT NULL,
		fingerprint TEXT UNIQUE,
		schema_version INTEGER NOT NULL,
		version TEXT NOT NULL,
		joined_at INTEGER NOT NULL,
		drain_state TEXT NOT NULL DEFAULT 'active' CHECK (drain_state IN ('active', 'draining', 'drained')),
		display_name TEXT NOT NULL DEFAULT '',
		diameter_label TEXT NOT NULL UNIQUE CHECK (length(diameter_label) BETWEEN 1 AND 63),
		label_generated INTEGER NOT NULL CHECK (label_generated IN (0, 1)),
		api_address TEXT NOT NULL DEFAULT '',
		scscf_addresses TEXT NOT NULL DEFAULT '',
		mcptt_addresses TEXT NOT NULL DEFAULT '',
		encryption_key TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX cluster_members_address ON cluster_members (address) WHERE address != '';
	CREATE TABLE cluster_removed_members (
		node_id TEXT PRIMARY KEY CHECK (length(node_id) = 36),
		fingerprint TEXT,
		removed_at INTEGER NOT NULL,
		reason TEXT NOT NULL CHECK (reason IN ('drained', 'forced'))
	);
	CREATE TABLE cluster_join_tokens (
		token_id TEXT PRIMARY KEY CHECK (token_id != ''),
		expires_at INTEGER NOT NULL,
		node_id TEXT,
		fingerprint TEXT,
		CHECK ((node_id IS NULL) = (fingerprint IS NULL))
	);
	CREATE TABLE emergency (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
		reason TEXT NOT NULL CHECK (reason != ''),
		provider_name TEXT NOT NULL,
		provider_id TEXT NOT NULL,
		provider_id_series TEXT NOT NULL CHECK (provider_id_series IN ('', 'NENA', 'domain')),
		provider_contact TEXT NOT NULL,
		provider_languages TEXT NOT NULL
	);
	INSERT INTO emergency VALUES (1, 0, 'Emergency calls are not supported on this network', '', '', '', '', '');
	CREATE TABLE emergency_service_urns (
		urn TEXT PRIMARY KEY CHECK (urn = 'urn:service:sos' OR urn LIKE 'urn:service:sos.%'),
		position INTEGER NOT NULL UNIQUE CHECK (position > 0)
	) WITHOUT ROWID;
	INSERT INTO emergency_service_urns VALUES ('urn:service:sos', 1), ('urn:service:sos.ambulance', 2),
		('urn:service:sos.animal-control', 3), ('urn:service:sos.fire', 4), ('urn:service:sos.gas', 5),
		('urn:service:sos.marine', 6), ('urn:service:sos.mountain', 7), ('urn:service:sos.physician', 8),
		('urn:service:sos.poison', 9), ('urn:service:sos.police', 10);
	CREATE TABLE emergency_numbers (
		number TEXT PRIMARY KEY CHECK (number != '' AND number NOT GLOB '*[^0-9]*'),
		urn TEXT NOT NULL REFERENCES emergency_service_urns (urn),
		action TEXT NOT NULL CHECK (action IN ('accept', 'alternative_service')),
		position INTEGER NOT NULL UNIQUE CHECK (position > 0)
	) WITHOUT ROWID;
	CREATE INDEX emergency_numbers_urn ON emergency_numbers (urn);
	INSERT INTO emergency_numbers VALUES ('112', 'urn:service:sos', 'accept', 1),
		('911', 'urn:service:sos', 'accept', 2);
	CREATE TABLE emergency_routes (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (name != ''),
		rat TEXT CHECK (rat IN ('eutra', 'nr')),
		mcc TEXT,
		mnc TEXT,
		cell_identity TEXT,
		CHECK ((cell_identity IS NULL) = (rat IS NULL)),
		CHECK ((cell_identity IS NULL) = (mcc IS NULL)),
		CHECK ((cell_identity IS NULL) = (mnc IS NULL)),
		UNIQUE (mcc, mnc, cell_identity)
	);
	CREATE TABLE emergency_route_trunks (
		route_id TEXT NOT NULL REFERENCES emergency_routes (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		trunk_id TEXT NOT NULL REFERENCES sip_trunks (id),
		PRIMARY KEY (route_id, position),
		UNIQUE (route_id, trunk_id)
	) WITHOUT ROWID;
	CREATE INDEX emergency_route_trunks_trunk ON emergency_route_trunks (trunk_id);
	CREATE TABLE cell_locations (
		id TEXT PRIMARY KEY,
		rat TEXT NOT NULL CHECK (rat IN ('eutra', 'nr')),
		mcc TEXT NOT NULL,
		mnc TEXT NOT NULL,
		cell_identity TEXT NOT NULL,
		latitude REAL NOT NULL CHECK (latitude BETWEEN -90 AND 90),
		longitude REAL NOT NULL CHECK (longitude BETWEEN -180 AND 180),
		radius_m REAL NOT NULL CHECK (radius_m > 0),
		country TEXT NOT NULL,
		a1 TEXT NOT NULL,
		a3 TEXT NOT NULL,
		rd TEXT NOT NULL,
		hno TEXT NOT NULL,
		pc TEXT NOT NULL,
		bld TEXT NOT NULL,
		flr TEXT NOT NULL,
		unit TEXT NOT NULL,
		room TEXT NOT NULL,
		civic_validated_at INTEGER,
		updated_at INTEGER NOT NULL,
		UNIQUE (mcc, mnc, cell_identity)
	);
	CREATE TABLE sip_message_settings (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
		retention_days INTEGER NOT NULL CHECK (retention_days BETWEEN 1 AND 365)
	);
	INSERT INTO sip_message_settings VALUES (1, 1, 1);
	CREATE TABLE mcptt_sign_in (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
		issuer TEXT NOT NULL,
		client_ids TEXT NOT NULL,
		audience TEXT NOT NULL,
		ca_certificate TEXT NOT NULL
	);
	INSERT INTO mcptt_sign_in VALUES (1, 0, '', '[]', '', '');
	CREATE TABLE encryption_root_wraps (
		fingerprint TEXT PRIMARY KEY CHECK (fingerprint != ''),
		key_type TEXT NOT NULL CHECK (key_type != ''),
		mechanism TEXT NOT NULL CHECK (mechanism != ''),
		wrapped_root BLOB NOT NULL CHECK (length(wrapped_root) > 0)
	) WITHOUT ROWID;
	CREATE TABLE encryption_keyring (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		keyring_id BLOB NOT NULL CHECK (length(keyring_id) = 16),
		active_term INTEGER NOT NULL CHECK (active_term BETWEEN 1 AND 4294967295),
		sealed BLOB NOT NULL CHECK (length(sealed) > 0)
	);
	CREATE TABLE encryption_terms (
		term INTEGER PRIMARY KEY CHECK (term BETWEEN 1 AND 4294967295),
		upgrade BLOB CHECK (upgrade IS NULL OR length(upgrade) > 0),
		created_at INTEGER NOT NULL
	);`,
	`ALTER TABLE operator ADD COLUMN echo_enabled INTEGER NOT NULL DEFAULT 0 CHECK (echo_enabled IN (0, 1));
	ALTER TABLE operator ADD COLUMN echo_number TEXT NOT NULL DEFAULT '';`,
}

var localMigrations = []string{
	`CREATE TABLE implicit_sets (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_data BLOB NOT NULL,
		hss_host TEXT NOT NULL,
		hss_realm TEXT NOT NULL,
		hss_features INTEGER NOT NULL DEFAULT 0,
		unregistered_identity TEXT,
		wildcard TEXT,
		expires_at INTEGER,
		CHECK ((unregistered_identity IS NULL) = (expires_at IS NULL))
	);
	CREATE INDEX implicit_sets_expires_at ON implicit_sets (expires_at) WHERE expires_at IS NOT NULL;
	CREATE TABLE set_identities (
		set_id INTEGER NOT NULL REFERENCES implicit_sets (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		uri TEXT NOT NULL,
		key TEXT NOT NULL UNIQUE,
		display_name TEXT,
		barred INTEGER NOT NULL CHECK (barred IN (0, 1)),
		PRIMARY KEY (set_id, position)
	);
	CREATE TABLE registrations (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		impi TEXT NOT NULL,
		impu TEXT NOT NULL,
		set_id INTEGER NOT NULL REFERENCES implicit_sets (id),
		UNIQUE (impi, set_id)
	);
	CREATE INDEX registrations_set ON registrations (set_id);
	CREATE TABLE bindings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		registration_id INTEGER NOT NULL REFERENCES registrations (id) ON DELETE CASCADE,
		uri TEXT NOT NULL,
		instance_id TEXT,
		reg_id INTEGER CHECK (reg_id IS NULL OR (reg_id > 0 AND instance_id IS NOT NULL)),
		params TEXT NOT NULL,
		path TEXT,
		call_id TEXT NOT NULL,
		cseq INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		event TEXT NOT NULL CHECK (event IN ('registered', 'refreshed')),
		impu TEXT NOT NULL,
		registered_at INTEGER NOT NULL,
		emergency INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1))
	);
	CREATE INDEX bindings_expires_at ON bindings (expires_at);
	CREATE INDEX bindings_registration ON bindings (registration_id);
	CREATE TABLE reg_subscriptions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		impi TEXT NOT NULL,
		impu TEXT NOT NULL,
		subscriber TEXT NOT NULL CHECK (subscriber IN ('ue', 'pcscf', 'as')),
		call_id TEXT NOT NULL,
		local_tag TEXT NOT NULL,
		remote_tag TEXT NOT NULL,
		remote_target TEXT NOT NULL,
		dialog BLOB NOT NULL,
		version INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		icid TEXT NOT NULL,
		term_ioi TEXT NOT NULL,
		UNIQUE (call_id, local_tag, remote_tag)
	);
	CREATE INDEX reg_subscriptions_impi ON reg_subscriptions (impi);
	CREATE INDEX reg_subscriptions_expires_at ON reg_subscriptions (expires_at);
	CREATE TABLE mcptt_registrations (
		client_id TEXT PRIMARY KEY,
		mcptt_id TEXT NOT NULL,
		impu TEXT NOT NULL,
		impus TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		since INTEGER NOT NULL,
		scscf TEXT NOT NULL,
		as_uri TEXT NOT NULL,
		token TEXT NOT NULL,
		instance TEXT NOT NULL,
		reg_id TEXT NOT NULL,
		contact TEXT NOT NULL,
		call_id TEXT NOT NULL,
		cseq INTEGER NOT NULL,
		icid TEXT NOT NULL,
		orig_ioi TEXT NOT NULL,
		charging_function_addresses TEXT NOT NULL,
		answer_mode TEXT NOT NULL DEFAULT '',
		settings_etag TEXT NOT NULL DEFAULT '',
		settings_expires_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE mcptt_affiliation_clients (
		user_key TEXT NOT NULL,
		client_id TEXT NOT NULL,
		mcptt_id TEXT NOT NULL,
		etag TEXT NOT NULL,
		PRIMARY KEY (user_key, client_id)
	);
	CREATE TABLE mcptt_affiliations (
		user_key TEXT NOT NULL,
		client_id TEXT NOT NULL,
		position INTEGER NOT NULL,
		group_uri TEXT NOT NULL,
		status TEXT NOT NULL CHECK (status IN ('affiliating', 'affiliated')),
		expires_at INTEGER NOT NULL,
		pid TEXT NOT NULL,
		configured INTEGER NOT NULL CHECK (configured IN (0, 1)),
		PRIMARY KEY (user_key, client_id, position),
		FOREIGN KEY (user_key, client_id) REFERENCES mcptt_affiliation_clients (user_key, client_id)
			ON DELETE CASCADE ON UPDATE CASCADE
	);
	CREATE TABLE security_associations (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		impi TEXT NOT NULL,
		state TEXT NOT NULL CHECK (state IN ('established', 'old')),
		pcscf_address TEXT NOT NULL,
		ue_address TEXT NOT NULL,
		instance_id TEXT,
		reg_id INTEGER CHECK (reg_id IS NULL OR (reg_id > 0 AND instance_id IS NOT NULL)),
		pcscf_port_c INTEGER NOT NULL,
		pcscf_port_s INTEGER NOT NULL,
		ue_port_c INTEGER NOT NULL,
		ue_port_s INTEGER NOT NULL,
		spi_pc INTEGER NOT NULL,
		spi_ps INTEGER NOT NULL,
		spi_uc INTEGER NOT NULL,
		spi_us INTEGER NOT NULL,
		alg TEXT NOT NULL,
		ealg TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		emergency INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1))
	);
	CREATE INDEX security_associations_impi ON security_associations (impi);
	CREATE TABLE pcscf_registrations (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		impi TEXT NOT NULL,
		flow_token TEXT NOT NULL UNIQUE,
		transport TEXT NOT NULL,
		protected INTEGER NOT NULL CHECK (protected IN (0, 1)),
		ue_address TEXT NOT NULL,
		ue_port INTEGER NOT NULL,
		instance_id TEXT,
		reg_id INTEGER CHECK (reg_id IS NULL OR (reg_id > 0 AND instance_id IS NOT NULL)),
		pcscf_address TEXT NOT NULL,
		contacts TEXT NOT NULL,
		associated_uris TEXT NOT NULL,
		sets TEXT NOT NULL,
		service_route TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		policy_endpoint TEXT,
		policy_session_id TEXT,
		policy_ref TEXT,
		signalling_lost INTEGER NOT NULL CHECK (signalling_lost IN (0, 1)),
		emergency INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1))
	);
	CREATE TABLE pcscf_subscriptions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		impi TEXT NOT NULL UNIQUE,
		impu TEXT NOT NULL,
		call_id TEXT NOT NULL,
		local_tag TEXT NOT NULL,
		dialog BLOB,
		version INTEGER NOT NULL,
		expires_at INTEGER NOT NULL
	);
	CREATE TABLE ip_sm_gw_registrations (
		impu_key TEXT PRIMARY KEY,
		impu TEXT NOT NULL,
		impus TEXT NOT NULL,
		msisdn TEXT NOT NULL,
		imsi TEXT NOT NULL,
		scscf TEXT NOT NULL,
		as_uri TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		available INTEGER NOT NULL CHECK (available IN (0, 1))
	);
	CREATE TABLE ip_sm_gw_hss_registrations (
		user_key TEXT PRIMARY KEY,
		msisdn TEXT NOT NULL,
		impu TEXT NOT NULL,
		number TEXT NOT NULL CHECK (number != ''),
		hss_host TEXT NOT NULL,
		hss_realm TEXT NOT NULL
	);
	CREATE UNIQUE INDEX pcscf_registrations_flow ON pcscf_registrations (impi, ue_address, emergency, instance_id, reg_id)
		WHERE reg_id IS NOT NULL;
	CREATE UNIQUE INDEX pcscf_registrations_ue ON pcscf_registrations (impi, ue_address, emergency) WHERE reg_id IS NULL;
	CREATE UNIQUE INDEX bindings_flow ON bindings (registration_id, emergency, instance_id, reg_id) WHERE reg_id IS NOT NULL;
	CREATE UNIQUE INDEX bindings_uri ON bindings (registration_id, emergency, uri) WHERE reg_id IS NULL;
	CREATE TABLE pcscf_dialogs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		impi TEXT NOT NULL,
		flow_token TEXT NOT NULL,
		call_id TEXT NOT NULL,
		ue_tag TEXT NOT NULL,
		remote_tag TEXT NOT NULL,
		route TEXT NOT NULL,
		remote_target TEXT NOT NULL,
		usages TEXT NOT NULL,
		icid TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		UNIQUE (call_id, ue_tag, remote_tag)
	);
	CREATE INDEX pcscf_dialogs_flow_token ON pcscf_dialogs (flow_token);
	CREATE TABLE mcptt_unauthorised_registrations (
		impu_key TEXT PRIMARY KEY,
		impu TEXT NOT NULL,
		impus TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		scscf TEXT NOT NULL,
		as_uri TEXT NOT NULL,
		token TEXT NOT NULL,
		instance TEXT NOT NULL,
		reg_id TEXT NOT NULL,
		contact TEXT NOT NULL,
		call_id TEXT NOT NULL,
		cseq INTEGER NOT NULL,
		icid TEXT NOT NULL,
		orig_ioi TEXT NOT NULL,
		charging_function_addresses TEXT NOT NULL
	);`,
}

type Option func(*DB)

func WithClock(now func() time.Time) Option {
	return func(d *DB) {
		if l, ok := d.currentProposer().(*localProposer); ok {
			l.now = now
		}
	}
}

func WithTracerProvider(tp trace.TracerProvider) Option {
	return func(d *DB) {
		if tp != nil {
			d.tracer = tp.Tracer(tracerName, trace.WithSchemaURL(semconv.SchemaURL))
		}
	}
}

func Open(ctx context.Context, path string, opts ...Option) (*DB, error) {
	if err := recoverInstall(path); err != nil {
		return nil, fmt.Errorf("open database: recover an interrupted install: %w", err)
	}

	if err := restrict(path); err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	d := &DB{
		path: path, localPath: filepath.Join(filepath.Dir(path), localFile), metrics: newMetrics(),
		tracer: noop.NewTracerProvider().Tracer(tracerName),
	}

	if err := d.openConns(ctx); err != nil {
		return nil, err
	}

	if err := d.openLocal(ctx); err != nil {
		_ = d.closeConns()
		return nil, err
	}

	sipMessages, err := openSIPMessages(ctx, filepath.Dir(path))
	if err != nil {
		_ = errors.Join(d.closeConns(), d.localRead.Close(), d.local.Close())
		return nil, err
	}

	d.sipMessages = sipMessages

	state, err := readFSMState(ctx, d.writer)
	if err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("open database: read state: %w", err)
	}

	d.setApplied(state.appliedIndex)
	d.leaderTime.Store(state.leaderTime)
	d.proposer.Store(&proposerRef{&localProposer{d: d, now: time.Now, last: state.leaderTime}})

	for _, opt := range opts {
		opt(d)
	}

	return d, nil
}

const dsnParams = "_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000&_stmt_cache_size=64"

const walSizeLimit = 32 << 20

func dsn(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath()
}

func (d *DB) openConns(ctx context.Context) error {
	writer, err := sql.Open("sqlite3", dsn(d.path)+"?"+dsnParams+"&_txlock=immediate")
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}

	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	for _, pragma := range []string{
		"PRAGMA wal_autocheckpoint = 0", "PRAGMA temp_store = MEMORY", fmt.Sprintf("PRAGMA journal_size_limit = %d", walSizeLimit),
	} {
		if _, err := writer.ExecContext(ctx, pragma); err != nil {
			_ = writer.Close()
			return fmt.Errorf("open database: %w", err)
		}
	}

	d.writer = writer

	if err := d.migrate(ctx); err != nil {
		_ = writer.Close()
		return err
	}

	if err := checkForeignKeys(ctx, writer); err != nil {
		_ = writer.Close()
		return err
	}

	reader, err := sql.Open("sqlite3", dsn(d.path)+"?"+dsnParams+"&_query_only=1")
	if err != nil {
		_ = writer.Close()
		return fmt.Errorf("open database: %w", err)
	}

	reader.SetMaxOpenConns(readConns)
	reader.SetMaxIdleConns(readConns)

	if err := reader.PingContext(ctx); err != nil {
		_ = writer.Close()
		_ = reader.Close()

		return fmt.Errorf("open database: %w", err)
	}

	checkpoints, err := startCheckpointer(ctx, d.path, writer)
	if err != nil {
		_ = writer.Close()
		_ = reader.Close()

		return fmt.Errorf("open database: %w", err)
	}

	d.checkpoints = checkpoints

	if old := d.readers.Swap(reader); old != nil {
		time.AfterFunc(retiredReadersGrace, func() { _ = old.Close() })
	}

	return nil
}

func (d *DB) openLocal(ctx context.Context) error {
	if err := restrict(d.localPath); err != nil {
		return fmt.Errorf("open the node database: %w", err)
	}

	local, err := sql.Open("sqlite3", dsn(d.localPath)+"?"+dsnParams)
	if err != nil {
		return fmt.Errorf("open the node database: %w", err)
	}

	local.SetMaxOpenConns(1)
	local.SetMaxIdleConns(1)

	if err := migrateFile(ctx, local, localMigrations, "the node database"); err != nil {
		_ = local.Close()
		return err
	}

	localRead, err := sql.Open("sqlite3", dsn(d.localPath)+"?"+dsnParams+"&_query_only=1")
	if err != nil {
		_ = local.Close()
		return fmt.Errorf("open the node database: %w", err)
	}

	localRead.SetMaxOpenConns(localReadConns)
	localRead.SetMaxIdleConns(localReadConns)

	d.local, d.localRead = local, localRead

	return nil
}

func (d *DB) localTx(ctx context.Context, what string, fn func(tx *sql.Tx) error) error {
	tx, err := d.local.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}

	defer func() { _ = tx.Rollback() }()

	if err := fn(tx); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}

	return nil
}

func (d *DB) closeConns() error {
	return errors.Join(d.closeWriter(), d.reader().Close())
}

func (d *DB) closeWriter() error {
	return errors.Join(d.checkpoints.stop(), d.writer.Close())
}

func (d *DB) reader() *sql.DB {
	return d.readers.Load()
}

func (d *DB) Ping(ctx context.Context) error {
	return errors.Join(d.reader().PingContext(ctx), d.localRead.PingContext(ctx))
}

func (d *DB) Close() error {
	return errors.Join(d.closeConns(), d.localRead.Close(), d.local.Close(), d.closeSIPMessages())
}

func (d *DB) closeSIPMessages() error {
	if d.sipMessages == nil {
		return nil
	}

	d.sipMessages.mu.Lock()
	defer d.sipMessages.mu.Unlock()

	return d.sipMessages.close()
}

func (d *DB) migrate(ctx context.Context) error {
	var version int
	if err := d.writer.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}

	if version > 0 {
		var current int
		if err := d.writer.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table'
			AND name = 'encryption_keyring'`).Scan(&current); err != nil {
			return fmt.Errorf("read schema: %w", err)
		}

		if current == 0 {
			return ErrPreRelease
		}
	}

	if version > len(migrations) {
		return fmt.Errorf("schema version %d is newer than this binary supports (%d): use a newer binary, or a new database",
			version, len(migrations))
	}

	d.schema.Store(int64(version))

	if version > 0 {
		return nil
	}

	if err := migrateFile(ctx, d.writer, migrations[:baselineSchema], "the database"); err != nil {
		return err
	}

	d.schema.Store(baselineSchema)

	return nil
}

func migrateFile(ctx context.Context, conn *sql.DB, steps []string, what string) error {
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read the schema version of %s: %w", what, err)
	}

	if version > len(steps) {
		return fmt.Errorf("the schema version %d of %s is newer than this binary supports (%d): use a newer binary",
			version, what, len(steps))
	}

	for i := version; i < len(steps); i++ {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("migrate %s to %d: %w", what, i+1, err)
		}

		if _, err := tx.ExecContext(ctx, steps[i]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate %s to %d: %w", what, i+1, err)
		}

		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate %s to %d: %w", what, i+1, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migrate %s to %d: %w", what, i+1, err)
		}
	}

	return nil
}

func restrict(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}

	if err := f.Close(); err != nil {
		return err
	}

	return os.Chmod(path, 0o600)
}

type scanner interface {
	Scan(dest ...any) error
}

func isConstraint(err error, code sqlite3.ErrNoExtended) bool {
	var e sqlite3.Error

	return errors.As(err, &e) && e.ExtendedCode == code
}

func checkAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}

	if n == 0 {
		return ErrNotFound
	}

	return nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

func nullableFloat(f float64) sql.NullFloat64 {
	return sql.NullFloat64{Float64: f, Valid: f != 0}
}

func nullableString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

func nullableInt(n int64) sql.NullInt64 {
	return sql.NullInt64{Int64: n, Valid: n != 0}
}
