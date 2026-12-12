package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/ellanetworks/ims/internal/mcptt/settings"
)

const mcpttSignInSchema = 6

func getMCPTTSignIn(ctx context.Context, tx *sql.Tx, schema int) (settings.SignIn, error) {
	if schema < mcpttSignInSchema {
		return settings.SignIn{}, nil
	}

	var (
		s         settings.SignIn
		clientIDs string
	)

	if err := tx.QueryRowContext(ctx, `SELECT enabled, issuer, client_ids, audience, ca_certificate FROM mcptt_sign_in
		WHERE id = 1`).Scan(&s.Enabled, &s.Issuer, &clientIDs, &s.Audience, &s.CACertificate); err != nil {
		return settings.SignIn{}, fmt.Errorf("get MCPTT sign-in: %w", err)
	}

	if err := json.Unmarshal([]byte(clientIDs), &s.ClientIDs); err != nil {
		return settings.SignIn{}, fmt.Errorf("get MCPTT sign-in: client IDs: %w", err)
	}

	if len(s.ClientIDs) == 0 {
		s.ClientIDs = nil
	}

	return s, nil
}

func (d *DB) UpdateMCPTTSignIn(ctx context.Context, s settings.SignIn) (err error) {
	ctx, done := d.observe(ctx, "UpdateMCPTTSignIn", poolWrite)
	defer done(&err)

	_, err = run[struct{}](ctx, d, cmdUpdateMCPTTSignIn, "update MCPTT sign-in", s)

	return err
}

func applyUpdateMCPTTSignIn(a *applyCtx, s settings.SignIn) (struct{}, error) {
	ids := s.ClientIDs
	if ids == nil {
		ids = []string{}
	}

	clientIDs, err := json.Marshal(ids)
	if err != nil {
		return struct{}{}, err
	}

	res, err := a.tx.ExecContext(a.ctx, `UPDATE mcptt_sign_in SET enabled = ?, issuer = ?, client_ids = ?, audience = ?,
		ca_certificate = ? WHERE id = 1`, s.Enabled, s.Issuer, string(clientIDs), s.Audience, s.CACertificate)
	if err == nil {
		err = checkAffected(res)
	}

	if err == nil {
		a.events.MCPTT = true
	}

	return struct{}{}, err
}

func init() {
	register(cmdUpdateMCPTTSignIn, handle(applyUpdateMCPTTSignIn))
}
