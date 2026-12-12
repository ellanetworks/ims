package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/ellanetworks/ims/internal/mcptt/affiliation"
	"github.com/ellanetworks/ims/internal/mcptt/registrar"
	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/pocsettings"
)

func (d *DB) SaveMCPTTRegistrations(ctx context.Context, records []registrar.Record, deleted []registrar.Key) (err error) {
	ctx, done := d.observe(ctx, "SaveMCPTTRegistrations", poolLocal)
	defer done(&err)

	return d.localTx(ctx, "save MCPTT registrations", func(tx *sql.Tx) error {
		for _, k := range deleted {
			q, v := `DELETE FROM mcptt_registrations WHERE client_id = ?`, k.ClientID
			if k.ClientID == "" {
				q, v = `DELETE FROM mcptt_unauthorised_registrations WHERE impu_key = ?`, k.IMPU
			}

			if _, err := tx.ExecContext(ctx, q, v); err != nil {
				return err
			}
		}

		for _, r := range records {
			impus := make([]string, len(r.IMPUs))
			for i, u := range r.IMPUs {
				impus[i] = u.String()
			}

			set, err := json.Marshal(impus)
			if err != nil {
				return err
			}

			if r.ClientID == "" {
				_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO mcptt_unauthorised_registrations (impu_key, impu, impus,
					expires_at, scscf, as_uri, token, instance, reg_id, contact, call_id, cseq, icid, orig_ioi,
					charging_function_addresses) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.Key().IMPU,
					r.IMPU.String(), string(set), r.Expires.UnixMilli(), uriString(r.SCSCF), uriString(r.AS), r.Token,
					r.Instance, r.RegID, uriString(r.Contact), r.CallID, r.CSeq, r.Charging.ICID, r.Charging.OrigIOI,
					r.Charging.FunctionAddresses)
			} else {
				_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO mcptt_registrations (client_id, mcptt_id, impu, impus,
					expires_at, since, scscf, as_uri, token, instance, reg_id, contact, call_id, cseq, icid, orig_ioi,
					charging_function_addresses, answer_mode, settings_etag, settings_expires_at)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.ClientID,
					r.MCPTTID.String(), r.IMPU.String(), string(set), r.Expires.UnixMilli(), r.Since.UnixMilli(),
					uriString(r.SCSCF), uriString(r.AS), r.Token, r.Instance, r.RegID, uriString(r.Contact), r.CallID, r.CSeq,
					r.Charging.ICID, r.Charging.OrigIOI, r.Charging.FunctionAddresses, string(r.Settings.AnswerMode),
					r.Settings.ETag, millis(r.Settings.Expires))
			}

			if err != nil {
				return err
			}
		}

		return nil
	})
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}

	return t.UnixMilli()
}

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}

	return time.UnixMilli(ms)
}

func (d *DB) MCPTTRegistrations(ctx context.Context) (_ []registrar.Record, err error) {
	ctx, done := d.observe(ctx, "MCPTTRegistrations", poolLocal)
	defer done(&err)

	out, bad, err := d.mcpttRegistrations(ctx)
	if err != nil {
		return nil, err
	}

	unauthorised, worse, err := d.mcpttUnauthorisedRegistrations(ctx)
	if err != nil {
		return nil, err
	}

	out, bad = append(out, unauthorised...), append(bad, worse...)
	if len(bad) == 0 {
		return out, nil
	}

	return out, d.SaveMCPTTRegistrations(ctx, nil, bad)
}

func (d *DB) mcpttRegistrations(ctx context.Context) ([]registrar.Record, []registrar.Key, error) {
	rows, err := d.local.QueryContext(ctx, `SELECT client_id, mcptt_id, impu, impus, expires_at, since, scscf, as_uri, token,
		instance, reg_id, contact, call_id, cseq, icid, orig_ioi, charging_function_addresses, answer_mode, settings_etag,
		settings_expires_at FROM mcptt_registrations ORDER BY client_id`)
	if err != nil {
		return nil, nil, fmt.Errorf("get MCPTT registrations: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var (
		out []registrar.Record
		bad []registrar.Key
	)

	for rows.Next() {
		var (
			r                                       registrar.Record
			id, impu, set, scscf, as, contact, mode string
			expires, since, settingsExpires         int64
		)

		if err := rows.Scan(&r.ClientID, &id, &impu, &set, &expires, &since, &scscf, &as, &r.Token, &r.Instance, &r.RegID,
			&contact, &r.CallID, &r.CSeq, &r.Charging.ICID, &r.Charging.OrigIOI, &r.Charging.FunctionAddresses, &mode,
			&r.Settings.ETag, &settingsExpires); err != nil {
			return nil, nil, fmt.Errorf("get MCPTT registrations: %w", err)
		}

		r.Expires, r.Since = time.UnixMilli(expires), time.UnixMilli(since)
		r.Settings.AnswerMode, r.Settings.Expires = pocsettings.AnswerMode(mode), fromMillis(settingsExpires)

		if !parseMCPTTRecord(&r, []string{id, impu, scscf, as, contact}, set) {
			bad = append(bad, r.Key())
			continue
		}

		out = append(out, r)
	}

	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("get MCPTT registrations: %w", err)
	}

	return out, bad, nil
}

func (d *DB) mcpttUnauthorisedRegistrations(ctx context.Context) ([]registrar.Record, []registrar.Key, error) {
	rows, err := d.local.QueryContext(ctx, `SELECT impu_key, impu, impus, expires_at, scscf, as_uri, token, instance, reg_id,
		contact, call_id, cseq, icid, orig_ioi, charging_function_addresses FROM mcptt_unauthorised_registrations
		ORDER BY impu_key`)
	if err != nil {
		return nil, nil, fmt.Errorf("get MCPTT unauthorised registrations: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var (
		out []registrar.Record
		bad []registrar.Key
	)

	for rows.Next() {
		var (
			r                                  registrar.Record
			key, impu, set, scscf, as, contact string
			expires                            int64
		)

		if err := rows.Scan(&key, &impu, &set, &expires, &scscf, &as, &r.Token, &r.Instance, &r.RegID, &contact, &r.CallID,
			&r.CSeq, &r.Charging.ICID, &r.Charging.OrigIOI, &r.Charging.FunctionAddresses); err != nil {
			return nil, nil, fmt.Errorf("get MCPTT unauthorised registrations: %w", err)
		}

		r.Expires = time.UnixMilli(expires)

		if !parseMCPTTRecord(&r, []string{"", impu, scscf, as, contact}, set) || r.Key().IMPU != key {
			bad = append(bad, registrar.Key{IMPU: key})
			continue
		}

		out = append(out, r)
	}

	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("get MCPTT unauthorised registrations: %w", err)
	}

	return out, bad, nil
}

func parseMCPTTRecord(r *registrar.Record, uris []string, set string) bool {
	var impus []string
	if err := json.Unmarshal([]byte(set), &impus); err != nil {
		return false
	}

	var err error

	for i, to := range []*sip.URI{&r.MCPTTID, &r.IMPU, &r.SCSCF, &r.AS, &r.Contact} {
		if *to, err = parseURI(uris[i]); err != nil {
			return false
		}
	}

	for _, s := range impus {
		u, err := sip.ParseURI(s)
		if err != nil {
			return false
		}

		r.IMPUs = append(r.IMPUs, u)
	}

	return true
}

func (d *DB) ClearMCPTTState(ctx context.Context) (err error) {
	ctx, done := d.observe(ctx, "ClearMCPTTState", poolLocal)
	defer done(&err)

	return d.localTx(ctx, "clear MCPTT state", func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM mcptt_registrations`, `DELETE FROM mcptt_unauthorised_registrations`,
			`DELETE FROM mcptt_affiliation_clients`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}

		return nil
	})
}

func (d *DB) SaveMCPTTAffiliations(ctx context.Context, records []affiliation.Record) (err error) {
	ctx, done := d.observe(ctx, "SaveMCPTTAffiliations", poolLocal)
	defer done(&err)

	return d.localTx(ctx, "save MCPTT affiliations", func(tx *sql.Tx) error {
		for _, r := range records {
			uk := settings.Key(r.MCPTTID)

			if _, err := tx.ExecContext(ctx, `DELETE FROM mcptt_affiliation_clients WHERE user_key = ? AND client_id = ?`,
				uk, r.ClientID); err != nil {
				return err
			}

			if len(r.Groups) == 0 && r.ETag == "" {
				continue
			}

			if _, err := tx.ExecContext(ctx, `INSERT INTO mcptt_affiliation_clients (user_key, client_id, mcptt_id, etag)
				VALUES (?, ?, ?, ?)`, uk, r.ClientID, r.MCPTTID.String(), r.ETag); err != nil {
				return err
			}

			for i, g := range r.Groups {
				var pid string
				if i < len(r.PIDs) {
					pid = r.PIDs[i]
				}

				if _, err := tx.ExecContext(ctx, `INSERT INTO mcptt_affiliations (user_key, client_id, position, group_uri,
					status, expires_at, pid, configured) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, uk, r.ClientID, i, g.ID.String(),
					string(g.Status), g.Expires.UnixMilli(), pid, g.Configured); err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func (d *DB) MCPTTAffiliations(ctx context.Context) (_ []affiliation.Record, err error) {
	ctx, done := d.observe(ctx, "MCPTTAffiliations", poolLocal)
	defer done(&err)

	out, bad, err := d.mcpttAffiliations(ctx)
	if err != nil || len(bad) == 0 {
		return out, err
	}

	return out, d.localTx(ctx, "remove MCPTT affiliations", func(tx *sql.Tx) error {
		for _, k := range bad {
			if _, err := tx.ExecContext(ctx, `DELETE FROM mcptt_affiliation_clients WHERE user_key = ? AND client_id = ?`,
				k[0], k[1]); err != nil {
				return err
			}
		}

		return nil
	})
}

func (d *DB) mcpttAffiliations(ctx context.Context) ([]affiliation.Record, [][2]string, error) {
	tx, err := d.local.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, fmt.Errorf("get MCPTT affiliations: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var (
		out   []affiliation.Record
		bad   [][2]string
		index = map[[2]string]int{}
	)

	err = queryRows(ctx, tx, "get MCPTT affiliations", `SELECT user_key, client_id, mcptt_id, etag FROM mcptt_affiliation_clients
		ORDER BY user_key, client_id`, func(rows *sql.Rows) error {
		var (
			uk, id string
			r      affiliation.Record
		)

		if err := rows.Scan(&uk, &r.ClientID, &id, &r.ETag); err != nil {
			return err
		}

		u, err := sip.ParseURI(id)
		if err != nil {
			bad = append(bad, [2]string{uk, r.ClientID})
			return nil
		}

		r.MCPTTID = u
		index[[2]string{uk, r.ClientID}] = len(out)
		out = append(out, r)

		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	err = queryRows(ctx, tx, "get MCPTT affiliations", `SELECT user_key, client_id, group_uri, status, expires_at, pid,
		configured FROM mcptt_affiliations ORDER BY user_key, client_id, position`, func(rows *sql.Rows) error {
		var (
			uk, client, group, status, pid string
			expires                        int64
			configured                     bool
		)

		if err := rows.Scan(&uk, &client, &group, &status, &expires, &pid, &configured); err != nil {
			return err
		}

		i, ok := index[[2]string{uk, client}]
		if !ok {
			return nil
		}

		g, err := sip.ParseURI(group)
		if err != nil {
			bad = append(bad, [2]string{uk, client})
			return nil
		}

		r := &out[i]
		r.Groups = append(r.Groups, affiliation.Group{
			ID: g, Status: affiliation.Status(status), Expires: time.UnixMilli(expires), Configured: configured,
		})
		r.PIDs = append(r.PIDs, pid)

		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	out = slices.DeleteFunc(out, func(r affiliation.Record) bool {
		return slices.Contains(bad, [2]string{settings.Key(r.MCPTTID), r.ClientID})
	})

	return out, bad, nil
}

func uriString(u sip.URI) string {
	if u.Scheme == "" {
		return ""
	}

	return u.String()
}

func parseURI(s string) (sip.URI, error) {
	if s == "" {
		return sip.URI{}, nil
	}

	return sip.ParseURI(s)
}
