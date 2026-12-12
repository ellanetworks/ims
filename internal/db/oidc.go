package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/encryption"
)

type OIDC struct {
	Enabled              bool
	ExternalURL          string
	Issuer               string
	ClientID             string
	ClientSecret         string
	ClientSecretLocked   bool
	DisplayName          string
	Scopes               []string
	SessionLifetime      time.Duration
	TrustUnverifiedEmail bool
	CACertificate        string
	GroupsClaim          string
	GroupRoles           []GroupRole
}

type GroupRole struct {
	Group string
	Role  Role
}

func (d *DB) GetOIDC(ctx context.Context) (_ OIDC, err error) {
	ctx, done := d.observe(ctx, "GetOIDC", poolRead)
	defer done(&err)

	var (
		o        OIDC
		secret   []byte
		scopes   string
		lifetime int64
	)

	if err := d.reader().QueryRowContext(ctx, `SELECT enabled, external_url, issuer, client_id, client_secret,
		display_name, scopes, session_lifetime, trust_unverified_email, ca_certificate, groups_claim
		FROM oidc WHERE id = 1`).Scan(&o.Enabled, &o.ExternalURL, &o.Issuer, &o.ClientID, &secret,
		&o.DisplayName, &scopes, &lifetime, &o.TrustUnverifiedEmail, &o.CACertificate, &o.GroupsClaim); err != nil {
		return OIDC{}, fmt.Errorf("get OIDC: %w", err)
	}

	if len(secret) > 0 {
		plaintext, err := d.openSecret(secret, clientSecretAt)

		switch {
		case errors.Is(err, encryption.ErrLocked), errors.Is(err, encryption.ErrUnknownTerm):
			o.ClientSecretLocked = true
		case err != nil && undecryptable(err):
		case err != nil:
			return OIDC{}, fmt.Errorf("get OIDC: the client secret: %w", err)
		default:
			o.ClientSecret = string(plaintext)
			clear(plaintext)
		}
	}

	o.Scopes = strings.Fields(scopes)
	o.SessionLifetime = time.Duration(lifetime)

	if o.GroupRoles, err = d.groupRoles(ctx); err != nil {
		return OIDC{}, err
	}

	return o, nil
}

func (d *DB) groupRoles(ctx context.Context) ([]GroupRole, error) {
	rows, err := d.reader().QueryContext(ctx, `SELECT group_name, role_id FROM oidc_group_roles ORDER BY position`)
	if err != nil {
		return nil, fmt.Errorf("get OIDC group roles: %w", err)
	}

	defer func() { _ = rows.Close() }()

	groupRoles := []GroupRole{}

	for rows.Next() {
		var g GroupRole
		if err := rows.Scan(&g.Group, &g.Role); err != nil {
			return nil, fmt.Errorf("get OIDC group roles: %w", err)
		}

		groupRoles = append(groupRoles, g)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("get OIDC group roles: %w", err)
	}

	return groupRoles, nil
}

type updateOIDC struct {
	OIDC
	SealedClientSecret []byte
}

func (d *DB) UpdateOIDC(ctx context.Context, o OIDC) (err error) {
	ctx, done := d.observe(ctx, "UpdateOIDC", poolWrite)
	defer done(&err)

	p := updateOIDC{OIDC: o}
	p.ClientSecret, p.ClientSecretLocked = "", false

	if o.ClientSecret != "" {
		if p.SealedClientSecret, err = d.sealSecret([]byte(o.ClientSecret), clientSecretAt); err != nil {
			return fmt.Errorf("update OIDC: %w", err)
		}
	}

	_, err = run[struct{}](ctx, d, cmdUpdateOIDC, "update OIDC", p)

	return err
}

func applyUpdateOIDC(a *applyCtx, p updateOIDC) (struct{}, error) {
	o := p.OIDC

	if p.ClientSecret != "" {
		return struct{}{}, fmt.Errorf("%w: a plaintext OIDC client secret", ErrInvalid)
	}

	if err := requireSealed(a.ctx, a.tx, p.SealedClientSecret); err != nil {
		return struct{}{}, err
	}

	var issuer string
	if err := a.tx.QueryRowContext(a.ctx, `SELECT issuer FROM oidc WHERE id = 1`).Scan(&issuer); err != nil {
		return struct{}{}, err
	}

	if _, err := a.tx.ExecContext(a.ctx, `UPDATE oidc SET enabled = ?, external_url = ?, issuer = ?, client_id = ?,
		client_secret = ?, display_name = ?, scopes = ?, session_lifetime = ?, trust_unverified_email = ?,
		ca_certificate = ?, groups_claim = ? WHERE id = 1`, o.Enabled, o.ExternalURL, o.Issuer, o.ClientID,
		p.SealedClientSecret, o.DisplayName, strings.Join(o.Scopes, " "), int64(o.SessionLifetime),
		o.TrustUnverifiedEmail, o.CACertificate, o.GroupsClaim); err != nil {
		return struct{}{}, err
	}

	if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM oidc_group_roles`); err != nil {
		return struct{}{}, err
	}

	for i, g := range o.GroupRoles {
		if _, err := a.tx.ExecContext(a.ctx, `INSERT INTO oidc_group_roles (position, group_name, role_id)
			VALUES (?, ?, ?)`, i+1, g.Group, g.Role); err != nil {
			return struct{}{}, err
		}
	}

	if !o.Enabled || o.Issuer != issuer {
		if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM sessions WHERE method = ?`, SessionOIDC); err != nil {
			return struct{}{}, err
		}
	}

	a.events.OIDC = true

	return struct{}{}, nil
}

func init() {
	register(cmdUpdateOIDC, handle(applyUpdateOIDC))
}
