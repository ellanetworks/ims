package db

import (
	"context"
	"database/sql"
	"time"

	"github.com/ellanetworks/ims/internal/settings"
)

func cellLocations(ctx context.Context, q querier, schema int) ([]settings.CellLocation, error) {
	if schema < emergencySchema {
		return nil, nil
	}

	var out []settings.CellLocation

	err := queryEach(ctx, q, "get cell locations", `SELECT id, rat, mcc, mnc, cell_identity, latitude, longitude,
		radius_m, country, a1, a3, rd, hno, pc, bld, flr, unit, room, civic_validated_at, updated_at FROM cell_locations
		ORDER BY id`, func(rows *sql.Rows) error {
		var (
			l           settings.CellLocation
			rat         string
			validatedAt sql.NullInt64
			updatedAt   int64
		)

		c := &l.Civic

		if err := rows.Scan(&l.ID, &rat, &l.Cell.PLMN.MCC, &l.Cell.PLMN.MNC, &l.Cell.Identity, &l.Latitude,
			&l.Longitude, &l.Radius, &c.Country, &c.A1, &c.A3, &c.RD, &c.HNO, &c.PC, &c.BLD, &c.FLR, &c.UNIT, &c.ROOM,
			&validatedAt, &updatedAt); err != nil {
			return err
		}

		l.Cell.RAT, l.UpdatedAt = settings.RAT(rat), time.Unix(0, updatedAt).UTC()

		if validatedAt.Valid {
			t := time.Unix(0, validatedAt.Int64).UTC()
			l.CivicValidatedAt = &t
		}

		out = append(out, l)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return out, nil
}

func (d *DB) PutCellLocation(ctx context.Context, l settings.CellLocation) (err error) {
	ctx, done := d.observe(ctx, "PutCellLocation", poolWrite)
	defer done(&err)

	return submitSettings(ctx, d, cmdPutCellLocation, l, "save cell location")
}

func applyPutCellLocation(a *applyCtx, l settings.CellLocation) (struct{}, error) {
	var (
		c           = l.Civic
		validatedAt sql.NullInt64
	)

	if l.CivicValidatedAt != nil {
		validatedAt = sql.NullInt64{Int64: l.CivicValidatedAt.UnixNano(), Valid: true}
	}

	_, err := a.tx.ExecContext(a.ctx, `INSERT INTO cell_locations (id, rat, mcc, mnc, cell_identity, latitude, longitude,
		radius_m, country, a1, a3, rd, hno, pc, bld, flr, unit, room, civic_validated_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO UPDATE SET rat = excluded.rat,
		mcc = excluded.mcc, mnc = excluded.mnc, cell_identity = excluded.cell_identity, latitude = excluded.latitude,
		longitude = excluded.longitude, radius_m = excluded.radius_m, country = excluded.country, a1 = excluded.a1,
		a3 = excluded.a3, rd = excluded.rd, hno = excluded.hno, pc = excluded.pc, bld = excluded.bld, flr = excluded.flr,
		unit = excluded.unit, room = excluded.room, civic_validated_at = excluded.civic_validated_at,
		updated_at = excluded.updated_at`, l.ID, string(l.Cell.RAT), l.Cell.PLMN.MCC, l.Cell.PLMN.MNC, l.Cell.Identity,
		l.Latitude, l.Longitude, l.Radius, c.Country, c.A1, c.A3, c.RD, c.HNO, c.PC, c.BLD, c.FLR, c.UNIT, c.ROOM,
		validatedAt, l.UpdatedAt.UnixNano())

	return settingsChanged(a, err)
}

func (d *DB) DeleteCellLocation(ctx context.Context, id string) (err error) {
	ctx, done := d.observe(ctx, "DeleteCellLocation", poolWrite)
	defer done(&err)

	return submitSettings(ctx, d, cmdDeleteCellLocation, id, "delete cell location")
}

func applyDeleteCellLocation(a *applyCtx, id string) (struct{}, error) {
	return settingsChanged(a, affected(a.tx.ExecContext(a.ctx, `DELETE FROM cell_locations WHERE id = ?`, id)))
}
