package db

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func walFrames(t *testing.T, d *DB) int {
	t.Helper()

	var busy, frames, done int
	if err := d.writer.QueryRowContext(t.Context(), "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &done); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}

	return frames
}

func saveAttempts(t *testing.T, d *DB, prefix string, n int) {
	t.Helper()

	records := make([]*CallRecord, n)
	for i := range records {
		records[i] = attempt(fmt.Sprintf("%s-%d", prefix, i), callT0.Add(time.Duration(i)*time.Second))
	}

	if errs, err := d.SaveCallRecords(t.Context(), records, nil); err != nil || errs != nil {
		t.Errorf("SaveCallRecords = %v, %v", errs, err)
	}
}

func TestRestartRewindsWALAfterReaders(t *testing.T) {
	ctx := t.Context()
	d := openTestDB(t)

	saveAttempts(t, d, "first", 50)

	tx, err := d.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}

	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM call_records").Scan(&n); err != nil {
		t.Fatalf("read: %v", err)
	}

	saveAttempts(t, d, "second", 50)

	before := walFrames(t, d)

	go func() {
		time.Sleep(walRestartWait / 4)

		_ = tx.Rollback()
	}()

	if err := restart(ctx, d.writer); err != nil {
		t.Fatalf("restart: %v", err)
	}

	saveAttempts(t, d, "after", 1)

	if after := walFrames(t, d); after >= before {
		t.Fatalf("WAL frames after restart = %d, before %d", after, before)
	}

	var wait int
	if err := d.writer.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); err != nil || wait != 5000 {
		t.Fatalf("busy_timeout after restart = %d, %v", wait, err)
	}
}

func preloadCallRecords(t *testing.T, d *DB, n int) {
	t.Helper()

	if _, err := d.writer.ExecContext(t.Context(), `WITH RECURSIVE g(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM g WHERE x < ?)
		INSERT INTO call_records (icid, session_id, calling_party, caller_impi, requested_party, requested_at, alerted,
			incomplete, node_id)
		SELECT 'load-' || x, 'load-' || x, json_array('sip:user' || (x % 5000) || '@example.org'),
			'user' || (x % 5000) || '@example.org', 'tel:5551230002', ? + x, 0, 0, 'node1' FROM g`,
		n, callT0.Add(-time.Hour).UnixNano()); err != nil {
		t.Fatalf("preload: %v", err)
	}

	if _, err := d.writer.ExecContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}
}

func walSequence(path string) (uint32, bool) {
	f, err := os.Open(path + "-wal")
	if err != nil {
		return 0, false
	}

	defer func() { _ = f.Close() }()

	var header [16]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return 0, false
	}

	return binary.BigEndian.Uint32(header[12:]), true
}

func fastCheckpoints(t *testing.T) {
	t.Helper()

	interval := checkpointInterval
	checkpointInterval = 20 * time.Millisecond

	t.Cleanup(func() { checkpointInterval = interval })
}

func walRestartsUnderLoad(t *testing.T, path string, write func(writer, i int), read func()) int {
	t.Helper()

	deadline := time.Now().Add(2 * time.Minute)

	var (
		wg       sync.WaitGroup
		restarts atomic.Int64
		peak     atomic.Int64
		done     atomic.Bool
	)

	running := func() bool { return !done.Load() && time.Now().Before(deadline) }

	for w := range 4 {
		wg.Go(func() {
			for i := 0; running(); i++ {
				write(w, i)
			}
		})
	}

	for range 2 {
		wg.Go(func() {
			for running() {
				read()
			}
		})
	}

	wg.Go(func() {
		defer done.Store(true)

		last, seen := walSequence(path)

		for running() {
			if seq, ok := walSequence(path); ok {
				if seen && seq != last {
					restarts.Add(1)
					return
				}

				last, seen = seq, true
			}

			if info, err := os.Stat(path + "-wal"); err == nil && info.Size() > peak.Load() {
				peak.Store(info.Size())
			}

			if peak.Load() > 4*walSizeLimit {
				return
			}

			time.Sleep(time.Millisecond)
		}
	})

	wg.Wait()

	t.Logf("WAL restarted %d times, peak %d bytes", restarts.Load(), peak.Load())

	return int(restarts.Load())
}

func TestWALRestartsUnderSustainedWrites(t *testing.T) {
	fastCheckpoints(t)

	d := openTestDB(t)

	if n := walRestartsUnderLoad(t, d.path, func(w, i int) { saveAttempts(t, d, fmt.Sprintf("load-%d-%d", w, i), 20) }, func() {
		_, _, _ = d.ListCallRecords(t.Context(), CallRecordFilter{}, 1, 25)
		_, _ = d.CountCallRecords(t.Context(), CallRecordFilter{})
	}); n == 0 {
		t.Fatal("the WAL never restarted under sustained writes")
	}
}

func TestWALRestartsUnderCallRecordSearches(t *testing.T) {
	fastCheckpoints(t)

	d := openTestDB(t)

	preloadCallRecords(t, d, 300_000)

	if n := walRestartsUnderLoad(t, d.path, func(w, i int) { saveAttempts(t, d, fmt.Sprintf("load-%d-%d", w, i), 20) }, func() {
		_, _, _ = d.ListCallRecords(t.Context(), CallRecordFilter{Search: "user42@"}, 1, 25)
		_, _ = d.CountCallRecords(t.Context(), CallRecordFilter{Search: "user42@"})
	}); n == 0 {
		t.Fatal("the WAL never restarted under call record searches")
	}
}

func TestSIPMessagesWALRestartsUnderSearches(t *testing.T) {
	fastCheckpoints(t)

	d := openTestDB(t)
	s := d.sipMessages

	if _, err := s.writer.ExecContext(t.Context(), `WITH RECURSIVE g(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM g WHERE x < ?)
		INSERT INTO sip_messages (timestamp, direction, role, transport, local, remote, method, call_id, from_uri, impi)
		SELECT ? + x, 'received', 'pcscf', 'udp', '10.0.0.5:5060', '10.45.0.3:5060', 'MESSAGE', 'load-' || x,
			'sip:user' || (x % 5000) || '@example.org', 'user' || (x % 5000) || '@example.org' FROM g`,
		300_000, sipT0.Add(-time.Hour).UnixNano()); err != nil {
		t.Fatalf("preload: %v", err)
	}

	if _, err := s.writer.ExecContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}

	if n := walRestartsUnderLoad(t, s.path, func(w, i int) {
		msgs := make([]SIPMessage, 50)
		for j := range msgs {
			msgs[j] = sipMessage(sipT0, fmt.Sprintf("load-%d-%d-%d", w, i, j))
		}

		if err := d.InsertSIPMessages(t.Context(), msgs); err != nil {
			t.Errorf("InsertSIPMessages: %v", err)
		}
	}, func() {
		_, _, _ = d.ListSIPMessages(t.Context(), SIPMessageFilter{Search: "user42@"}, 1, 25)
	}); n == 0 {
		t.Fatal("the SIP message WAL never restarted under searches")
	}
}
