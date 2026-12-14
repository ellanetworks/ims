package db

import (
	"context"
	"database/sql"
	"errors"
	"math"
)

var newestScanRows = 2000

type newestFirst struct {
	table, index, at string
	partial          string
	after            sql.NullInt64
	before           int64
	match            string
	matchArgs        []any
}

func (n newestFirst) chunks(ctx context.Context, q querier, fn func(from string, args []any) (bool, error)) error {
	from := n.table + ` INDEXED BY ` + n.index + ` WHERE ` + n.partial + ` AND (` + n.at + `, id) < (?, ?)`
	at, id := n.before, int64(math.MinInt64)

	for {
		bound, boundArgs := from, []any{at, id}
		if n.after.Valid {
			bound, boundArgs = from+` AND `+n.at+` >= ?`, append(boundArgs, n.after.Int64)
		}

		var lowAt, lowID int64

		err := q.QueryRowContext(ctx, `SELECT `+n.at+`, id FROM `+bound+` ORDER BY `+n.at+` DESC, id DESC LIMIT 1 OFFSET ?`,
			append(boundArgs, newestScanRows-1)...).Scan(&lowAt, &lowID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		last := err != nil
		if !last {
			bound, boundArgs = from+` AND (`+n.at+`, id) >= (?, ?)`, []any{at, id, lowAt, lowID}
		}

		more, err := fn(bound+` AND (`+n.match+`)`, append(boundArgs, n.matchArgs...))
		if err != nil || !more || last {
			return err
		}

		at, id = lowAt, lowID
	}
}

func (n newestFirst) page(ctx context.Context, q querier, offset, limit int, total bool) ([]any, int, error) {
	var ids []any

	seen := 0

	err := n.chunks(ctx, q, func(from string, args []any) (bool, error) {
		var count int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+from, args...).Scan(&count); err != nil {
			return false, err
		}

		if want := limit - len(ids); want > 0 && seen+count > offset {
			rows, err := q.QueryContext(ctx, `SELECT id FROM `+from+` ORDER BY `+n.at+` DESC, id DESC LIMIT ? OFFSET ?`,
				append(args, want, max(0, offset-seen))...)
			if err != nil {
				return false, err
			}

			ids, err = appendIDs(ids, rows)
			if err != nil {
				return false, err
			}
		}

		seen += count

		return total || len(ids) < limit, nil
	})

	return ids, seen, err
}

func appendIDs(ids []any, rows *sql.Rows) ([]any, error) {
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}

		ids = append(ids, id)
	}

	return ids, rows.Err()
}
