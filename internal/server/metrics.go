package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/cx"
	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/core/diameter/s6c"
	"github.com/ellanetworks/core/diameter/sgd"
	"github.com/ellanetworks/core/diameter/sh"
	"github.com/ellanetworks/core/diameter/tgpp"
	"github.com/ellanetworks/ims/internal/api"
	"github.com/ellanetworks/ims/internal/callrecords"
	"github.com/ellanetworks/ims/internal/cluster"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/ibcf"
	"github.com/ellanetworks/ims/internal/ipsmgw"
	"github.com/ellanetworks/ims/internal/mcptt/controlling"
	"github.com/ellanetworks/ims/internal/regmetrics"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/internal/trgw"
	"github.com/ellanetworks/ims/internal/trunkmon"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/version"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	versioncollector "github.com/prometheus/client_golang/prometheus/collectors/version"
)

const registeredTimeout = 2 * time.Second

const (
	interfaceCx  = "cx"
	interfaceRx  = "rx"
	interfaceN5  = "n5"
	interfaceSh  = "sh"
	interfaceS6c = "s6c"
	interfaceSGd = "sgd"
)

const (
	peerSuccess = "success"
	peerFailure = "failure"
	peerError   = "error"
	peerTimeout = "timeout"
)

var sipMethods = []string{
	"REGISTER", "INVITE", "BYE", "CANCEL", "UPDATE", "PRACK", "MESSAGE", "SUBSCRIBE", "NOTIFY", "OPTIONS",
}

const sipOtherMethod = "other"

type metrics struct {
	registry      *prometheus.Registry
	registrations *regmetrics.Registrations

	sipResponses *prometheus.CounterVec
	sipDuration  *prometheus.HistogramVec
	peerRequests *prometheus.CounterVec
	peerDuration *prometheus.HistogramVec
	ipsmgw       *ipsmgw.Metrics
	requests     *api.RequestMetrics
	ibcf         *ibcf.Metrics
	trunks       *trunkmon.Metrics
	trunkMedia   *trgw.Metrics
	mcptt        *controlling.Metrics
	readiness    *readinessMetrics
}

func newMetrics(database *db.DB, node *cluster.Node, records *callrecords.Recorder,
	peers func() ([]settings.Peer, []diameter.PeerStatus), trunks func() []settings.Trunk,
) (*metrics, error) {
	m := &metrics{
		registry:      prometheus.NewRegistry(),
		registrations: regmetrics.New(),
		ipsmgw:        ipsmgw.NewMetrics(),
		requests:      api.NewRequestMetrics(),
		ibcf:          ibcf.NewMetrics(),
		trunks:        trunkmon.NewMetrics(),
		trunkMedia:    trgw.NewMetrics(),
		mcptt:         controlling.NewMetrics(),
		readiness:     newReadinessMetrics(),
		sipResponses: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellaims_sip_responses_total",
			Help: "Final responses the P-CSCF sent to UEs, by method and status class.",
		}, []string{"method", "class"}),
		sipDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "ellaims_sip_request_duration_seconds",
			Help: "Time from a request of a phone to the final response the P-CSCF sent, by method and status class, " +
				"the answer of the far end included when the request is forwarded. INVITE is left out: its final " +
				"response waits for the callee.",
			Buckets:                         []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60},
			NativeHistogramBucketFactor:     1.1,
			NativeHistogramMaxBucketNumber:  100,
			NativeHistogramMinResetDuration: time.Hour,
		}, []string{"method", "class"}),
		peerRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellaims_peer_requests_total",
			Help: "Requests to the HSS (cx, and sh and s6c of the IP-SM-GW), to the policy function (rx, n5), and " +
				"of the IP-SM-GW to SMSCs, MMEs and SMSFs (sgd), by interface and result: success, failure (answered " +
				"with an error), error (not answered) and timeout.",
		}, []string{"interface", "result"}),
		peerDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "ellaims_peer_request_duration_seconds",
			Help: "Duration of requests to the HSS (cx, and sh and s6c of the IP-SM-GW), to the policy function (rx, n5), " +
				"and of the IP-SM-GW to SMSCs, MMEs and SMSFs (sgd), by interface.",
			Buckets:                         []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
			NativeHistogramBucketFactor:     1.1,
			NativeHistogramMaxBucketNumber:  100,
			NativeHistogramMinResetDuration: time.Hour,
		}, []string{"interface"}),
	}

	for _, method := range append(sipMethods, sipOtherMethod) {
		for class := 2; class <= 6; class++ {
			m.sipResponses.WithLabelValues(method, strconv.Itoa(class)+"xx")
		}
	}

	for _, iface := range []string{interfaceCx, interfaceRx, interfaceN5, interfaceSh, interfaceS6c, interfaceSGd} {
		m.peerDuration.WithLabelValues(iface)

		for _, result := range []string{peerSuccess, peerFailure, peerError, peerTimeout} {
			m.peerRequests.WithLabelValues(iface, result)
		}
	}

	v := version.Get()

	build := prometheus.Labels{"version": v.Version}
	if v.Revision != "" {
		build["revision"] = v.Revision
	}

	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		versioncollector.NewCollector("ellaims", versioncollector.WithExtraConstLabels(build)),
		registeredCollector{database},
		diameterPeersCollector{peers},
		trunkInfoCollector{trunks},
		m.sipResponses,
		m.sipDuration,
		m.peerRequests,
		m.peerDuration,
	)

	if err := cluster.RegisterRaftMetrics(m.registry); err != nil {
		return nil, fmt.Errorf("register raft metrics: %w", err)
	}

	m.registry.MustRegister(node.Collectors()...)
	m.registry.MustRegister(database.Collectors()...)
	m.registry.MustRegister(records.Collectors()...)
	m.registry.MustRegister(m.registrations.Collectors()...)
	m.registry.MustRegister(m.ipsmgw.Collectors()...)
	m.registry.MustRegister(m.requests.Collectors()...)
	m.registry.MustRegister(m.ibcf.Collectors()...)
	m.registry.MustRegister(m.trunks.Collectors()...)
	m.registry.MustRegister(m.trunkMedia.Collectors()...)
	m.registry.MustRegister(m.mcptt.Collectors()...)
	m.registry.MustRegister(m.readiness.collectors()...)

	return m, nil
}

var trunkInfoDesc = prometheus.NewDesc(
	"ellaims_trunk_info",
	"SIP trunks configured, with value 1: the name of each trunk by ID.",
	[]string{"trunk", "name"}, nil,
)

type trunkInfoCollector struct {
	trunks func() []settings.Trunk
}

func (c trunkInfoCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- trunkInfoDesc
}

func (c trunkInfoCollector) Collect(ch chan<- prometheus.Metric) {
	for _, t := range c.trunks() {
		ch <- prometheus.MustNewConstMetric(trunkInfoDesc, prometheus.GaugeValue, 1, t.ID, t.Name)
	}
}

var registeredDesc = prometheus.NewDesc(
	"ellaims_registered_subscribers",
	"Subscribers registered now: the private identities with a binding that has not expired.",
	nil, nil,
)

type registeredCollector struct {
	database *db.DB
}

func (c registeredCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- registeredDesc
}

func (c registeredCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), registeredTimeout)
	defer cancel()

	n, err := c.database.CountRegisteredIMPIs(ctx, time.Now())
	if err != nil {
		ch <- prometheus.NewInvalidMetric(registeredDesc, err)
		return
	}

	ch <- prometheus.MustNewConstMetric(registeredDesc, prometheus.GaugeValue, float64(n))
}

func (m *metrics) sipResponse(req *sip.Request, res *sip.Response, elapsed time.Duration) {
	if res == nil || res.StatusCode < 200 || res.StatusCode > 699 {
		return
	}

	method := sipOtherMethod
	if slices.Contains(sipMethods, req.Method) {
		method = req.Method
	}

	class := strconv.Itoa(res.StatusCode/100) + "xx"
	m.sipResponses.WithLabelValues(method, class).Inc()

	if method != "INVITE" {
		m.sipDuration.WithLabelValues(method, class).Observe(elapsed.Seconds())
	}
}

func (m *metrics) peerRequest(iface, result string, elapsed time.Duration) {
	m.peerRequests.WithLabelValues(iface, result).Inc()
	m.peerDuration.WithLabelValues(iface).Observe(elapsed.Seconds())
}

func (m *metrics) observeN5(status int, err error, elapsed time.Duration) {
	result := peerSuccess

	switch {
	case status != 0 && (status < 200 || status >= 300):
		result = peerFailure
	case status == 0 && errors.Is(err, context.DeadlineExceeded):
		result = peerTimeout
	case status == 0:
		result = peerError
	}

	m.peerRequest(interfaceN5, result, elapsed)
}

type observedDiameter struct {
	*diameter.Node

	m *metrics
}

func (d observedDiameter) Send(ctx context.Context, req *diameter.Message, opts ...diameter.RequestOption,
) (*diameter.Message, error) {
	var iface string

	switch req.ApplicationID {
	case cx.ApplicationID:
		iface = interfaceCx
	case rx.ApplicationID:
		iface = interfaceRx
	case sh.ApplicationID:
		iface = interfaceSh
	case s6c.ApplicationID:
		iface = interfaceS6c
	case sgd.ApplicationID:
		iface = interfaceSGd
	default:
		return d.Node.Send(ctx, req, opts...)
	}

	start := time.Now()
	ans, err := d.Node.Send(ctx, req, opts...)
	d.m.peerRequest(iface, diameterResult(ans, err), time.Since(start))

	return ans, err
}

func diameterResult(ans *diameter.Message, err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return peerTimeout
	case err != nil:
		return peerError
	}

	r, err := tgpp.ParseResult(ans)

	switch {
	case err != nil:
		return peerError
	case r.Success():
		return peerSuccess
	default:
		return peerFailure
	}
}

var diameterPeerUpDesc = prometheus.NewDesc(
	"ellaims_diameter_peer_up",
	"Whether the connection to a Diameter peer is open (1) or not (0), by peer and application.",
	[]string{"peer", "application"}, nil,
)

type diameterPeersCollector struct {
	peers func() ([]settings.Peer, []diameter.PeerStatus)
}

func (c diameterPeersCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- diameterPeerUpDesc
}

func (c diameterPeersCollector) Collect(ch chan<- prometheus.Metric) {
	peers, statuses := c.peers()

	open := map[string]bool{}
	for _, st := range statuses {
		open[st.ID] = st.State == diameter.PeerOpen
	}

	for _, p := range peers {
		up := 0.0
		if open[p.ID] {
			up = 1
		}

		for _, app := range p.Applications {
			ch <- prometheus.MustNewConstMetric(diameterPeerUpDesc, prometheus.GaugeValue, up, p.ID, string(app))
		}
	}
}
