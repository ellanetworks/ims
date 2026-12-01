package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/ellanetworks/ims/internal/settings"
)

type areaColumns struct {
	rat, mcc, mnc, identity sql.NullString
}

func (c areaColumns) cell() *settings.Cell {
	if !c.identity.Valid {
		return nil
	}

	return &settings.Cell{
		RAT: settings.RAT(c.rat.String), PLMN: settings.PLMN{MCC: c.mcc.String, MNC: c.mnc.String}, Identity: c.identity.String,
	}
}

func columnsOf(cell *settings.Cell) areaColumns {
	if cell == nil {
		return areaColumns{}
	}

	return areaColumns{
		rat: nullableString(string(cell.RAT)), mcc: nullableString(cell.PLMN.MCC), mnc: nullableString(cell.PLMN.MNC),
		identity: nullableString(cell.Identity),
	}
}

func emergencyRoutes(ctx context.Context, q querier, schema int) ([]settings.EmergencyRoute, error) {
	if schema < emergencySchema {
		return nil, nil
	}

	var (
		routes []settings.EmergencyRoute
		index  = map[string]int{}
	)

	err := queryEach(ctx, q, "get emergency routes", `SELECT id, name, rat, mcc, mnc, cell_identity, request_uri,
		number FROM emergency_routes ORDER BY id`, func(rows *sql.Rows) error {
		var (
			r          settings.EmergencyRoute
			a          areaColumns
			requestURI string
		)

		if err := rows.Scan(&r.ID, &r.Name, &a.rat, &a.mcc, &a.mnc, &a.identity, &requestURI,
			&r.Number); err != nil {
			return err
		}

		r.Cell, r.RequestURI = a.cell(), settings.EmergencyRequestURI(requestURI)
		index[r.ID] = len(routes)
		routes = append(routes, r)

		return nil
	})
	if err != nil {
		return nil, err
	}

	err = queryEach(ctx, q, "get emergency route trunks", `SELECT route_id, trunk_id FROM emergency_route_trunks
		ORDER BY route_id, position`, func(rows *sql.Rows) error {
		var routeID, trunkID string

		if err := rows.Scan(&routeID, &trunkID); err != nil {
			return err
		}

		i, ok := index[routeID]
		if !ok {
			return fmt.Errorf("a trunk of no emergency route: %s", routeID)
		}

		routes[i].Trunks = append(routes[i].Trunks, trunkID)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return routes, nil
}

func (d *DB) CreateEmergencyRoute(ctx context.Context, r settings.EmergencyRoute) (err error) {
	ctx, done := d.observe(ctx, "CreateEmergencyRoute", poolWrite)
	defer done(&err)

	return submitSettings(ctx, d, cmdCreateEmergencyRoute, r, "create emergency route")
}

func applyCreateEmergencyRoute(a *applyCtx, r settings.EmergencyRoute) (struct{}, error) {
	c := columnsOf(r.Cell)

	if _, err := a.tx.ExecContext(a.ctx, `INSERT INTO emergency_routes (id, name, rat, mcc, mnc, cell_identity,
		request_uri, number) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.Name, c.rat, c.mcc, c.mnc, c.identity,
		string(r.RequestURI), r.Number); err != nil {
		return struct{}{}, err
	}

	return settingsChanged(a, putEmergencyRouteTrunks(a.ctx, a.tx, r))
}

func (d *DB) UpdateEmergencyRoute(ctx context.Context, r settings.EmergencyRoute) (err error) {
	ctx, done := d.observe(ctx, "UpdateEmergencyRoute", poolWrite)
	defer done(&err)

	return submitSettings(ctx, d, cmdUpdateEmergencyRoute, r, "update emergency route")
}

func applyUpdateEmergencyRoute(a *applyCtx, r settings.EmergencyRoute) (struct{}, error) {
	c := columnsOf(r.Cell)

	res, err := a.tx.ExecContext(a.ctx, `UPDATE emergency_routes SET name = ?, rat = ?, mcc = ?, mnc = ?,
		cell_identity = ?, request_uri = ?, number = ? WHERE id = ?`, r.Name, c.rat, c.mcc, c.mnc, c.identity,
		string(r.RequestURI), r.Number, r.ID)
	if err != nil {
		return struct{}{}, err
	}

	if err := checkAffected(res); err != nil {
		return struct{}{}, err
	}

	if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM emergency_route_trunks WHERE route_id = ?`, r.ID); err != nil {
		return struct{}{}, err
	}

	return settingsChanged(a, putEmergencyRouteTrunks(a.ctx, a.tx, r))
}

func putEmergencyRouteTrunks(ctx context.Context, tx *sql.Tx, r settings.EmergencyRoute) error {
	for i, id := range r.Trunks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO emergency_route_trunks (route_id, position, trunk_id)
			VALUES (?, ?, ?)`, r.ID, i, id); err != nil {
			return err
		}
	}

	return nil
}

func (d *DB) DeleteEmergencyRoute(ctx context.Context, id string) (err error) {
	ctx, done := d.observe(ctx, "DeleteEmergencyRoute", poolWrite)
	defer done(&err)

	return submitSettings(ctx, d, cmdDeleteEmergencyRoute, id, "delete emergency route")
}

func applyDeleteEmergencyRoute(a *applyCtx, id string) (struct{}, error) {
	return settingsChanged(a, affected(a.tx.ExecContext(a.ctx, `DELETE FROM emergency_routes WHERE id = ?`, id)))
}
