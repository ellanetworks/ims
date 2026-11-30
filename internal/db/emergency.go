package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/ellanetworks/ims/internal/settings"
)

const emergencySchema = 4

func emergencySettings(ctx context.Context, q querier, schema int) (settings.Emergency, error) {
	if schema < emergencySchema {
		return settings.DefaultEmergency(), nil
	}

	var e settings.Emergency

	if err := q.QueryRowContext(ctx, `SELECT enabled, reason, registration_expires FROM emergency WHERE id = 1`).Scan(
		&e.Enabled, &e.Reason, &e.RegistrationExpires); err != nil {
		return settings.Emergency{}, fmt.Errorf("get emergency settings: %w", err)
	}

	err := queryEach(ctx, q, "get emergency service URNs", `SELECT urn FROM emergency_service_urns ORDER BY position`,
		func(rows *sql.Rows) error {
			var urn string
			if err := rows.Scan(&urn); err != nil {
				return err
			}

			e.ServiceURNs = append(e.ServiceURNs, urn)

			return nil
		})
	if err != nil {
		return settings.Emergency{}, err
	}

	err = queryEach(ctx, q, "get emergency numbers", `SELECT number, urn, action FROM emergency_numbers ORDER BY position`,
		func(rows *sql.Rows) error {
			var (
				n      settings.EmergencyNumber
				action string
			)

			if err := rows.Scan(&n.Number, &n.ServiceURN, &action); err != nil {
				return err
			}

			n.Action = settings.EmergencyAction(action)
			e.Numbers = append(e.Numbers, n)

			return nil
		})
	if err != nil {
		return settings.Emergency{}, err
	}

	return e, nil
}

func (d *DB) UpdateEmergency(ctx context.Context, e settings.Emergency) (err error) {
	ctx, done := d.observe(ctx, "UpdateEmergency", poolWrite)
	defer done(&err)

	return submitSettings(ctx, d, cmdUpdateEmergency, e, "update emergency settings")
}

func applyUpdateEmergency(a *applyCtx, e settings.Emergency) (struct{}, error) {
	return settingsChanged(a, putEmergency(a.ctx, a.tx, e))
}

func putEmergency(ctx context.Context, tx *sql.Tx, e settings.Emergency) error {
	if _, err := tx.ExecContext(ctx, `UPDATE emergency SET enabled = ?, reason = ?, registration_expires = ?
		WHERE id = 1`, e.Enabled, e.Reason, e.RegistrationExpires); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM emergency_numbers`); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM emergency_service_urns`); err != nil {
		return err
	}

	for i, urn := range e.ServiceURNs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO emergency_service_urns (urn, position) VALUES (?, ?)`, urn,
			i+1); err != nil {
			return err
		}
	}

	for i, n := range e.Numbers {
		if _, err := tx.ExecContext(ctx, `INSERT INTO emergency_numbers (number, urn, action, position)
			VALUES (?, ?, ?, ?)`, n.Number, n.ServiceURN, string(n.Action), i+1); err != nil {
			return err
		}
	}

	return nil
}

func init() {
	register(cmdUpdateEmergency, handle(applyUpdateEmergency))
}
