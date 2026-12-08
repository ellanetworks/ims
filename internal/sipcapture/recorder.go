package sipcapture

import (
	"context"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
)

const (
	DefaultQueueSize     = 8192
	DefaultBatchSize     = 500
	DefaultFlushInterval = 250 * time.Millisecond
	DefaultPruneInterval = time.Minute
)

type Store interface {
	InsertSIPMessages(ctx context.Context, msgs []db.SIPMessage) error
	PruneSIPMessages(ctx context.Context, before time.Time, maxBytes int64) (int64, error)
	SIPMessagesSize(ctx context.Context) (int64, error)
}

type Config struct {
	Store         Store
	Settings      func() settings.SIPMessages
	Trunk         func(f sip.Flow) string
	Now           func() time.Time
	Logger        *slog.Logger
	QueueSize     int
	BatchSize     int
	FlushInterval time.Duration
	PruneInterval time.Duration
}

type Status struct {
	Throttled bool
	Dropped   uint64
}

type entry struct {
	role string
	at   time.Time
	flow sip.Flow
	sent bool
	raw  []byte
}

type Recorder struct {
	cfg      Config
	queue    chan entry
	enabled  atomic.Bool
	limits   atomic.Pointer[settings.SIPMessages]
	internal atomic.Pointer[map[netip.Addr]struct{}]
	dropped  atomic.Uint64
	throttle atomic.Bool
	metrics  metrics

	mu        sync.Mutex
	lastDrops uint64
}

func New(cfg Config) *Recorder {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	if cfg.QueueSize <= 0 {
		cfg.QueueSize = DefaultQueueSize
	}

	if cfg.BatchSize <= 0 {
		cfg.BatchSize = DefaultBatchSize
	}

	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = DefaultFlushInterval
	}

	if cfg.PruneInterval <= 0 {
		cfg.PruneInterval = DefaultPruneInterval
	}

	r := &Recorder{cfg: cfg, queue: make(chan entry, cfg.QueueSize), metrics: newMetrics()}
	r.Apply(settings.DefaultSIPMessages())
	r.refresh()
	r.SetInternal(nil)

	return r
}

func (r *Recorder) Apply(s settings.SIPMessages) {
	r.limits.Store(&s)
	r.enabled.Store(s.Enabled)
}

func (r *Recorder) SetInternal(addrs []netip.Addr) {
	set := make(map[netip.Addr]struct{}, len(addrs))
	for _, a := range addrs {
		set[a.Unmap()] = struct{}{}
	}

	r.internal.Store(&set)
}

func (r *Recorder) Status() Status {
	return Status{Throttled: r.throttle.Load(), Dropped: r.dropped.Load()}
}

func (r *Recorder) Capture(role string, f sip.Flow, sent bool, raw []byte) {
	if role == "" || !r.enabled.Load() {
		return
	}

	if _, ok := (*r.internal.Load())[f.Remote.Addr().Unmap()]; ok {
		return
	}

	e := entry{role: role, at: r.cfg.Now(), flow: f, sent: sent, raw: append([]byte(nil), raw...)}

	select {
	case r.queue <- e:
	default:
		r.dropped.Add(1)
		r.throttle.Store(true)
		r.metrics.dropped.Inc()
	}
}

func (r *Recorder) Run(ctx context.Context) {
	r.refresh()

	var wg sync.WaitGroup

	wg.Go(func() { r.prune(ctx) })

	r.write(ctx)
	wg.Wait()
}

func (r *Recorder) write(ctx context.Context) {
	ticker := time.NewTicker(r.cfg.FlushInterval)
	defer ticker.Stop()

	batch := make([]db.SIPMessage, 0, r.cfg.BatchSize)

	flush := func(ctx context.Context) {
		if len(batch) == 0 {
			return
		}

		if err := r.cfg.Store.InsertSIPMessages(ctx, batch); err != nil && ctx.Err() == nil {
			r.cfg.Logger.WarnContext(ctx, "recording SIP messages failed", slog.Int("messages", len(batch)), slog.Any("error", err))
		}

		batch = batch[:0]
	}

	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case e := <-r.queue:
					batch = r.add(batch, e)
				default:
					flush(context.WithoutCancel(ctx))
					return
				}
			}
		case e := <-r.queue:
			if batch = r.add(batch, e); len(batch) >= r.cfg.BatchSize {
				flush(ctx)
			}
		case <-ticker.C:
			flush(ctx)
			r.settle()
			r.refresh()
		}
	}
}

func (r *Recorder) add(batch []db.SIPMessage, e entry) []db.SIPMessage {
	m, ok := r.message(e)
	if !ok {
		return batch
	}

	r.metrics.messages.WithLabelValues(m.Role, string(m.Direction)).Inc()

	return append(batch, m)
}

func (r *Recorder) refresh() {
	if r.cfg.Settings != nil {
		r.Apply(r.cfg.Settings())
	}
}

func (r *Recorder) settle() {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := r.dropped.Load()
	if n == r.lastDrops {
		r.throttle.Store(false)
	}

	r.lastDrops = n
}

func (r *Recorder) message(e entry) (db.SIPMessage, bool) {
	role := e.role

	msg, err := sip.Parse(e.raw)
	if err != nil {
		return db.SIPMessage{}, false
	}

	m := db.SIPMessage{
		Timestamp: e.at, Direction: db.SIPReceived, Role: role, Interface: Interface(role),
		Transport: strings.ToLower(string(e.flow.Transport)), Local: e.flow.Local, Remote: e.flow.Remote,
		Size: len(e.raw), Raw: e.raw,
	}

	if e.sent {
		m.Direction = db.SIPSent
	}

	if r.cfg.Trunk != nil && e.role == RoleIBCF {
		m.TrunkID = r.cfg.Trunk(e.flow)
	}

	h := msg.Env().Header
	m.CallID, m.ICID = h.CallID(), h.ICID()

	if from, err := h.From(); err == nil {
		m.From = from.URI.String()
	}

	if to, err := h.To(); err == nil {
		m.To = to.URI.String()
	}

	if pai, err := h.Addresses("P-Asserted-Identity"); err == nil && len(pai) > 0 {
		m.Asserted = pai[0].URI.String()
	}

	switch msg := msg.(type) {
	case *sip.Request:
		m.Method, m.RequestURI, m.IMPI = msg.Method, msg.URI.String(), impi(h)
	case *sip.Response:
		m.Status, m.Reason = msg.StatusCode, msg.Reason

		if cseq, err := h.CSeq(); err == nil {
			m.Method = cseq.Method
		}
	}

	if m.Method == "" || m.CallID == "" {
		return db.SIPMessage{}, false
	}

	return m, true
}

func impi(h sip.Header) string {
	for _, name := range []string{"Authorization", "Proxy-Authorization"} {
		for _, v := range h.Values(name) {
			a, err := sip.ParseAuth(v)
			if err != nil || !strings.EqualFold(a.Scheme, "Digest") {
				continue
			}

			if u, _ := a.Params.Get("username"); u != "" {
				return sip.Unquote(u)
			}
		}
	}

	return ""
}
