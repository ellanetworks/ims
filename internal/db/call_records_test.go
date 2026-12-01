package db

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"testing"
	"time"
)

var callT0 = time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)

func attempt(icid string, at time.Time) *CallRecord {
	return &CallRecord{
		ICID: icid, SessionID: "call-" + icid,
		CallingParty: []string{"sip:alice@example.org", "tel:+15551230001"}, CallerIMPI: "alice@example.org",
		RequestedParty: "tel:5551230002", RequestedAt: at,
	}
}

func ended(r *CallRecord, status int, outcome CallOutcome, by CallParty) *CallRecord {
	r.SIPStatus, r.Outcome, r.EndedBy = status, outcome, by
	r.DeliveryStartAt = r.RequestedAt.Add(time.Second)

	if outcome == OutcomeAnswered {
		r.DeliveryEndAt = r.DeliveryStartAt.Add(time.Minute)
	}

	return r
}

func saveCalls(t *testing.T, d *DB, records ...*CallRecord) {
	t.Helper()

	errs, err := d.SaveCallRecords(t.Context(), records, nil)
	if err != nil || errs != nil {
		t.Fatalf("SaveCallRecords = %v, %v", errs, err)
	}
}

func TestCallRecordLifecycle(t *testing.T) {
	d := openTestDB(t)

	r := attempt("ICID1", callT0)
	saveCalls(t, d, r)

	if r.ID == 0 {
		t.Fatal("an inserted record has no ID")
	}

	r.CallingParty = []string{"sip:+15551230001@example.org;user=phone"}
	r.CalledParty = "tel:+15551230002"
	r.Alerted = true
	r.InTrunk, r.InTrunkName = "carrier-a", "Carrier A"
	saveCalls(t, d, r)

	r.OutTrunk, r.OutTrunkName = "carrier-b", "Carrier B"
	saveCalls(t, d, r)

	r.SIPStatus, r.Outcome = 200, OutcomeAnswered
	r.DeliveryStartAt = callT0.Add(3 * time.Second)
	r.CalleeIMPI = "bob@example.org"
	r.Media = []string{"audio", "video"}
	saveCalls(t, d, r)

	r.DeliveryEndAt = callT0.Add(time.Minute)
	r.EndedBy = PartyCallee

	saved := *r
	saved.SessionID, saved.RequestedParty = "changed", "changed"

	saveCalls(t, d, &saved)

	got, err := d.GetCallRecord(t.Context(), r.ID)
	if err != nil {
		t.Fatalf("GetCallRecord: %v", err)
	}

	if !reflect.DeepEqual(got, *r) {
		t.Fatalf("record = %+v\nwant %+v", got, *r)
	}

	if _, err := d.GetCallRecord(t.Context(), r.ID+1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetCallRecord of a missing record = %v, want %v", err, ErrNotFound)
	}
}

func TestCallRecordCodecs(t *testing.T) {
	d := openBaselineDB(t)

	amrWB := Codec{Media: "audio", Encoding: "AMR-WB", ClockRate: 16000, Channels: 1}
	evs := Codec{Media: "audio", Encoding: "EVS", ClockRate: 16000, Channels: 1}
	h264 := Codec{Media: "video", Encoding: "H264", ClockRate: 90000}

	before := attempt("ICID1", callT0)
	before.Media, before.Codecs = []string{"audio"}, []Codec{amrWB}
	saveCalls(t, d, before)

	got, err := d.GetCallRecord(t.Context(), before.ID)
	if err != nil {
		t.Fatalf("GetCallRecord: %v", err)
	}

	if got.Codecs != nil || !reflect.DeepEqual(got.Media, []string{"audio"}) {
		t.Fatalf("codecs before the schema has them = %+v, media = %v", got.Codecs, got.Media)
	}

	if err := d.Migrate(t.Context(), codecsSchema); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	if got, err = d.GetCallRecord(t.Context(), before.ID); err != nil || got.Codecs != nil {
		t.Fatalf("GetCallRecord of an earlier record = %+v, %v", got.Codecs, err)
	}

	r := attempt("ICID2", callT0.Add(time.Minute))
	saveCalls(t, d, r)

	if got, err = d.GetCallRecord(t.Context(), r.ID); err != nil || got.Codecs != nil {
		t.Fatalf("codecs of a record without = %+v, %v", got.Codecs, err)
	}

	r.Codecs = []Codec{amrWB, h264}
	saveCalls(t, d, r)

	r.Codecs = append(r.Codecs, evs)
	saveCalls(t, d, r)

	records, _, err := d.ListCallRecords(t.Context(), CallRecordFilter{}, 1, 10)
	if err != nil {
		t.Fatalf("ListCallRecords: %v", err)
	}

	if len(records) != 2 || !reflect.DeepEqual(records[0].Codecs, []Codec{amrWB, h264, evs}) {
		t.Fatalf("listed records = %+v", records)
	}
}

func TestSaveCallRecordsKeepsTheOthers(t *testing.T) {
	d := openTestDB(t)

	saveCalls(t, d, attempt("ICID1", callT0))

	dup, ok := attempt("ICID1", callT0), attempt("ICID2", callT0)
	pruned := attempt("ICID3", callT0)
	pruned.ID = 1000

	errs, err := d.SaveCallRecords(t.Context(), []*CallRecord{dup, ok, pruned}, nil)
	if err != nil || len(errs) != 3 || !errors.Is(errs[0], ErrDuplicateICID) || errs[1] != nil ||
		!errors.Is(errs[2], ErrNotFound) {
		t.Fatalf("SaveCallRecords = %v, %v; want %v, nil and %v", errs, err, ErrDuplicateICID, ErrNotFound)
	}

	if dup.ID != 0 || ok.ID == 0 {
		t.Fatalf("IDs = %d, %d; want only the second saved", dup.ID, ok.ID)
	}

	if _, err := d.GetCallRecord(t.Context(), ok.ID); err != nil {
		t.Fatalf("the record saved with failing ones was lost: %v", err)
	}
}

func TestSaveCallRecordsFailing(t *testing.T) {
	d := openTestDB(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	r := attempt("ICID1", callT0)

	errs, err := d.SaveCallRecords(ctx, []*CallRecord{r}, nil)
	if !errors.Is(err, context.Canceled) || errs != nil || r.ID != 0 {
		t.Fatalf("SaveCallRecords = %v, %v, ID %d; want the transaction failed", errs, err, r.ID)
	}
}

func TestCallRecordConstraints(t *testing.T) {
	cases := map[string]func(r *CallRecord){
		"answered with an error status": func(r *CallRecord) {
			ended(r, 486, OutcomeAnswered, PartyCallee)
		},
		"failed with a 2xx": func(r *CallRecord) {
			ended(r, 200, OutcomeFailed, PartyCallee)
		},
		"status without outcome": func(r *CallRecord) {
			ended(r, 486, "", PartyCallee)
		},
		"status out of range": func(r *CallRecord) {
			ended(r, 100, OutcomeFailed, PartyNetwork)
		},
		"unknown outcome": func(r *CallRecord) {
			ended(r, 486, "engaged", PartyCallee)
		},
		"unknown party": func(r *CallRecord) {
			ended(r, 486, OutcomeBusy, "operator")
		},
		"ended before its final response": func(r *CallRecord) {
			r.EndedBy = PartyCaller
		},
		"final response without its time": func(r *CallRecord) {
			ended(r, 486, OutcomeBusy, PartyCallee).DeliveryStartAt = time.Time{}
		},
		"end time of an unanswered call": func(r *CallRecord) {
			ended(r, 486, OutcomeBusy, PartyCallee).DeliveryEndAt = callT0.Add(time.Minute)
		},
		"answered call ended without its end time": func(r *CallRecord) {
			ended(r, 200, OutcomeAnswered, PartyCaller).DeliveryEndAt = time.Time{}
		},
		"end time of a call in progress": func(r *CallRecord) {
			ended(r, 200, OutcomeAnswered, "")
		},
		"ended and incomplete": func(r *CallRecord) {
			ended(r, 486, OutcomeBusy, PartyCallee).Incomplete = true
		},
		"incoming trunk without its name": func(r *CallRecord) {
			r.InTrunk = "carrier"
		},
		"outgoing trunk name without its trunk": func(r *CallRecord) {
			r.OutTrunkName = "Carrier"
		},
	}

	for name, corrupt := range cases {
		t.Run(name, func(t *testing.T) {
			d := openTestDB(t)

			r := attempt("ICID1", callT0)
			corrupt(r)

			errs, err := d.SaveCallRecords(t.Context(), []*CallRecord{r}, nil)
			if err != nil || len(errs) != 1 || !errors.Is(errs[0], ErrConstraintCheck) {
				t.Fatalf("SaveCallRecords = %v, %v; want a CHECK constraint failure", errs, err)
			}
		})
	}
}

func TestListCallRecords(t *testing.T) {
	d := openTestDB(t)

	answered := ended(attempt("AAAA", callT0), 200, OutcomeAnswered, PartyCaller)
	answered.CalledParty = "tel:+15551230002"
	answered.CalleeIMPI = "bob@example.org"

	busy := ended(attempt("BBBB", callT0.Add(time.Hour)), 486, OutcomeBusy, PartyCallee)
	busy.CallerIMPI, busy.CallingParty, busy.RequestedParty = "carol@example.org", nil, "sip:dave%40x@example.org"

	barred := ended(attempt("CCCC", callT0.Add(2*time.Hour)), 403, OutcomeFailed, PartyNetwork)

	ringing := attempt("DDDD", callT0.Add(3*time.Hour))

	saveCalls(t, d, answered, busy, barred, ringing)

	cases := []struct {
		name   string
		filter CallRecordFilter
		want   []*CallRecord
	}{
		{"all, newest first", CallRecordFilter{}, []*CallRecord{ringing, barred, busy, answered}},
		{"caller IMPI", CallRecordFilter{Search: "carol"}, []*CallRecord{busy}},
		{"callee IMPI", CallRecordFilter{Search: "bob@"}, []*CallRecord{answered}},
		{"calling party", CallRecordFilter{Search: "+1555123000"}, []*CallRecord{ringing, barred, answered}},
		{"called party", CallRecordFilter{Search: "tel:+15551230002"}, []*CallRecord{answered}},
		{"requested party", CallRecordFilter{Search: "tel:5551230002"}, []*CallRecord{ringing, barred, answered}},
		{"ICID", CallRecordFilter{Search: "cccc"}, []*CallRecord{barred}},
		{"literal %", CallRecordFilter{Search: "dave%40"}, []*CallRecord{busy}},
		{"literal _", CallRecordFilter{Search: "alice_"}, nil},
		{"start, included", CallRecordFilter{Start: callT0.Add(time.Hour)}, []*CallRecord{ringing, barred, busy}},
		{"end, excluded", CallRecordFilter{End: callT0.Add(time.Hour)}, []*CallRecord{answered}},
		{"outcomes", CallRecordFilter{Outcomes: []CallOutcome{OutcomeBusy, OutcomeFailed}}, []*CallRecord{barred, busy}},
		{
			"all filters",
			CallRecordFilter{Search: "alice", Start: callT0, End: callT0.Add(3 * time.Hour), Outcomes: []CallOutcome{OutcomeFailed}},
			[]*CallRecord{barred},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, total, err := d.ListCallRecords(t.Context(), c.filter, 1, 25)
			if err != nil {
				t.Fatalf("ListCallRecords: %v", err)
			}

			if ids(got) != idsOf(c.want) || total != len(c.want) {
				t.Fatalf("records = %s (%d), want %s", ids(got), total, idsOf(c.want))
			}
		})
	}

	page, total, err := d.ListCallRecords(t.Context(), CallRecordFilter{}, 2, 3)
	if err != nil {
		t.Fatalf("ListCallRecords: %v", err)
	}

	if ids(page) != idsOf([]*CallRecord{answered}) || total != 4 {
		t.Fatalf("page 2 = %s of %d, want %s of 4", ids(page), total, idsOf([]*CallRecord{answered}))
	}
}

func TestCountCallRecords(t *testing.T) {
	d := openTestDB(t)

	saveCalls(t, d,
		ended(attempt("AAAA", callT0), 200, OutcomeAnswered, PartyCaller),
		ended(attempt("BBBB", callT0.Add(time.Hour)), 486, OutcomeBusy, PartyCallee),
		ended(attempt("CCCC", callT0.Add(2*time.Hour)), 486, OutcomeBusy, PartyCallee),
		attempt("DDDD", callT0.Add(3*time.Hour)),
	)

	cases := []struct {
		name   string
		filter CallRecordFilter
		want   map[CallOutcome]int
	}{
		{"all, without the ringing", CallRecordFilter{}, map[CallOutcome]int{OutcomeAnswered: 1, OutcomeBusy: 2}},
		{"start", CallRecordFilter{Start: callT0.Add(time.Hour)}, map[CallOutcome]int{OutcomeBusy: 2}},
		{"end", CallRecordFilter{End: callT0.Add(time.Hour)}, map[CallOutcome]int{OutcomeAnswered: 1}},
		{"search", CallRecordFilter{Search: "bbbb"}, map[CallOutcome]int{OutcomeBusy: 1}},
		{"none", CallRecordFilter{Start: callT0.Add(4 * time.Hour)}, map[CallOutcome]int{}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := d.CountCallRecords(t.Context(), c.filter)
			if err != nil {
				t.Fatalf("CountCallRecords: %v", err)
			}

			if !maps.Equal(got, c.want) {
				t.Fatalf("counts = %v, want %v", got, c.want)
			}
		})
	}
}

func TestPruneCallRecords(t *testing.T) {
	d := openTestDB(t)

	n := callRecordBatch + 10

	records := make([]*CallRecord, n)
	for i := range records {
		records[i] = attempt(fmt.Sprintf("ICID%d", i), callT0.Add(time.Duration(i)*time.Second))
	}

	saveCalls(t, d, records...)

	before := callT0.Add(time.Duration(callRecordBatch+2) * time.Second)

	deleted, err := d.PruneCallRecords(t.Context(), before, before, n)
	if err != nil {
		t.Fatalf("PruneCallRecords: %v", err)
	}

	if deleted != int64(callRecordBatch+2) {
		t.Fatalf("deleted %d, want %d", deleted, callRecordBatch+2)
	}

	if deleted, err = d.PruneCallRecords(t.Context(), before, before, 3); err != nil || deleted != 5 {
		t.Fatalf("PruneCallRecords = %d, %v; want 5 deleted", deleted, err)
	}

	got, total, err := d.ListCallRecords(t.Context(), CallRecordFilter{}, 1, 25)
	if err != nil {
		t.Fatalf("ListCallRecords: %v", err)
	}

	if want := records[n-3:]; total != 3 || ids(got) != idsOf([]*CallRecord{want[2], want[1], want[0]}) {
		t.Fatalf("left %s, want the 3 newest", ids(got))
	}
}

// 47 CFR 9.10(k)
func TestPruneKeepsEmergencyRecords(t *testing.T) {
	d := openTestDB(t)

	old, older := attempt("OLD", callT0), attempt("OLDER", callT0)
	older.Emergency = &EmergencyCall{ServiceURN: "urn:service:sos"}
	recent := attempt("RECENT", callT0.Add(time.Hour))
	recent.Emergency = &EmergencyCall{
		ServiceURN: "urn:service:sos", Cell: "001-01-0000007", Route: "Default", LocationMethod: "Cell", LocationUncertainty: 300,
	}

	saveCalls(t, d, old, older, recent)

	if deleted, err := d.PruneCallRecords(t.Context(), callT0.Add(2*time.Hour), callT0.Add(time.Minute), 0); err != nil || deleted != 2 {
		t.Fatalf("PruneCallRecords = %d, %v; want the normal record and the emergency record past its retention", deleted, err)
	}

	got, total, err := d.ListCallRecords(t.Context(), CallRecordFilter{Emergency: true}, 1, 25)
	if err != nil || total != 1 || got[0].ICID != "RECENT" || *got[0].Emergency != *recent.Emergency {
		t.Fatalf("ListCallRecords = %+v, %d, %v; want the recent emergency record, kept beyond the row limit", got, total, err)
	}
}

func TestCloseOpenCallRecords(t *testing.T) {
	d := openTestDB(t)

	ringing := attempt("ICID1", callT0)
	inCall := ended(attempt("ICID2", callT0), 200, OutcomeAnswered, "")
	inCall.DeliveryEndAt = time.Time{}
	done := ended(attempt("ICID3", callT0), 487, OutcomeCancelled, PartyCaller)
	saveCalls(t, d, ringing, inCall, done)

	n, err := d.CloseOpenCallRecords(t.Context(), "", nil)
	if err != nil || n != 2 {
		t.Fatalf("CloseOpenCallRecords = %d, %v; want 2", n, err)
	}

	for _, r := range []*CallRecord{ringing, inCall, done} {
		got, err := d.GetCallRecord(t.Context(), r.ID)
		if err != nil {
			t.Fatalf("GetCallRecord: %v", err)
		}

		if want := r != done; got.Incomplete != want {
			t.Fatalf("%s incomplete = %t, want %t", r.ICID, got.Incomplete, want)
		}
	}

	if n, err := d.CloseOpenCallRecords(t.Context(), "", nil); err != nil || n != 0 {
		t.Fatalf("second CloseOpenCallRecords = %d, %v; want 0", n, err)
	}
}

func TestCloseOpenCallRecordsSparesTheLive(t *testing.T) {
	d := openTestDB(t)

	live, lost := attempt("ICID1", callT0), attempt("ICID2", callT0)
	saveCalls(t, d, live, lost)

	if n, err := d.CloseOpenCallRecords(t.Context(), "", []string{"ICID1", "ICID9"}); err != nil || n != 1 {
		t.Fatalf("CloseOpenCallRecords = %d, %v; want 1", n, err)
	}

	for _, r := range []*CallRecord{live, lost} {
		got, err := d.GetCallRecord(t.Context(), r.ID)
		if err != nil {
			t.Fatalf("GetCallRecord: %v", err)
		}

		if want := r == lost; got.Incomplete != want {
			t.Fatalf("%s incomplete = %t, want %t", r.ICID, got.Incomplete, want)
		}
	}
}

func TestSaveCallRecordsSupersedesFailedAttempts(t *testing.T) {
	d := openTestDB(t)

	failed := ended(attempt("ICID1", callT0), 422, OutcomeFailed, PartyCallee)
	answered := ended(attempt("ICID2", callT0), 200, OutcomeAnswered, PartyCaller)
	answered.SessionID = failed.SessionID
	other := ended(attempt("ICID3", callT0), 486, OutcomeBusy, PartyCallee)
	other.SessionID, other.CallerIMPI = failed.SessionID, "bob@example.org"
	saveCalls(t, d, failed, answered, other)

	retry := attempt("ICID4", callT0.Add(time.Second))
	retry.SessionID = failed.SessionID
	saveCalls(t, d, retry)

	got, _, err := d.ListCallRecords(t.Context(), CallRecordFilter{}, 1, 25)
	if err != nil {
		t.Fatal(err)
	}

	if want := idsOf([]*CallRecord{retry, other, answered}); ids(got) != want {
		t.Fatalf("left %s, want %s: all but the failed attempt the retry supersedes", ids(got), want)
	}
}

func TestSaveCallRecordsDeletes(t *testing.T) {
	d := openTestDB(t)

	kept, gone := attempt("ICID1", callT0), attempt("ICID2", callT0)
	saveCalls(t, d, kept, gone)

	kept.Alerted = true

	errs, err := d.SaveCallRecords(t.Context(), []*CallRecord{kept}, []int64{gone.ID, 999})
	if err != nil || errs != nil {
		t.Fatalf("SaveCallRecords = %v, %v", errs, err)
	}

	if _, err := d.GetCallRecord(t.Context(), gone.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetCallRecord of the deleted = %v, want %v", err, ErrNotFound)
	}

	if got, err := d.GetCallRecord(t.Context(), kept.ID); err != nil || !got.Alerted {
		t.Fatalf("GetCallRecord of the kept = %+v, %v; want it alerted", got, err)
	}
}

func ids(records []CallRecord) string {
	s := make([]int64, len(records))
	for i, r := range records {
		s[i] = r.ID
	}

	return fmt.Sprint(s)
}

func idsOf(records []*CallRecord) string {
	s := make([]int64, len(records))
	for i, r := range records {
		s[i] = r.ID
	}

	return fmt.Sprint(s)
}

func TestCloseOpenCallRecordsOfOneNode(t *testing.T) {
	d := openTestDB(t)

	mine, theirs := attempt("ICID1", callT0), attempt("ICID2", callT0)
	mine.NodeID, theirs.NodeID = "node-a", "node-b"

	if errs, err := d.SaveCallRecords(t.Context(), []*CallRecord{mine, theirs}, nil); err != nil || errs != nil {
		t.Fatalf("SaveCallRecords = %v, %v", errs, err)
	}

	if n, err := d.CloseOpenCallRecords(t.Context(), "node-a", nil); err != nil || n != 1 {
		t.Fatalf("CloseOpenCallRecords = %d, %v; want 1", n, err)
	}

	got, err := d.GetCallRecord(t.Context(), theirs.ID)
	if err != nil || got.Incomplete || got.NodeID != "node-b" {
		t.Fatalf("the other node's record = %+v, %v; want it open", got, err)
	}
}

func TestSaveCallRecordsRetriedOnce(t *testing.T) {
	d := openTestDB(t)

	first, retry := attempt("ICID1", callT0), attempt("ICID1", callT0)

	if errs, err := d.SaveCallRecords(t.Context(), []*CallRecord{first}, nil); err != nil || errs != nil {
		t.Fatalf("SaveCallRecords = %v, %v", errs, err)
	}

	if errs, err := d.SaveCallRecords(t.Context(), []*CallRecord{retry}, nil); err != nil || errs != nil || retry.ID != first.ID {
		t.Fatalf("retried SaveCallRecords = %v, %v, ID %d; want the first result, ID %d", errs, err, retry.ID, first.ID)
	}
}
