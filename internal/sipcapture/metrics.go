package sipcapture

import (
	"github.com/ellanetworks/ims/internal/db"
	"github.com/prometheus/client_golang/prometheus"
)

type metrics struct {
	messages *prometheus.CounterVec
	dropped  prometheus.Counter
	size     prometheus.Gauge
}

func newMetrics() metrics {
	m := metrics{
		messages: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellaims_sip_messages_recorded_total",
			Help: "SIP messages recorded for inspection, by the function that handled them and direction.",
		}, []string{"role", "direction"}),
		dropped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ellaims_sip_messages_dropped_total",
			Help: "SIP messages not recorded because the recorder could not keep up.",
		}),
		size: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "ellaims_sip_messages_store_bytes",
			Help: "Size of this node's SIP message database.",
		}),
	}

	for _, role := range Roles {
		for _, d := range []db.SIPDirection{db.SIPReceived, db.SIPSent} {
			m.messages.WithLabelValues(role, string(d))
		}
	}

	return m
}

func (r *Recorder) Collectors() []prometheus.Collector {
	return []prometheus.Collector{r.metrics.messages, r.metrics.dropped, r.metrics.size}
}
