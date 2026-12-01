package callrecords

import (
	"github.com/ellanetworks/ims/internal/db"
	"github.com/prometheus/client_golang/prometheus"
)

var Outcomes = []db.CallOutcome{
	db.OutcomeAnswered, db.OutcomeCancelled, db.OutcomeBusy, db.OutcomeRejected, db.OutcomeNoAnswer,
	db.OutcomeUnavailable, db.OutcomeFailed,
}

type metrics struct {
	active prometheus.Gauge
	calls  *prometheus.CounterVec
}

func newMetrics() metrics {
	m := metrics{
		active: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "ellaims_active_calls",
			Help: "Calls in progress: attempted and not yet ended.",
		}),
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellaims_calls_total",
			Help: "Calls that ended, by outcome and whether they were emergency calls, as their call records show it.",
		}, []string{"outcome", "emergency"}),
	}

	for _, o := range Outcomes {
		m.calls.WithLabelValues(string(o), "false")
		m.calls.WithLabelValues(string(o), "true")
	}

	return m
}

func (r *Recorder) Collectors() []prometheus.Collector {
	return []prometheus.Collector{r.metrics.active, r.metrics.calls}
}
