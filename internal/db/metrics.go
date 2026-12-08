package db

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/ellanetworks/ims/internal/tracing"
	"github.com/mattn/go-sqlite3"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	poolWrite = "write"
	poolRead  = "read"
	poolLocal = "local"
)

type metrics struct {
	duration *prometheus.HistogramVec
	errors   *prometheus.CounterVec
}

func newMetrics() metrics {
	m := metrics{
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:                            "ellaims_database_query_duration_seconds",
			Help:                            "Duration of database calls, statements, transaction and row scanning included, by connection pool.",
			Buckets:                         []float64{.0001, .00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 5},
			NativeHistogramBucketFactor:     1.1,
			NativeHistogramMaxBucketNumber:  100,
			NativeHistogramMinResetDuration: time.Hour,
		}, []string{"pool"}),
		errors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellaims_database_query_errors_total",
			Help: "Database calls that failed, by connection pool. A record not found or in conflict is a result, not a failure.",
		}, []string{"pool"}),
	}

	for _, pool := range []string{poolWrite, poolRead, poolLocal, poolSIPMessages} {
		m.duration.WithLabelValues(pool)
		m.errors.WithLabelValues(pool)
	}

	return m
}

func (d *DB) observe(ctx context.Context, method, pool string) (context.Context, func(*error)) {
	span := trace.SpanFromContext(ctx)
	if span.SpanContext().IsValid() {
		ctx, span = d.tracer.Start(ctx, "db."+method,
			trace.WithSpanKind(trace.SpanKindInternal), trace.WithAttributes(tracing.DBPoolKey.String(pool)))
	}

	start := time.Now()

	return ctx, func(err *error) {
		elapsed := time.Since(start).Seconds()

		if sc := span.SpanContext(); sc.IsSampled() {
			d.metrics.duration.WithLabelValues(pool).(prometheus.ExemplarObserver).ObserveWithExemplar(elapsed,
				prometheus.Labels{"trace_id": sc.TraceID().String(), "span_id": sc.SpanID().String()})
		} else {
			d.metrics.duration.WithLabelValues(pool).Observe(elapsed)
		}

		if failed(*err) {
			d.metrics.errors.WithLabelValues(pool).Inc()
			span.SetAttributes(errorType(*err))
			span.SetStatus(codes.Error, "")
		}

		span.End()
	}
}

func errorType(err error) attribute.KeyValue {
	var se sqlite3.Error

	switch {
	case errors.As(err, &se):
		return semconv.ErrorTypeKey.String(strconv.Itoa(int(se.ExtendedCode)))
	case errors.Is(err, ErrBusy):
		return semconv.ErrorTypeKey.String("busy")
	case errors.Is(err, context.DeadlineExceeded):
		return semconv.ErrorTypeKey.String("timeout")
	case errors.Is(err, context.Canceled):
		return semconv.ErrorTypeKey.String("canceled")
	}

	return semconv.ErrorType(err)
}

func failed(err error) bool {
	return err != nil && !slices.ContainsFunc(outcomes, func(o error) bool { return errors.Is(err, o) })
}

var outcomes = []error{
	ErrNotFound, ErrIdentityConflict, ErrSubscriptionExists, ErrDuplicateICID, ErrDuplicate, ErrLastPasswordAdmin,
	ErrTooManyUsers, ErrNoPassword, ErrOIDCDisabled, ErrOIDCChanged, ErrNotLinked, ErrNoUser, ErrNoRole,
	ErrLinkedElsewhere, ErrStateUsed,
}

func (d *DB) Collectors() []prometheus.Collector {
	return []prometheus.Collector{d.metrics.duration, d.metrics.errors, storageCollector{path: d.path, local: d.localPath}}
}

var storageDesc = prometheus.NewDesc(
	"ellaims_database_storage_bytes",
	"Size of the databases on disk, by file: the shared and node databases and their write-ahead logs.",
	[]string{"file"}, nil,
)

type storageCollector struct {
	path  string
	local string
}

func (c storageCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- storageDesc
}

func (c storageCollector) Collect(ch chan<- prometheus.Metric) {
	for _, f := range []struct{ label, path string }{
		{"main", c.path}, {"wal", c.path + "-wal"}, {"node", c.local}, {"node_wal", c.local + "-wal"},
	} {
		size, err := fileSize(f.path)
		if err != nil {
			ch <- prometheus.NewInvalidMetric(storageDesc, err)
			continue
		}

		ch <- prometheus.MustNewConstMetric(storageDesc, prometheus.GaugeValue, float64(size), f.label)
	}
}

func fileSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}

	if err != nil {
		return 0, err
	}

	return fi.Size(), nil
}
