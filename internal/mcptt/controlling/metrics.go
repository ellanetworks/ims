package controlling

import "github.com/prometheus/client_golang/prometheus"

const (
	changeStarted   = "started"
	changeCancelled = "cancelled"
	changeExpired   = "expired"
)

type Metrics struct {
	emergencies *prometheus.CounterVec
}

func NewMetrics() *Metrics {
	m := &Metrics{
		emergencies: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellaims_mcptt_group_emergencies_total",
			Help: "Changes of the in-progress emergency state of MCPTT groups on this node: started, cancelled by a user, " +
				"or expired at the emergency group time limit (TNG2).",
		}, []string{"change"}),
	}

	for _, c := range []string{changeStarted, changeCancelled, changeExpired} {
		m.emergencies.WithLabelValues(c)
	}

	return m
}

func (m *Metrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.emergencies}
}

func (m *Metrics) count(change string) {
	if m == nil {
		return
	}

	m.emergencies.WithLabelValues(change).Inc()
}
