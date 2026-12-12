package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var v003Migrations = []string{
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
		retention_days INTEGER NOT NULL
	);
	INSERT INTO call_record_settings VALUES (1, 90);
	CREATE TABLE sip_trunks (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE COLLATE NOCASE,
		domain TEXT NOT NULL,
		trusted INTEGER NOT NULL CHECK (trusted IN (0, 1)),
		keepalive_interval_s INTEGER NOT NULL CHECK (keepalive_interval_s = 0 OR keepalive_interval_s BETWEEN 5 AND 3600),
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
		tls_required INTEGER NOT NULL CHECK (tls_required IN (0, 1))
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
	-- (api_tokens.go), and the key that signs the access tokens (jwt_secret.go). Only hashes of the secrets are stored.
	-- Times are Unix nanoseconds.
	CREATE TABLE users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		email TEXT NOT NULL UNIQUE COLLATE NOCASE,
		role_id INTEGER NOT NULL CHECK (role_id IN (1, 2, 3)),
		role_pinned INTEGER NOT NULL DEFAULT 0 CHECK (role_pinned IN (0, 1)),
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
		client_secret TEXT NOT NULL,
		display_name TEXT NOT NULL,
		scopes TEXT NOT NULL,
		session_lifetime INTEGER NOT NULL CHECK (session_lifetime > 0),
		trust_unverified_email INTEGER NOT NULL CHECK (trust_unverified_email IN (0, 1)),
		ca_certificate TEXT NOT NULL,
		groups_claim TEXT NOT NULL,
		CHECK (enabled = 0 OR external_url != '' AND issuer != '' AND client_id != '' AND display_name != ''
			AND scopes != '')
	);
	INSERT INTO oidc VALUES (1, 0, '', '', '', '', '', 'openid email profile', 86400000000000, 0, '', '');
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
		mcptt_addresses TEXT NOT NULL DEFAULT ''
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
	);`,
	`ALTER TABLE call_records ADD COLUMN codecs TEXT;`,
	`ALTER TABLE users DROP COLUMN role_pinned;`,
	`CREATE TABLE emergency (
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
	ALTER TABLE sip_trunks ADD COLUMN emergency INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1));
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
	ALTER TABLE call_record_settings ADD COLUMN emergency_retention_days INTEGER NOT NULL DEFAULT 731;
	ALTER TABLE call_records ADD COLUMN service_urn TEXT;
	ALTER TABLE call_records ADD COLUMN cell TEXT;
	ALTER TABLE call_records ADD COLUMN emergency_route TEXT;
	ALTER TABLE call_records ADD COLUMN location_method TEXT;
	ALTER TABLE call_records ADD COLUMN location_uncertainty_m REAL CHECK (location_uncertainty_m > 0);
	CREATE INDEX call_records_emergency ON call_records (requested_at, id) WHERE service_urn IS NOT NULL;`,
	`CREATE TABLE sip_message_settings (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
		retention_days INTEGER NOT NULL CHECK (retention_days BETWEEN 1 AND 365)
	);
	INSERT INTO sip_message_settings VALUES (1, 1, 1);`,
	`CREATE TABLE mcptt_sign_in (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
		issuer TEXT NOT NULL,
		client_ids TEXT NOT NULL,
		audience TEXT NOT NULL,
		ca_certificate TEXT NOT NULL
	);
	INSERT INTO mcptt_sign_in VALUES (1, 0, '', '[]', '', '');`,
}

var v003LocalMigrations = []string{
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
		registered_at INTEGER NOT NULL
	);
	CREATE UNIQUE INDEX bindings_flow ON bindings (registration_id, instance_id, reg_id) WHERE reg_id IS NOT NULL;
	CREATE UNIQUE INDEX bindings_uri ON bindings (registration_id, uri) WHERE reg_id IS NULL;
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
		charging_function_addresses TEXT NOT NULL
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
		expires_at INTEGER NOT NULL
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
		signalling_lost INTEGER NOT NULL CHECK (signalling_lost IN (0, 1))
	);
	CREATE UNIQUE INDEX pcscf_registrations_flow ON pcscf_registrations (impi, ue_address, instance_id, reg_id)
		WHERE reg_id IS NOT NULL;
	CREATE UNIQUE INDEX pcscf_registrations_ue ON pcscf_registrations (impi, ue_address) WHERE reg_id IS NULL;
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
	);`,
	`CREATE TABLE pcscf_dialogs (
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
	CREATE INDEX pcscf_dialogs_flow_token ON pcscf_dialogs (flow_token);`,
	`ALTER TABLE pcscf_registrations ADD COLUMN emergency INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1));
	DROP INDEX pcscf_registrations_flow;
	DROP INDEX pcscf_registrations_ue;
	CREATE UNIQUE INDEX pcscf_registrations_flow ON pcscf_registrations (impi, ue_address, emergency, instance_id, reg_id)
		WHERE reg_id IS NOT NULL;
	CREATE UNIQUE INDEX pcscf_registrations_ue ON pcscf_registrations (impi, ue_address, emergency) WHERE reg_id IS NULL;
	ALTER TABLE security_associations ADD COLUMN emergency INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1));
	ALTER TABLE bindings ADD COLUMN emergency INTEGER NOT NULL DEFAULT 0 CHECK (emergency IN (0, 1));
	DROP INDEX bindings_flow;
	DROP INDEX bindings_uri;
	CREATE UNIQUE INDEX bindings_flow ON bindings (registration_id, emergency, instance_id, reg_id) WHERE reg_id IS NOT NULL;
	CREATE UNIQUE INDEX bindings_uri ON bindings (registration_id, emergency, uri) WHERE reg_id IS NULL;`,
	`ALTER TABLE mcptt_registrations ADD COLUMN answer_mode TEXT NOT NULL DEFAULT '';
	ALTER TABLE mcptt_registrations ADD COLUMN settings_etag TEXT NOT NULL DEFAULT '';
	ALTER TABLE mcptt_registrations ADD COLUMN settings_expires_at INTEGER NOT NULL DEFAULT 0;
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

func createV003(t *testing.T, path string, steps []string) {
	t.Helper()

	conn, err := sql.Open("sqlite3", dsn(path)+"?"+dsnParams)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = conn.Close() }()

	for i, step := range steps {
		if _, err := conn.ExecContext(context.Background(), step); err != nil {
			t.Fatalf("v0.0.3 migration %d: %v", i+1, err)
		}

		if _, err := conn.ExecContext(context.Background(), fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			t.Fatal(err)
		}
	}
}

func dumpSchema(t *testing.T, path string) map[string][]string {
	t.Helper()

	ctx := context.Background()

	conn, err := sql.Open("sqlite3", dsn(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = conn.Close() }()

	out := map[string][]string{}

	add := func(key, query string, args ...any) {
		rows, err := conn.QueryContext(ctx, query, args...)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}

		defer func() { _ = rows.Close() }()

		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}

		for rows.Next() {
			values := make([]any, len(columns))
			ptrs := make([]any, len(columns))

			for i := range values {
				ptrs[i] = &values[i]
			}

			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}

			out[key] = append(out[key], strings.Join(strings.Fields(fmt.Sprintf("%v", values)), " "))
		}

		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := conn.QueryContext(ctx, `SELECT type, name FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}

	var tables, indexes []string

	for rows.Next() {
		var kind, name string
		if err := rows.Scan(&kind, &name); err != nil {
			t.Fatal(err)
		}

		if kind == "table" {
			tables = append(tables, name)
		} else {
			indexes = append(indexes, name)
		}
	}

	_ = rows.Close()

	for _, name := range tables {
		add("columns "+name, `SELECT name, type, "notnull", dflt_value, pk FROM pragma_table_xinfo(?) ORDER BY cid`, name)
		add("foreign keys "+name, `SELECT "table", "from", "to", on_update, on_delete FROM pragma_foreign_key_list(?)
			ORDER BY id, seq`, name)
		add("indexes "+name, `SELECT name, "unique", origin, partial FROM pragma_index_list(?) ORDER BY name`, name)
		add("rows "+name, `SELECT * FROM "`+name+`"`)
	}

	for _, name := range indexes {
		add("index "+name, `SELECT name, coalesce(desc, 0), coll, key FROM pragma_index_xinfo(?) ORDER BY seqno`, name)
		add("index sql "+name, `SELECT sql FROM sqlite_schema WHERE name = ?`, name)
	}

	return out
}

func TestTheBaselineIsTheV003SchemaWithEncryption(t *testing.T) {
	ctx := context.Background()
	v003, v010 := filepath.Join(t.TempDir(), "v003.db"), filepath.Join(t.TempDir(), "ims.db")

	d, err := Open(ctx, v010)
	if err != nil {
		t.Fatal(err)
	}

	steps := append(slices.Clone(v003Migrations), `ALTER TABLE cluster_members ADD COLUMN encryption_key
		TEXT NOT NULL DEFAULT ''`)

	for _, name := range []string{"encryption_root_wraps", "encryption_keyring", "encryption_terms"} {
		var create string
		if err := d.reader().QueryRowContext(ctx, `SELECT sql FROM sqlite_schema WHERE name = ?`, name).
			Scan(&create); err != nil {
			t.Fatal(err)
		}

		steps = append(steps, create)
	}

	var unset bool
	if err := d.reader().QueryRowContext(ctx, `SELECT client_secret IS NULL FROM oidc`).Scan(&unset); err != nil || !unset {
		t.Fatalf("the baseline's client secret is NULL: %t, %v; want true", unset, err)
	}

	_ = d.Close()

	createV003(t, v003, steps)

	want, got := dumpSchema(t, v003), dumpSchema(t, v010)

	if !slices.Contains(want["columns oidc"], "[client_secret TEXT 1 <nil> 0]") ||
		!slices.Contains(got["columns oidc"], "[client_secret BLOB 0 <nil> 0]") {
		t.Fatalf("oidc columns: v0.0.3 %v, baseline %v; want the client secret to become a BLOB",
			want["columns oidc"], got["columns oidc"])
	}

	for _, dump := range []map[string][]string{want, got} {
		for i, c := range dump["columns oidc"] {
			if strings.HasPrefix(c, "[client_secret ") {
				dump["columns oidc"][i] = "client_secret"
			}
		}

		dump["rows oidc"] = nil
	}

	compareDumps(t, want, got)
}

func compareDumps(t *testing.T, want, got map[string][]string) {
	t.Helper()

	for key := range want {
		if !slices.Equal(want[key], got[key]) {
			t.Errorf("%s:\n v0.0.3   %v\n baseline %v", key, want[key], got[key])
		}
	}

	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("%s: only in the baseline: %v", key, got[key])
		}
	}
}

func TestTheNodeBaselineIsTheV003Schema(t *testing.T) {
	v003, v010 := filepath.Join(t.TempDir(), "node.db"), filepath.Join(t.TempDir(), "ims.db")

	createV003(t, v003, v003LocalMigrations)

	d, err := Open(context.Background(), v010)
	if err != nil {
		t.Fatal(err)
	}

	_ = d.Close()

	compareDumps(t, dumpSchema(t, v003), dumpSchema(t, filepath.Join(filepath.Dir(v010), localFile)))
}

func TestAV003DatabaseIsRefusedUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ims.db")

	createV003(t, path, v003Migrations)
	createV003(t, filepath.Join(dir, localFile), v003LocalMigrations)

	before := map[string][]byte{}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}

		before[e.Name()] = b
	}

	d, err := Open(context.Background(), path)
	if err == nil {
		_ = d.Close()
	}

	if !errors.Is(err, ErrPreRelease) {
		t.Fatalf("Open on a v0.0.3 database = %v, want %v", err, ErrPreRelease)
	}

	if !strings.Contains(err.Error(), "before v0.1.0") || !strings.Contains(err.Error(), "new data directory") {
		t.Fatalf("error = %q, want it to name v0.1.0 and a new data directory", err)
	}

	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range after {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}

		if old, ok := before[e.Name()]; !ok && len(b) > 0 || ok && !bytes.Equal(old, b) {
			t.Errorf("%s changed", e.Name())
		}
	}
}
