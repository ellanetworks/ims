package db

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"
)

func withScanRows(t *testing.T, n int) {
	t.Helper()

	rows := newestScanRows
	newestScanRows = n

	t.Cleanup(func() { newestScanRows = rows })
}

func TestCallRecordScansMatchOneQuery(t *testing.T) {
	d := openTestDB(t)
	callers := []string{"alice@example.org", "bob@example.org", "carol@example.org"}
	outcomes := []struct {
		status  int
		outcome CallOutcome
	}{{200, OutcomeAnswered}, {486, OutcomeBusy}, {403, OutcomeFailed}, {0, ""}}

	var records []*CallRecord

	for i := range 30 {
		r := attempt(fmt.Sprintf("ICID%02d", i), callT0.Add(time.Duration(i/3)*time.Hour))
		r.CallerIMPI = callers[i%len(callers)]

		if o := outcomes[i%len(outcomes)]; o.status != 0 {
			r = ended(r, o.status, o.outcome, PartyCaller)
		}

		if i%4 == 0 {
			r.Emergency = &EmergencyCall{ServiceURN: "urn:service:sos"}
		}

		records = append(records, r)
	}

	saveCalls(t, d, records...)

	filters := []CallRecordFilter{
		{Search: "alice"},
		{Search: "icid1"},
		{Search: "nobody"},
		{Outcomes: []CallOutcome{OutcomeBusy, OutcomeFailed}},
		{Outcomes: []CallOutcome{OutcomeAnswered}, Search: "bob"},
		{Emergency: true, Search: "example"},
		{Search: "example", Start: callT0.Add(2 * time.Hour), End: callT0.Add(7 * time.Hour)},
		{Outcomes: []CallOutcome{OutcomeBusy}, Start: callT0.Add(time.Hour)},
		{Search: "carol", End: callT0.Add(5 * time.Hour)},
	}

	for _, f := range filters {
		where, args := f.where()

		var want []string

		for _, page := range []int{1, 2, 3, 9} {
			got, err := queryCallRecords(t.Context(), d.reader(), `SELECT `+callRecordColumns+` FROM call_records WHERE `+
				where+` ORDER BY requested_at DESC, id DESC LIMIT ? OFFSET ?`, append(slices.Clone(args), 4, (page-1)*4)...)
			if err != nil {
				t.Fatal(err)
			}

			want = append(want, ids(got))
		}

		var total int
		if err := d.reader().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM call_records WHERE `+where, args...).
			Scan(&total); err != nil {
			t.Fatal(err)
		}

		counts := map[CallOutcome]int{}
		if err := countOutcomes(t.Context(), d.reader(), counts, `SELECT outcome, COUNT(*) FROM call_records WHERE `+where+
			` AND outcome IS NOT NULL GROUP BY outcome`, args...); err != nil {
			t.Fatal(err)
		}

		for _, rows := range []int{1, 2, 3, 7, 2000} {
			withScanRows(t, rows)

			for i, page := range []int{1, 2, 3, 9} {
				got, n, err := d.ListCallRecords(t.Context(), f, page, 4)
				if err != nil || ids(got) != want[i] || n != total {
					t.Fatalf("%+v, %d rows a scan, page %d = %s of %d, %v; want %s of %d", f, rows, page, ids(got), n, err,
						want[i], total)
				}
			}

			got, err := d.CountCallRecords(t.Context(), f)
			if err != nil || !maps.Equal(got, counts) {
				t.Fatalf("%+v, %d rows a scan: counts = %v, %v; want %v", f, rows, got, err, counts)
			}
		}
	}
}

func TestSIPMessageScansMatchOneQuery(t *testing.T) {
	d := openTestDB(t)

	var msgs []SIPMessage

	for i := range 30 {
		m := sipMessage(sipT0.Add(time.Duration(i/3)*time.Second), fmt.Sprintf("call%02d", i))
		if i%2 == 0 {
			m.Direction, m.Status, m.Method = SIPSent, 180+i, "INVITE"
		}

		if i%5 == 0 {
			m.IMPI = "bob@example.org"
		}

		msgs = append(msgs, m)
	}

	insertSIP(t, d, msgs...)

	callIDs := func(msgs []SIPMessage) string {
		s := ""
		for _, m := range msgs {
			s += m.CallID + ","
		}

		return s
	}

	for _, f := range []SIPMessageFilter{
		{Search: "bob"},
		{Search: "nobody"},
		{Method: "invite"},
		{StatusMin: 190, StatusMax: 199},
		{Direction: SIPReceived, Role: "pcscf"},
		{Search: "call1", Start: sipT0.Add(2 * time.Second), End: sipT0.Add(7 * time.Second)},
		{Method: "invite", End: sipT0.Add(4 * time.Second)},
	} {
		where, args := f.where()

		var want []string

		for _, page := range []int{1, 2, 3, 9} {
			got, err := querySIPMessages(t.Context(), d.sipMessages.reader, `SELECT `+sipMessageColumns+` FROM sip_messages
				WHERE `+where+` ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?`, append(slices.Clone(args), 4, (page-1)*4)...)
			if err != nil {
				t.Fatal(err)
			}

			want = append(want, callIDs(got))
		}

		var total int
		if err := d.sipMessages.reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sip_messages WHERE `+where, args...).
			Scan(&total); err != nil {
			t.Fatal(err)
		}

		for _, rows := range []int{1, 2, 3, 7, 2000} {
			withScanRows(t, rows)

			for i, page := range []int{1, 2, 3, 9} {
				got, n, err := d.ListSIPMessages(t.Context(), f, page, 4)
				if err != nil || callIDs(got) != want[i] || n != total {
					t.Fatalf("%+v, %d rows a scan, page %d = %s of %d, %v; want %s of %d", f, rows, page, callIDs(got), n, err,
						want[i], total)
				}
			}
		}
	}
}
