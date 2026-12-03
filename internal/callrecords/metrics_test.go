package callrecords

import (
	"context"
	"testing"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/sip/proxy"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestRecorderMetrics(t *testing.T) {
	r := newTestRecorder(t, openDB(t))

	for _, icid := range []string{"ANSWERED", "BUSY", "OPEN", "UNKNOWN"} {
		r.Attempt(attempt(icid))
	}

	for _, icid := range []string{"FIRST", "RETRY"} {
		a := attempt(icid)
		a.CallID = "call-retried"
		r.Attempt(a)
	}

	wantGauge(t, r.metrics.active, 6)

	r.Answered("ANSWERED", 200)
	wantGauge(t, r.metrics.active, 6)

	r.Ended("ANSWERED", End{By: proxy.Caller, Cause: proxy.EndBye})
	r.Ended("BUSY", End{Code: 486, By: proxy.Callee, Cause: proxy.EndFailed})
	r.Ended("FIRST", End{Code: 422, By: proxy.Callee, Cause: proxy.EndFailed})
	r.Ended("UNKNOWN", End{By: proxy.Callee, Cause: proxy.EndFailed})

	wantGauge(t, r.metrics.active, 2)
	wantCalls(t, r, map[db.CallOutcome]float64{db.OutcomeAnswered: 1, db.OutcomeBusy: 1, db.OutcomeFailed: 0})

	r.CloseOpen()
	wantGauge(t, r.metrics.active, 0)
	wantCalls(t, r, map[db.CallOutcome]float64{db.OutcomeAnswered: 1, db.OutcomeBusy: 1, db.OutcomeFailed: 0})
}

func TestRecorderMetricsOfDroppedRecords(t *testing.T) {
	store := &testStore{}
	store.pause()

	r := New(Config{Store: store, MaxUnsaved: 1, Clock: &tickClock{now: t0}})

	t.Cleanup(func() { _ = r.Close(context.Background()) })
	t.Cleanup(store.resume)

	r.Attempt(attempt("KEPT"))
	r.Attempt(attempt("DROPPED"))

	r.Ended("KEPT", End{Code: 486, By: proxy.Callee, Cause: proxy.EndFailed})
	r.Ended("DROPPED", End{Code: 486, By: proxy.Callee, Cause: proxy.EndFailed})

	wantGauge(t, r.metrics.active, 0)
	wantCalls(t, r, map[db.CallOutcome]float64{db.OutcomeBusy: 1})
}

// 47 CFR 9.10(k)
func TestRecorderEmergencyCall(t *testing.T) {
	store := &testStore{saved: make(chan []db.CallRecord, 10)}
	r := newTestRecorder(t, store)

	a := attempt("SOS")
	a.ServiceURN = "urn:service:sos"
	r.Attempt(a)
	r.EmergencyRoute("SOS", "001-01-0000007", "Default")
	r.Located("SOS", "Cell", 300)
	r.Ended("SOS", End{Code: 480, By: proxy.Callee, Cause: proxy.EndFailed})

	want := db.EmergencyCall{ServiceURN: "urn:service:sos", Cell: "001-01-0000007", Route: "Default", LocationMethod: "Cell", LocationUncertainty: 300}
	if s := <-store.saved; len(s) != 1 || s[0].Emergency == nil || *s[0].Emergency != want {
		t.Fatalf("saved %+v, want the emergency fields", s)
	}

	if got := value(t, r.metrics.calls.WithLabelValues(string(db.OutcomeUnavailable), "true")).GetCounter().GetValue(); got != 1 {
		t.Errorf("calls{outcome=unavailable, emergency=true} = %v, want 1", got)
	}
}

func wantGauge(t *testing.T, g prometheus.Gauge, want float64) {
	t.Helper()

	if got := value(t, g).GetGauge().GetValue(); got != want {
		t.Fatalf("active calls = %v, want %v", got, want)
	}
}

func wantCalls(t *testing.T, r *Recorder, want map[db.CallOutcome]float64) {
	t.Helper()

	for outcome, n := range want {
		if got := value(t, r.metrics.calls.WithLabelValues(string(outcome), "false")).GetCounter().GetValue(); got != n {
			t.Errorf("calls{outcome=%q} = %v, want %v", outcome, got, n)
		}
	}
}

func value(t *testing.T, m prometheus.Metric) *dto.Metric {
	t.Helper()

	var v dto.Metric
	if err := m.Write(&v); err != nil {
		t.Fatal(err)
	}

	return &v
}
