package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	sipMessagesFile       = "sip_messages.db"
	sipMessagesReadConns  = 2
	sipMessagesPruneRows  = 5000
	sipMessagesVacuumStep = 512
	sipMessagesWALLimit   = 32 << 20
	poolSIPMessages       = "sip_messages"
)

type SIPDirection string

const (
	SIPReceived SIPDirection = "received"
	SIPSent     SIPDirection = "sent"
)

type SIPMessage struct {
	ID         int64
	Timestamp  time.Time
	Direction  SIPDirection
	Role       string
	Transport  string
	Local      netip.AddrPort
	Remote     netip.AddrPort
	TrunkID    string
	Method     string
	Status     int
	Reason     string
	CallID     string
	ICID       string
	From       string
	To         string
	RequestURI string
	Asserted   string
	IMPI       string
	Raw        []byte
}

type SIPMessageFilter struct {
	Start, End time.Time
	CallID     string
	Search     string
	Method     string
	StatusMin  int
	StatusMax  int
	Role       string
	Direction  SIPDirection
}

var sipMessageMigrations = []string{
	`CREATE TABLE sip_messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		timestamp INTEGER NOT NULL,
		direction TEXT NOT NULL CHECK (direction IN ('received', 'sent')),
		role TEXT NOT NULL,
		transport TEXT NOT NULL CHECK (transport IN ('udp', 'tcp', 'tls')),
		local TEXT NOT NULL,
		remote TEXT NOT NULL,
		trunk_id TEXT,
		method TEXT NOT NULL,
		status INTEGER CHECK (status IS NULL OR status BETWEEN 100 AND 699),
		reason TEXT CHECK ((reason IS NULL) OR (status IS NOT NULL)),
		call_id TEXT NOT NULL,
		icid TEXT,
		from_uri TEXT,
		to_uri TEXT,
		request_uri TEXT,
		asserted TEXT,
		impi TEXT
	);
	CREATE TABLE sip_message_bodies (
		id INTEGER PRIMARY KEY REFERENCES sip_messages (id) ON DELETE CASCADE,
		raw BLOB NOT NULL
	);
	CREATE INDEX sip_messages_timestamp ON sip_messages (timestamp, id);
	CREATE INDEX sip_messages_call_id ON sip_messages (call_id, timestamp);`,
}

var errSIPMessagesClosed = errors.New("the SIP message store is closed")

type sipMessageStore struct {
	path        string
	mu          sync.RWMutex
	writer      *sql.DB
	reader      *sql.DB
	checkpoints *checkpointer
}

func openSIPMessages(ctx context.Context, dir string) (*sipMessageStore, error) {
	s := &sipMessageStore{path: filepath.Join(dir, sipMessagesFile)}

	err := s.open(ctx)
	if err == nil {
		return s, nil
	}

	if ctx.Err() != nil {
		return nil, err
	}

	if rerr := s.remove(); rerr != nil {
		return nil, errors.Join(err, rerr)
	}

	if err := s.open(ctx); err != nil {
		return nil, err
	}

	return s, nil
}

func (s *sipMessageStore) open(ctx context.Context) error {
	if err := restrict(s.path); err != nil {
		return fmt.Errorf("open the SIP message database: %w", err)
	}

	writer, err := sql.Open("sqlite3", dsn(s.path)+"?"+dsnParams+"&_txlock=immediate")
	if err != nil {
		return fmt.Errorf("open the SIP message database: %w", err)
	}

	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	if err := incrementalVacuum(ctx, writer); err != nil {
		_ = writer.Close()
		return fmt.Errorf("open the SIP message database: %w", err)
	}

	if err := migrateFile(ctx, writer, sipMessageMigrations, "the SIP message database"); err != nil {
		_ = writer.Close()
		return err
	}

	if _, err := writer.ExecContext(ctx, fmt.Sprintf("PRAGMA journal_size_limit = %d", sipMessagesWALLimit)); err != nil {
		_ = writer.Close()
		return fmt.Errorf("open the SIP message database: %w", err)
	}

	reader, err := sql.Open("sqlite3", dsn(s.path)+"?"+dsnParams+"&_query_only=1")
	if err != nil {
		_ = writer.Close()
		return fmt.Errorf("open the SIP message database: %w", err)
	}

	reader.SetMaxOpenConns(sipMessagesReadConns)
	reader.SetMaxIdleConns(sipMessagesReadConns)

	if err := reader.PingContext(ctx); err != nil {
		_ = writer.Close()
		_ = reader.Close()

		return fmt.Errorf("open the SIP message database: %w", err)
	}

	checkpoints, err := startCheckpointer(ctx, s.path, writer)
	if err != nil {
		_ = writer.Close()
		_ = reader.Close()

		return fmt.Errorf("open the SIP message database: %w", err)
	}

	s.writer, s.reader, s.checkpoints = writer, reader, checkpoints

	return nil
}

func incrementalVacuum(ctx context.Context, conn *sql.DB) error {
	var mode int
	if err := conn.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return err
	}

	if mode == 2 {
		return nil
	}

	if _, err := conn.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
		return err
	}

	_, err := conn.ExecContext(ctx, "VACUUM")

	return err
}

func (s *sipMessageStore) close() error {
	if s.writer == nil {
		return nil
	}

	err := errors.Join(s.checkpoints.stop(), s.reader.Close(), s.writer.Close())
	s.writer, s.reader, s.checkpoints = nil, nil, nil

	return err
}

func (s *sipMessageStore) ready() error {
	if s.writer == nil {
		return errSIPMessagesClosed
	}

	return nil
}

func (s *sipMessageStore) remove() error {
	var errs []error

	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(s.path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}

	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("remove the SIP message database: %w", err)
	}

	return nil
}

func (d *DB) InsertSIPMessages(ctx context.Context, msgs []SIPMessage) (err error) {
	ctx, done := d.observe(ctx, "InsertSIPMessages", poolSIPMessages)
	defer done(&err)

	if len(msgs) == 0 {
		return nil
	}

	s := d.sipMessages

	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := s.ready(); err != nil {
		return err
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("insert SIP messages: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `INSERT INTO sip_messages (timestamp, direction, role, transport, local,
		remote, trunk_id, method, status, reason, call_id, icid, from_uri, to_uri, request_uri, asserted, impi)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("insert SIP messages: %w", err)
	}

	defer func() { _ = stmt.Close() }()

	body, err := tx.PrepareContext(ctx, `INSERT INTO sip_message_bodies (id, raw) VALUES (?, ?)`)
	if err != nil {
		return fmt.Errorf("insert SIP messages: %w", err)
	}

	defer func() { _ = body.Close() }()

	for _, m := range msgs {
		res, err := stmt.ExecContext(ctx, m.Timestamp.UTC().UnixNano(), string(m.Direction), m.Role, m.Transport, m.Local.String(), m.Remote.String(), nullString(m.TrunkID), m.Method, nullInt(m.Status), nullString(m.Reason), m.CallID,
			nullString(m.ICID), nullString(m.From), nullString(m.To), nullString(m.RequestURI), nullString(m.Asserted),
			nullString(m.IMPI))
		if err != nil {
			return fmt.Errorf("insert SIP messages: %w", err)
		}

		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("insert SIP messages: %w", err)
		}

		if _, err := body.ExecContext(ctx, id, m.Raw); err != nil {
			return fmt.Errorf("insert SIP messages: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("insert SIP messages: %w", err)
	}

	return nil
}

const sipMessageColumns = `id, timestamp, direction, role, transport, local, remote, trunk_id, method, status,
	reason, call_id, icid, from_uri, to_uri, request_uri, asserted, impi`

func (d *DB) ListSIPMessages(ctx context.Context, f SIPMessageFilter, page, perPage int) (_ []SIPMessage, _ int, err error) {
	ctx, done := d.observe(ctx, "ListSIPMessages", poolSIPMessages)
	defer done(&err)

	s := d.sipMessages

	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := s.ready(); err != nil {
		return nil, 0, err
	}

	if f.scanned() {
		msgs, total, err := s.scan(ctx, f, page, perPage)
		if err != nil {
			return nil, 0, fmt.Errorf("list SIP messages: %w", err)
		}

		return msgs, total, nil
	}

	where, args := f.where()

	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, fmt.Errorf("list SIP messages: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var total int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sip_messages WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("list SIP messages: %w", err)
	}

	msgs, err := querySIPMessages(ctx, tx, `SELECT `+sipMessageColumns+` FROM sip_messages WHERE `+where+`
		ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?`, append(args, perPage, (page-1)*perPage)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list SIP messages: %w", err)
	}

	return msgs, total, nil
}

func (s *sipMessageStore) scan(ctx context.Context, f SIPMessageFilter, page, perPage int) ([]SIPMessage, int, error) {
	ids, total, err := f.newest().page(ctx, s.reader, (page-1)*perPage, perPage, true)
	if err != nil || len(ids) == 0 {
		return nil, total, err
	}

	msgs, err := querySIPMessages(ctx, s.reader, `SELECT `+sipMessageColumns+` FROM sip_messages WHERE id IN (`+
		placeholders(len(ids))+`) ORDER BY timestamp DESC, id DESC`, ids...)

	return msgs, total, err
}

func querySIPMessages(ctx context.Context, q querier, query string, args ...any) ([]SIPMessage, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}

	defer func() { _ = rows.Close() }()

	var msgs []SIPMessage

	for rows.Next() {
		m, err := scanSIPMessage(rows.Scan)
		if err != nil {
			return nil, err
		}

		msgs = append(msgs, m)
	}

	return msgs, rows.Err()
}

func (d *DB) GetSIPMessage(ctx context.Context, id int64) (_ SIPMessage, err error) {
	ctx, done := d.observe(ctx, "GetSIPMessage", poolSIPMessages)
	defer done(&err)

	s := d.sipMessages

	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := s.ready(); err != nil {
		return SIPMessage{}, err
	}

	var raw []byte

	m, err := scanSIPMessage(func(dest ...any) error {
		return s.reader.QueryRowContext(ctx, `SELECT `+sipMessageColumns+`, raw FROM sip_messages JOIN sip_message_bodies USING (id)
			WHERE id = ?`, id).Scan(
			append(dest, &raw)...)
	})

	switch {
	case errors.Is(err, sql.ErrNoRows):
		return SIPMessage{}, ErrNotFound
	case err != nil:
		return SIPMessage{}, fmt.Errorf("get SIP message %d: %w", id, err)
	}

	m.Raw = raw

	return m, nil
}

func (d *DB) ClearSIPMessages(ctx context.Context) (_ int64, err error) {
	ctx, done := d.observe(ctx, "ClearSIPMessages", poolSIPMessages)
	defer done(&err)

	s := d.sipMessages
	s.mu.Lock()
	defer s.mu.Unlock()

	var n int64
	if s.writer != nil {
		if err := s.writer.QueryRowContext(ctx, `SELECT COUNT(*) FROM sip_messages`).Scan(&n); err != nil {
			return 0, fmt.Errorf("clear SIP messages: %w", err)
		}
	}

	if err := s.close(); err != nil {
		return 0, fmt.Errorf("clear SIP messages: %w", err)
	}

	if err := s.remove(); err != nil {
		return 0, fmt.Errorf("clear SIP messages: %w", err)
	}

	if err := s.open(ctx); err != nil {
		return 0, fmt.Errorf("clear SIP messages: %w", err)
	}

	return n, nil
}

func (d *DB) PruneSIPMessages(ctx context.Context, before time.Time, maxBytes int64) (_ int64, err error) {
	ctx, done := d.observe(ctx, "PruneSIPMessages", poolSIPMessages)
	defer done(&err)

	s := d.sipMessages

	var deleted int64

	for {
		n, err := s.deleteOldest(ctx, sipMessagesPruneRows, `timestamp < ?`, before.UTC().UnixNano())
		if err != nil {
			return deleted, fmt.Errorf("prune SIP messages: %w", err)
		}

		deleted += n

		if n < sipMessagesPruneRows {
			break
		}
	}

	for maxBytes > 0 {
		pages, free, size, err := s.pages(ctx)
		if err != nil {
			return deleted, fmt.Errorf("prune SIP messages: %w", err)
		}

		used, target := (pages-free)*size, maxBytes*9/10
		if used <= target {
			break
		}

		rows, err := s.rowsFor(ctx, used, used-target)
		if err != nil {
			return deleted, fmt.Errorf("prune SIP messages: %w", err)
		}

		n, err := s.deleteOldest(ctx, rows, `1`)
		if err != nil {
			return deleted, fmt.Errorf("prune SIP messages: %w", err)
		}

		deleted += n

		if n == 0 {
			break
		}
	}

	if maxBytes > 0 {
		if err := s.shrink(ctx, maxBytes*19/20); err != nil {
			return deleted, fmt.Errorf("prune SIP messages: %w", err)
		}
	}

	if deleted == 0 {
		return 0, nil
	}

	if err := s.locked(func(w *sql.DB) error {
		_, err := w.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
		return err
	}); err != nil {
		return deleted, fmt.Errorf("prune SIP messages: %w", err)
	}

	return deleted, nil
}

func (d *DB) SIPMessagesSize(ctx context.Context) (_ int64, err error) {
	ctx, done := d.observe(ctx, "SIPMessagesSize", poolSIPMessages)
	defer done(&err)

	s := d.sipMessages

	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := s.ready(); err != nil {
		return 0, err
	}

	var pages, size int64
	if err := s.reader.QueryRowContext(ctx, `SELECT page_count, page_size FROM pragma_page_count(), pragma_page_size()`).Scan(
		&pages, &size); err != nil {
		return 0, fmt.Errorf("measure SIP messages: %w", err)
	}

	var wal int64

	switch fi, err := os.Stat(s.path + "-wal"); {
	case err == nil:
		wal = fi.Size()
	case !errors.Is(err, os.ErrNotExist):
		return 0, fmt.Errorf("measure SIP messages: %w", err)
	}

	return pages*size + wal, nil
}

func (s *sipMessageStore) shrink(ctx context.Context, ceiling int64) error {
	for {
		pages, free, size, err := s.pages(ctx)
		if err != nil {
			return err
		}

		over := (pages*size - ceiling + size - 1) / size
		if over <= 0 || free == 0 {
			return nil
		}

		if err := s.vacuum(ctx, min(over, free, sipMessagesVacuumStep)); err != nil {
			return err
		}
	}
}

func (s *sipMessageStore) vacuum(ctx context.Context, pages int64) error {
	defer s.yield(ctx, time.Now())

	return s.locked(func(w *sql.DB) error {
		rows, err := w.QueryContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages))
		if err != nil {
			return err
		}

		defer func() { _ = rows.Close() }()

		for rows.Next() {
		}

		return rows.Err()
	})
}

func (s *sipMessageStore) rowsFor(ctx context.Context, used, excess int64) (int64, error) {
	var count sql.NullInt64

	if err := s.locked(func(w *sql.DB) error {
		return w.QueryRowContext(ctx, `SELECT (SELECT max(id) FROM sip_messages) - (SELECT min(id) FROM sip_messages) + 1`).Scan(&count)
	}); err != nil {
		return 0, err
	}

	if !count.Valid || count.Int64 <= 0 {
		return 0, nil
	}

	return min(max(excess*count.Int64/used+1, 1), sipMessagesPruneRows), nil
}

func (s *sipMessageStore) deleteOldest(ctx context.Context, limit int64, cond string, args ...any) (int64, error) {
	if limit == 0 {
		return 0, nil
	}

	defer s.yield(ctx, time.Now())

	var n int64

	err := s.locked(func(w *sql.DB) error {
		res, err := w.ExecContext(ctx, `DELETE FROM sip_messages WHERE id IN (
			SELECT id FROM sip_messages WHERE `+cond+` ORDER BY timestamp, id LIMIT ?)`, append(args, limit)...)
		if err != nil {
			return err
		}

		n, err = res.RowsAffected()

		return err
	})

	return n, err
}

func (s *sipMessageStore) yield(ctx context.Context, began time.Time) {
	t := time.NewTimer(time.Since(began))
	defer t.Stop()

	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (s *sipMessageStore) locked(f func(w *sql.DB) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := s.ready(); err != nil {
		return err
	}

	return f(s.writer)
}

func (s *sipMessageStore) pages(ctx context.Context) (pages, free, size int64, err error) {
	err = s.locked(func(w *sql.DB) error {
		return w.QueryRowContext(ctx, `SELECT page_count, freelist_count, page_size
			FROM pragma_page_count(), pragma_freelist_count(), pragma_page_size()`).Scan(&pages, &free, &size)
	})

	return pages, free, size, err
}

func scanSIPMessage(scan func(dest ...any) error) (SIPMessage, error) {
	var (
		m                                                         SIPMessage
		ts                                                        int64
		direction, local, remote                                  string
		trunk, reason, icid, from, to, requestURI, asserted, impi sql.NullString
		status                                                    sql.NullInt64
	)

	if err := scan(&m.ID, &ts, &direction, &m.Role, &m.Transport, &local, &remote, &trunk, &m.Method, &status,
		&reason, &m.CallID, &icid, &from, &to, &requestURI, &asserted, &impi); err != nil {
		return SIPMessage{}, err
	}

	m.Timestamp = time.Unix(0, ts).UTC()
	m.Direction = SIPDirection(direction)
	m.Local, _ = netip.ParseAddrPort(local)
	m.Remote, _ = netip.ParseAddrPort(remote)
	m.TrunkID, m.ICID = trunk.String, icid.String
	m.From, m.To, m.RequestURI, m.Asserted, m.IMPI = from.String, to.String, requestURI.String, asserted.String, impi.String
	m.Status, m.Reason = int(status.Int64), reason.String

	return m, nil
}

func (f SIPMessageFilter) where() (string, []any) {
	conds := []string{"1"}

	var args []any

	add := func(cond string, vals ...any) {
		conds = append(conds, cond)
		args = append(args, vals...)
	}

	if !f.Start.IsZero() {
		add(`timestamp >= ?`, f.Start.UTC().UnixNano())
	}

	if !f.End.IsZero() {
		add(`timestamp < ?`, f.End.UTC().UnixNano())
	}

	if f.CallID != "" {
		add(`call_id = ?`, f.CallID)
	}

	if f.Search != "" {
		like := "%" + escapeLike(f.Search) + "%"
		add(`(call_id LIKE ? ESCAPE '\' OR impi LIKE ? ESCAPE '\' OR from_uri LIKE ? ESCAPE '\' OR to_uri LIKE ? ESCAPE '\'
			OR asserted LIKE ? ESCAPE '\' OR request_uri LIKE ? ESCAPE '\')`, like, like, like, like, like, like)
	}

	if f.Method != "" {
		add(`method = ?`, strings.ToUpper(f.Method))
	}

	if f.StatusMin > 0 {
		add(`status >= ?`, f.StatusMin)
	}

	if f.StatusMax > 0 {
		add(`status <= ?`, f.StatusMax)
	}

	if f.Role != "" {
		add(`role = ?`, f.Role)
	}

	if f.Direction != "" {
		add(`direction = ?`, string(f.Direction))
	}

	return strings.Join(conds, " AND "), args
}

func (f SIPMessageFilter) scanned() bool {
	return f.CallID == "" && (f.Search != "" || f.Method != "" || f.StatusMin > 0 || f.StatusMax > 0 || f.Role != "" ||
		f.Direction != "")
}

func (f SIPMessageFilter) newest() newestFirst {
	where, args := f.where()
	n := newestFirst{
		table: "sip_messages", index: "sip_messages_timestamp", at: "timestamp", partial: "1",
		before: math.MaxInt64, match: where, matchArgs: args,
	}

	if !f.Start.IsZero() {
		n.after = sql.NullInt64{Int64: f.Start.UTC().UnixNano(), Valid: true}
	}

	if !f.End.IsZero() {
		n.before = f.End.UTC().UnixNano()
	}

	return n
}

func nullString(s string) any {
	if s == "" {
		return nil
	}

	return s
}

func nullInt(n int) any {
	if n == 0 {
		return nil
	}

	return n
}
