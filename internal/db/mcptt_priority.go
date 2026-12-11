package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	mcpttsettings "github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/sip"
)

// TS 24.379 annex G.2
type MCPTTGroupPriority struct {
	Group       string
	NodeID      string
	EmergencyBy []string
	StartedAt   time.Time
	ExpiresAt   time.Time
}

type putMCPTTGroupPriority struct {
	Group       string   `json:"group"`
	NodeID      string   `json:"node_id"`
	EmergencyBy []string `json:"emergency_by"`
	StartedAt   int64    `json:"started_at"`
	ExpiresAt   int64    `json:"expires_at"`
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.379 clause 10.1.1.4.7
func (d *DB) PutMCPTTGroupPriority(ctx context.Context, p MCPTTGroupPriority) (err error) {
	ctx, done := d.observe(ctx, "PutMCPTTGroupPriority", poolWrite)
	defer done(&err)

	_, err = run[struct{}](ctx, d, cmdPutMCPTTGroupPriority, "save the MCPTT group priority", putMCPTTGroupPriority{
		Group: p.Group, NodeID: p.NodeID, EmergencyBy: nonNilList(p.EmergencyBy), StartedAt: p.StartedAt.UnixNano(),
		ExpiresAt: p.ExpiresAt.UnixNano(),
	})

	return err
}

func applyPutMCPTTGroupPriority(a *applyCtx, p putMCPTTGroupPriority) (struct{}, error) {
	gk, err := groupKey(p.Group)
	if err != nil {
		return struct{}{}, err
	}

	by, err := json.Marshal(p.EmergencyBy)
	if err != nil {
		return struct{}{}, err
	}

	_, err = a.tx.ExecContext(a.ctx, `INSERT INTO mcptt_group_priority (group_key, group_uri, node_id, emergency_by, started_at,
		expires_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (group_key) DO UPDATE SET group_uri = excluded.group_uri,
		node_id = excluded.node_id, emergency_by = excluded.emergency_by, started_at = excluded.started_at,
		expires_at = excluded.expires_at`, gk, p.Group, p.NodeID, string(by), p.StartedAt, p.ExpiresAt)

	return struct{}{}, err
}

// TS 24.379 clause 10.1.1.4.7
// TS 24.379 clause 6.3.3.1.16
func (d *DB) DeleteMCPTTGroupPriority(ctx context.Context, group sip.URI) (err error) {
	ctx, done := d.observe(ctx, "DeleteMCPTTGroupPriority", poolWrite)
	defer done(&err)

	_, err = run[struct{}](ctx, d, cmdDeleteMCPTTGroupPriority, "clear the MCPTT group priority", group.String())

	return err
}

func applyDeleteMCPTTGroupPriority(a *applyCtx, group string) (struct{}, error) {
	gk, err := groupKey(group)
	if err != nil {
		return struct{}{}, err
	}

	_, err = a.tx.ExecContext(a.ctx, `DELETE FROM mcptt_group_priority WHERE group_key = ?`, gk)

	return struct{}{}, err
}

func groupKey(group string) (string, error) {
	u, err := sip.ParseURI(group)
	if err != nil {
		return "", fmt.Errorf("%w: group %q: %w", ErrInvalid, group, err)
	}

	gk := mcpttsettings.Key(u)
	if gk == "" {
		return "", fmt.Errorf("%w: group %q", ErrInvalid, group)
	}

	return gk, nil
}

func (d *DB) MCPTTGroupPriority(ctx context.Context, group sip.URI) (_ MCPTTGroupPriority, err error) {
	ctx, done := d.observe(ctx, "MCPTTGroupPriority", poolRead)
	defer done(&err)

	if d.Schema() < mcpttEmergencySchema {
		return MCPTTGroupPriority{}, fmt.Errorf("MCPTT group priority: %w", ErrNotFound)
	}

	ps, err := d.groupPriorities(ctx, `WHERE group_key = ?`, mcpttsettings.Key(group))
	if err != nil {
		return MCPTTGroupPriority{}, err
	}

	if len(ps) == 0 {
		return MCPTTGroupPriority{}, fmt.Errorf("MCPTT group priority %s: %w", group, ErrNotFound)
	}

	return ps[0], nil
}

func (d *DB) MCPTTGroupPriorities(ctx context.Context) (_ []MCPTTGroupPriority, err error) {
	ctx, done := d.observe(ctx, "MCPTTGroupPriorities", poolRead)
	defer done(&err)

	if d.Schema() < mcpttEmergencySchema {
		return nil, nil
	}

	return d.groupPriorities(ctx, ``)
}

func (d *DB) groupPriorities(ctx context.Context, where string, args ...any) ([]MCPTTGroupPriority, error) {
	rows, err := d.reader().QueryContext(ctx, `SELECT group_uri, node_id, emergency_by, started_at, expires_at
		FROM mcptt_group_priority `+where+` ORDER BY group_key`, args...)
	if err != nil {
		return nil, fmt.Errorf("get MCPTT group priorities: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []MCPTTGroupPriority

	for rows.Next() {
		var (
			p                MCPTTGroupPriority
			by               string
			started, expires int64
		)

		if err := rows.Scan(&p.Group, &p.NodeID, &by, &started, &expires); err != nil {
			return nil, fmt.Errorf("get MCPTT group priorities: %w", err)
		}

		if err := json.Unmarshal([]byte(by), &p.EmergencyBy); err != nil {
			return nil, fmt.Errorf("get MCPTT group priorities: %w", err)
		}

		p.StartedAt, p.ExpiresAt = time.Unix(0, started).UTC(), time.Unix(0, expires).UTC()
		out = append(out, p)
	}

	if err := rows.Err(); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	return out, nil
}

func init() {
	register(cmdPutMCPTTGroupPriority, handle(applyPutMCPTTGroupPriority))
	register(cmdDeleteMCPTTGroupPriority, handle(applyDeleteMCPTTGroupPriority))
}
