package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mattn/go-sqlite3"
)

func cachedStmts(t *testing.T, writer *sql.DB) int {
	t.Helper()

	conn, err := writer.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = conn.Close() }()

	var n int

	if err := conn.Raw(func(dc any) error {
		c, ok := dc.(*cachingConn)
		if !ok {
			t.Fatalf("writer connection is %T", dc)
		}

		n = c.stmts.len()

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return n
}

func writers(d *DB) map[string]*sql.DB {
	return map[string]*sql.DB{"writer": d.writer, "local": d.local, "sip writer": d.sipMessages.writer}
}

func refusedByAuthorizer(err error) bool {
	var serr sqlite3.Error
	return errors.As(err, &serr) && serr.Code == sqlite3.ErrAuth
}

func TestForeignKeyPragmasRefused(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	pragmas := []string{
		"PRAGMA foreign_keys = OFF",
		"PRAGMA foreign_keys = ''",
		"PRAGMA foreign_keys",
		"pragma Foreign_Keys = 0",
		"PRAGMA main.foreign_keys = OFF",
		"PRAGMA defer_foreign_keys = ON",
		"PRAGMA DEFER_FOREIGN_KEYS",
	}

	conns := map[string]*sql.DB{
		"writer":           d.writer,
		"reader":           d.reader(),
		"checkpointer":     d.checkpoints.conn,
		"local":            d.local,
		"local reader":     d.localRead,
		"sip writer":       d.sipMessages.writer,
		"sip reader":       d.sipMessages.reader,
		"sip checkpointer": d.sipMessages.checkpoints.conn,
	}

	for name, conn := range conns {
		for _, pragma := range pragmas {
			if _, err := conn.ExecContext(ctx, pragma); !refusedByAuthorizer(err) {
				t.Errorf("%s: %q: err = %v, want an authorization error", name, pragma, err)
			}

			if s, err := conn.PrepareContext(ctx, pragma); !refusedByAuthorizer(err) {
				if s != nil {
					_ = s.Close()
				}

				t.Errorf("%s: preparing %q: err = %v, want an authorization error", name, pragma, err)
			}
		}
	}
}

func TestForeignKeyPragmaInMultiStatementRefused(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	for name, w := range writers(d) {
		if _, err := w.ExecContext(ctx, "SELECT 1; PRAGMA foreign_keys = OFF"); !refusedByAuthorizer(err) {
			t.Errorf("%s: err = %v, want an authorization error", name, err)
		}
	}
}

func TestCachedWriteEnforcesForeignKeys(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	for name, w := range writers(d) {
		if _, err := w.ExecContext(ctx, `CREATE TABLE fk_parent (id INTEGER PRIMARY KEY);
			CREATE TABLE fk_child (parent INTEGER NOT NULL REFERENCES fk_parent (id) ON DELETE RESTRICT);
			INSERT INTO fk_parent (id) VALUES (1)`); err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		insert := "INSERT INTO fk_child (parent) VALUES (?)"
		before := cachedStmts(t, w)

		if _, err := w.ExecContext(ctx, insert, 1); err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if got := cachedStmts(t, w); got != before+1 {
			t.Fatalf("%s: cached statements = %d, want %d", name, got, before+1)
		}

		for range 2 {
			_, err := w.ExecContext(ctx, insert, 99)
			if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
				t.Fatalf("%s: insert with a missing parent: err = %v, want a foreign key failure", name, err)
			}

			if _, err := w.ExecContext(ctx, insert, 1); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}

		del := "DELETE FROM fk_parent WHERE id = ?"
		for range 2 {
			_, err := w.ExecContext(ctx, del, 1)
			if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
				t.Fatalf("%s: delete of a referenced parent: err = %v, want a foreign key failure", name, err)
			}
		}
	}
}

func TestWriterCachesStatements(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	for name, w := range writers(d) {
		if _, err := w.ExecContext(ctx, "CREATE TABLE probe (id INTEGER PRIMARY KEY, v INTEGER)"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		before := cachedStmts(t, w)

		for i := range 5 {
			if _, err := w.ExecContext(ctx, "INSERT INTO probe (v) VALUES (?)", i); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}

		if got := cachedStmts(t, w); got != before+1 {
			t.Fatalf("%s: after repeated inserts: cached statements = %d, want %d", name, got, before+1)
		}

		for range 3 {
			var id int64
			if err := w.QueryRowContext(ctx, "INSERT INTO probe (v) VALUES (?) RETURNING id", 9).Scan(&id); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}

		if got := cachedStmts(t, w); got != before+2 {
			t.Fatalf("%s: after RETURNING inserts: cached statements = %d, want %d", name, got, before+2)
		}

		for _, q := range []string{
			"PRAGMA busy_timeout = 1000",
			"PRAGMA busy_timeout",
			"INSERT INTO probe (v) VALUES (101); INSERT INTO probe (v) VALUES (102)",
			"-- comment\nINSERT INTO probe (v) VALUES (103)",
		} {
			if _, err := w.ExecContext(ctx, q); err != nil {
				t.Fatalf("%s: %q: %v", name, q, err)
			}
		}

		if got := cachedStmts(t, w); got != before+2 {
			t.Fatalf("%s: after uncacheable statements: cached statements = %d, want %d", name, got, before+2)
		}

		var n int
		if err := w.QueryRowContext(ctx, "SELECT count(*) FROM probe WHERE v IN (101, 102, 103)").Scan(&n); err != nil || n != 3 {
			t.Fatalf("%s: multi-statement exec ran %d of 3 inserts, %v", name, n, err)
		}
	}
}

func TestWriterPragmaTakesEffectEachTime(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	conn, err := d.writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = conn.Close() }()

	for range 3 {
		for _, want := range []int{100, 5000} {
			if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", want)); err != nil {
				t.Fatal(err)
			}

			var got int
			if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&got); err != nil || got != want {
				t.Fatalf("busy_timeout = %d, %v, want %d", got, err, want)
			}
		}
	}
}

func TestWriterReusesQueryWhileRowsOpen(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	if _, err := d.writer.ExecContext(ctx, "CREATE TABLE probe (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}

	for range 3 {
		if _, err := d.writer.ExecContext(ctx, "INSERT INTO probe DEFAULT VALUES"); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := d.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = tx.Rollback() }()

	query := "SELECT id FROM probe WHERE id >= ? ORDER BY id"

	rows, err := tx.QueryContext(ctx, query, 1)
	if err != nil {
		t.Fatal(err)
	}

	var outer, inner int

	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}

		outer++

		var first int
		if err := tx.QueryRowContext(ctx, query, id).Scan(&first); err != nil || first != id {
			t.Fatalf("nested query = %d, %v, want %d", first, err, id)
		}

		inner++
	}

	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}

	if outer != 3 || inner != 3 {
		t.Fatalf("outer %d, inner %d rows, want 3 and 3", outer, inner)
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestWriterRejectsWrongArgumentCount(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	if _, err := d.writer.ExecContext(ctx, "CREATE TABLE probe (a INTEGER, b INTEGER)"); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]any{{1}, {1, 2, 3}} {
		if _, err := d.writer.ExecContext(ctx, "INSERT INTO probe (a, b) VALUES (?, ?)", args...); err == nil {
			t.Fatalf("insert with %d arguments succeeded", len(args))
		}
	}

	var n int
	if err := d.writer.QueryRowContext(ctx, "SELECT count(*) FROM probe").Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows = %d, %v, want 0", n, err)
	}
}

func TestWriterCacheEvictsOldest(t *testing.T) {
	c := newStmtCache(2)

	ctx := context.Background()
	d := openTestDB(t)

	conn, err := d.writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = conn.Close() }()

	if err := conn.Raw(func(dc any) error {
		raw := dc.(*cachingConn).SQLiteConn

		prepare := func(q string) *sqlite3.SQLiteStmt {
			s, err := raw.Prepare(q)
			if err != nil {
				t.Fatal(err)
			}

			return s.(*sqlite3.SQLiteStmt)
		}

		c.put("SELECT 1", prepare("SELECT 1"))
		c.put("SELECT 2", prepare("SELECT 2"))
		c.put("SELECT 3", prepare("SELECT 3"))

		if c.len() != 2 || c.take("SELECT 1") != nil {
			t.Fatalf("cache kept the oldest statement")
		}

		if s := c.take("SELECT 3"); s == nil {
			t.Fatal("newest statement evicted")
		} else {
			_ = s.Close()
		}

		c.close()

		if c.len() != 0 {
			t.Fatal("close left statements cached")
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
