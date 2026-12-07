package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/internal/listen"
	"github.com/ellanetworks/ims/sip/internal/sockopt"
)

const (
	MaxUDPRequest = 1300

	DefaultIdleTimeout         = time.Hour
	DefaultFirstMessageTimeout = 20 * time.Second
	DefaultDialTimeout         = 10 * time.Second
	DefaultFallbackTimeout     = 2 * time.Second
	DefaultWriteTimeout        = 10 * time.Second

	DefaultMaxConnections = 2048

	maxDatagram   = 65535
	udpReadBuffer = 4 << 20

	minRetryBackoff = 5 * time.Millisecond
	maxRetryBackoff = time.Second
)

var (
	ErrClosed = errors.New("sip/transport: closed")

	ErrNoListener = errors.New("sip/transport: no listener on the local address")

	ErrUnsupportedTransport = errors.New("sip/transport: unsupported transport")

	ErrConnectionLost = errors.New("sip/transport: connection lost")

	ErrNoTLSConfig = errors.New("sip/transport: no TLS configuration")
)

type Handler interface {
	HandleMessage(m sip.Message)

	HandleParseError(err *sip.ParseError)
}

type Config struct {
	Handler Handler
	Logger  *slog.Logger

	Dial func(ctx context.Context, d *net.Dialer, network, address string) (net.Conn, error)

	Control func(network, address string, c syscall.RawConn) error

	MaxMessageSize int

	MaxConnections int

	Admission func(local, remote netip.AddrPort) Admission

	Accept func(local, remote netip.AddrPort) bool

	IdleTimeout         time.Duration
	FirstMessageTimeout time.Duration
	DialTimeout         time.Duration
	FallbackTimeout     time.Duration

	LargeUDP     bool
	WriteTimeout time.Duration

	Trace func(m sip.Message, f sip.Flow, sent bool)

	Capture func(f sip.Flow, sent bool, raw []byte)

	OnListenerFailed func(local netip.AddrPort, err error)

	OnConnectionLost func(f sip.Flow, err error)

	TLSClientOptions func(f sip.Flow) (TLSOptions, error)
}

type Admission struct {
	PerSource   int
	Untrusted   bool
	IdleTimeout time.Duration
}

type Transport struct {
	handler      Handler
	log          *slog.Logger
	dialFunc     func(ctx context.Context, d *net.Dialer, network, address string) (net.Conn, error)
	control      func(network, address string, c syscall.RawConn) error
	maxSize      int
	maxConns     int
	admission    func(local, remote netip.AddrPort) Admission
	acceptFunc   func(local, remote netip.AddrPort) bool
	idleTimeout  time.Duration
	firstTimeout time.Duration
	dialTimeout  time.Duration
	fallback     time.Duration
	largeUDP     bool
	writeTimeout time.Duration
	trace        func(m sip.Message, f sip.Flow, sent bool)
	capture      func(f sip.Flow, sent bool, raw []byte)
	onFailed     func(local netip.AddrPort, err error)
	onLost       func(f sip.Flow, err error)
	tlsClient    func(f sip.Flow) (TLSOptions, error)

	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	closed    bool
	listeners map[netip.AddrPort]*listener
	secure    map[netip.AddrPort]*listener
	conns     map[sip.Flow]*conn
	peers     map[peerKey][]*conn
	inbound   map[source]int
	untrusted int
	wg        sync.WaitGroup

	handshaking atomic.Int64

	pongs *pongs
}

type listener struct {
	local netip.AddrPort
	udp   *net.UDPConn
	tcp   *net.TCPListener
	tls   *tls.Config
	hold  io.Closer
	buf   []byte
}

func New(cfg Config) *Transport {
	if cfg.Handler == nil {
		panic("sip/transport: nil Handler")
	}

	t := &Transport{
		handler:      cfg.Handler,
		log:          cfg.Logger,
		dialFunc:     cfg.Dial,
		control:      cfg.Control,
		maxSize:      cfg.MaxMessageSize,
		maxConns:     cfg.MaxConnections,
		admission:    cfg.Admission,
		acceptFunc:   cfg.Accept,
		idleTimeout:  cfg.IdleTimeout,
		firstTimeout: cfg.FirstMessageTimeout,
		dialTimeout:  cfg.DialTimeout,
		fallback:     cfg.FallbackTimeout,
		largeUDP:     cfg.LargeUDP,
		writeTimeout: cfg.WriteTimeout,
		trace:        cfg.Trace,
		capture:      cfg.Capture,
		onFailed:     cfg.OnListenerFailed,
		onLost:       cfg.OnConnectionLost,
		tlsClient:    cfg.TLSClientOptions,
		listeners:    make(map[netip.AddrPort]*listener),
		secure:       make(map[netip.AddrPort]*listener),
		conns:        make(map[sip.Flow]*conn),
		peers:        make(map[peerKey][]*conn),
		inbound:      make(map[source]int),
		pongs:        newPongs(),
	}

	t.ctx, t.cancel = context.WithCancel(context.Background())

	if t.log == nil {
		t.log = slog.Default()
	}

	if t.maxSize <= 0 {
		t.maxSize = sip.DefaultMaxMessageSize
	}

	if t.maxConns <= 0 {
		t.maxConns = defaultMaxConnections(openFileLimit())
	}

	if t.idleTimeout <= 0 {
		t.idleTimeout = DefaultIdleTimeout
	}

	if t.firstTimeout <= 0 {
		t.firstTimeout = DefaultFirstMessageTimeout
	}

	if t.dialTimeout <= 0 {
		t.dialTimeout = DefaultDialTimeout
	}

	if t.fallback <= 0 {
		t.fallback = DefaultFallbackTimeout
	}

	if t.writeTimeout <= 0 {
		t.writeTimeout = DefaultWriteTimeout
	}

	if t.dialFunc == nil {
		t.dialFunc = func(ctx context.Context, d *net.Dialer, network, address string) (net.Conn, error) {
			return d.DialContext(ctx, network, address)
		}
	}

	return t
}

func (t *Transport) Listen(ctx context.Context, local netip.AddrPort) (netip.AddrPort, error) {
	local = unmap(local)
	if !local.Addr().IsValid() || local.Addr().IsUnspecified() || local.Addr().Zone() != "" {
		return netip.AddrPort{}, fmt.Errorf("sip/transport: listen on %s: a specific IP address is required", local)
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return netip.AddrPort{}, ErrClosed
	}

	if _, ok := t.listeners[local]; ok {
		return netip.AddrPort{}, fmt.Errorf("sip/transport: already listening on %s", local)
	}

	l, err := bind(ctx, local, t.control)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("sip/transport: listen on %s: %w", local, err)
	}

	t.listeners[l.local] = l
	t.wg.Add(2)

	go t.readUDP(l)
	go t.accept(l)

	t.log.Debug("SIP listening", slog.String("local", l.local.String()))

	return l.local, nil
}

func bind(ctx context.Context, local netip.AddrPort, control func(network, address string, c syscall.RawConn) error) (*listener, error) {
	if local.Port() != 0 {
		if err := sockopt.CheckNoListener(local); errors.Is(err, syscall.EADDRINUSE) {
			return nil, fmt.Errorf("port held by another socket: %w", err)
		} else if err != nil {
			return nil, err
		}
	}

	tl, udp, err := listen.Pair(ctx, local, control)
	if err != nil {
		return nil, err
	}

	_ = udp.SetReadBuffer(udpReadBuffer)

	return &listener{local: unmap(tl.Addr().(*net.TCPAddr).AddrPort()), udp: udp, tcp: tl}, nil
}

func (t *Transport) Sockets(local netip.AddrPort) ([]syscall.RawConn, error) {
	t.mu.Lock()
	l, ok := t.listeners[unmap(local)]
	t.mu.Unlock()

	if !ok {
		return nil, fmt.Errorf("sip/transport: not listening on %s", local)
	}

	u, err := l.udp.SyscallConn()
	if err != nil {
		return nil, err
	}

	c, err := l.tcp.SyscallConn()
	if err != nil {
		return nil, err
	}

	return []syscall.RawConn{u, c}, nil
}

func (t *Transport) Send(ctx context.Context, m sip.Message) error {
	var err error

	switch m := m.(type) {
	case *sip.Request:
		err = t.sendRequest(ctx, m)
	case *sip.Response:
		err = t.sendResponse(ctx, m)
	}

	if err != nil {
		return fmt.Errorf("sip/transport: send %s: %w", m.StartLine(), err)
	}

	return nil
}

func (t *Transport) SendOnFlow(ctx context.Context, m sip.Message) error {
	if err := t.sendOnFlow(ctx, m); err != nil {
		return fmt.Errorf("sip/transport: send %s: %w", m.StartLine(), err)
	}

	return nil
}

func (t *Transport) traced(m sip.Message, f sip.Flow, sent bool) {
	if t.trace != nil {
		t.trace(m, f, sent)
	}
}

func (t *Transport) captured(f sip.Flow, sent bool, raw []byte, err error) error {
	if err == nil && t.capture != nil {
		t.capture(f, sent, raw)
	}

	return err
}

func (t *Transport) sendUDPTraced(l *listener, m sip.Message, f sip.Flow, b []byte) error {
	t.traced(m, f, true)

	return t.captured(f, true, b, sendUDP(l, f.Remote, b))
}

func (t *Transport) sendTCPTraced(ctx context.Context, m sip.Message, f sip.Flow, b []byte, dial bool) error {
	_, request := m.(*sip.Request)

	c, err := t.conn(ctx, f, dial, request)
	if err != nil {
		return err
	}

	t.traced(m, f, true)

	return t.captured(f, true, b, t.write(c, b))
}

func (t *Transport) sendOnFlow(ctx context.Context, m sip.Message) error {
	f := normalize(m.Env().Flow)
	if !f.Remote.IsValid() {
		return errors.New("no remote address in the flow")
	}

	l, err := t.listener(f)
	if err != nil {
		return err
	}

	switch f.Transport {
	case sip.UDP:
		err = t.sendUDPTraced(l, m, f, m.Bytes())
	case sip.TCP, sip.TLS:
		ensureContentLength(m.Env())
		err = t.sendTCPTraced(ctx, m, f, m.Bytes(), true)
	}

	if err != nil {
		return err
	}

	m.Env().Flow = f

	return nil
}

func ensureContentLength(env *sip.Envelope) {
	if !env.Header.Has("Content-Length") {
		env.Header.Set("Content-Length", strconv.Itoa(len(env.Body)))
	}
}

func (t *Transport) sendRequest(ctx context.Context, r *sip.Request) error {
	if r.Flow.Transport == sip.UDP && !t.largeUDP && len(r.Bytes()) > MaxUDPRequest {
		return t.sendLargeRequest(ctx, r)
	}

	return t.sendOnFlow(ctx, r)
}

func (t *Transport) sendLargeRequest(ctx context.Context, r *sip.Request) error {
	f := normalize(r.Flow)
	if !f.Remote.IsValid() {
		return errors.New("no remote address in the flow")
	}

	l, err := t.listener(f)
	if err != nil {
		return err
	}

	saved := r.Header.Clone()

	via, err := r.Header.TopVia()
	if err != nil {
		return err
	}

	via.Transport = sip.TCP
	if err := r.Header.SetTopVia(via); err != nil {
		return err
	}

	ensureContentLength(&r.Envelope)

	tf := f
	tf.Transport = sip.TCP

	tcpCtx, cancel := context.WithTimeout(ctx, t.fallback)
	err = t.sendTCPTraced(tcpCtx, r, tf, r.Bytes(), true)

	cancel()

	if err == nil {
		r.Flow = tf
		return nil
	}

	r.Header = saved

	if ctx.Err() != nil || !tcpFailed(err) {
		return err
	}

	t.log.Debug("TCP failed, sending large request over UDP", slog.String("remote", f.Remote.String()), slog.Any("error", err))

	if err := t.sendUDPTraced(l, r, f, r.Bytes()); err != nil {
		return err
	}

	r.Flow = f

	return nil
}

// RFC 3261 section 18.1.1
func tcpFailed(err error) bool {
	var ne net.Error

	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ENOPROTOOPT) ||
		errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()
}

func (t *Transport) sendResponse(ctx context.Context, r *sip.Response) error {
	f := normalize(r.Flow)

	l, err := t.listener(f)
	if err != nil {
		return err
	}

	via, err := r.Header.TopVia()
	if err != nil {
		return err
	}

	if f.Transport != sip.UDP {
		ensureContentLength(&r.Envelope)
	}

	b := r.Bytes()

	switch f.Transport {
	case sip.UDP:
		if f.Remote, err = udpDestination(via); err != nil {
			return err
		}

		if err := t.sendUDPTraced(l, r, f, b); err != nil {
			return err
		}
	case sip.TCP, sip.TLS:
		err := t.sendTCPTraced(ctx, r, f, b, false)
		if err != nil && ctx.Err() == nil {
			if f.Remote, err = tcpDestination(via, f.Transport); err != nil {
				return err
			}

			err = t.sendTCPTraced(ctx, r, f, b, true)
		}

		if err != nil {
			return err
		}
	}

	r.Flow = f

	return nil
}

func (t *Transport) listener(f sip.Flow) (*listener, error) {
	listeners := t.listeners

	switch f.Transport {
	case sip.UDP, sip.TCP:
	case sip.TLS:
		listeners = t.secure
	default:
		return nil, fmt.Errorf("%w %q", ErrUnsupportedTransport, f.Transport)
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return nil, ErrClosed
	}

	l, ok := listeners[f.Local]
	if !ok {
		return nil, fmt.Errorf("%w %s", ErrNoListener, f.Local)
	}

	return l, nil
}

func sendUDP(l *listener, to netip.AddrPort, b []byte) error {
	if to.Addr().Is4() != l.local.Addr().Is4() {
		return fmt.Errorf("cannot send from %s to %s", l.local, to)
	}

	_, err := l.udp.WriteToUDPAddrPort(b, to)

	return err
}

func (t *Transport) CloseFlow(f sip.Flow) {
	f = normalize(f)

	t.mu.Lock()
	defer t.mu.Unlock()

	if c := t.conns[f]; c != nil {
		c.abort()
	}
}

func socketFailed(err error) bool {
	return errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.EBADF) || errors.Is(err, syscall.ENOTSOCK)
}

func udpFailed(err error) bool {
	return socketFailed(err) || errors.Is(err, syscall.ECONNABORTED)
}

func retryBackoff(d time.Duration) time.Duration {
	return min(max(2*d, minRetryBackoff), maxRetryBackoff)
}

func (t *Transport) pause(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return true
	case <-t.ctx.Done():
		return false
	}
}

// RFC 3261 section 18.2.1
func (t *Transport) fail(l *listener, err error) {
	t.mu.Lock()

	listeners := t.listeners
	if l.tls != nil {
		listeners = t.secure
	}

	if t.closed || listeners[l.local] != l {
		t.mu.Unlock()
		return
	}

	delete(listeners, l.local)
	t.mu.Unlock()

	l.close()

	t.log.Error("SIP listener failed", slog.String("local", l.local.String()), slog.Any("error", err))

	if t.onFailed != nil {
		go t.onFailed(l.local, err)
	}
}

func (l *listener) close() {
	if l.hold != nil {
		_ = l.hold.Close()
	}

	if l.tcp != nil {
		_ = l.tcp.Close()
	}

	if l.udp != nil {
		_ = l.udp.Close()
	}
}

func (t *Transport) Close() error {
	t.mu.Lock()

	if t.closed {
		t.mu.Unlock()
		return nil
	}

	t.closed = true
	t.cancel()

	for _, l := range t.listeners {
		l.close()
	}

	for _, l := range t.secure {
		l.close()
	}

	for _, c := range t.conns {
		c.close()
	}

	t.mu.Unlock()

	t.wg.Wait()

	return nil
}

func (t *Transport) readUDP(l *listener) {
	defer t.wg.Done()

	l.buf = make([]byte, maxDatagram)
	buf := l.buf

	var backoff time.Duration

	for {
		n, src, err := l.udp.ReadFromUDPAddrPort(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}

		if err != nil && udpFailed(err) {
			t.fail(l, err)
			return
		}

		if err != nil {
			backoff = retryBackoff(backoff)
			t.log.Warn("UDP read failed", slog.String("local", l.local.String()), slog.Any("error", err),
				slog.Duration("retry", backoff))

			if !t.pause(backoff) {
				return
			}

			continue
		}

		backoff = 0

		data := buf[:n]
		if src.Port() == 0 || sip.IsKeepalive(data) {
			continue
		}

		if isSTUN(data) {
			if res := stunBindingReply(data, src); res != nil {
				_, _ = l.udp.WriteToUDPAddrPort(res, src)
			}

			t.udpPong(data)

			continue
		}

		f := sip.Flow{Transport: sip.UDP, Local: l.local, Remote: unmap(src)}

		m, err := sip.Parse(data)
		if err != nil {
			t.malformed(err, f)
			continue
		}

		t.deliver(m, f, data)
	}
}

func (t *Transport) deliver(m sip.Message, f sip.Flow, raw []byte) {
	m.Env().Flow = f

	t.traced(m, f, false)
	_ = t.captured(f, false, raw, nil)

	switch m := m.(type) {
	case *sip.Request:
		if err := stampVia(m); err != nil {
			t.log.Debug("dropped request without a usable Via", slog.String("flow", f.String()), slog.Any("error", err))
			return
		}
	case *sip.Response:
		if err := m.Validate(); err != nil {
			t.log.Debug("dropped invalid response", slog.String("flow", f.String()), slog.Any("error", err))
			return
		}
	}

	t.handler.HandleMessage(m)
}

func (t *Transport) malformed(err error, f sip.Flow) {
	var perr *sip.ParseError
	if !errors.As(err, &perr) || perr.Request == nil {
		t.log.Debug("dropped malformed message", slog.String("flow", f.String()), slog.Any("error", err))
		return
	}

	perr.Request.Flow = f

	if err := stampVia(perr.Request); err != nil {
		t.log.Debug("dropped malformed request without a usable Via", slog.String("flow", f.String()), slog.Any("error", err))
		return
	}

	t.handler.HandleParseError(perr)
}

func network(prefix string, a netip.Addr) string {
	if a.Is4() {
		return prefix + "4"
	}

	return prefix + "6"
}

func unmap(ap netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

func normalize(f sip.Flow) sip.Flow {
	f.Local = unmap(f.Local)
	if f.Remote.IsValid() {
		f.Remote = unmap(f.Remote)
	}

	return f
}

func defaultMaxConnections(openFiles int) int {
	if n := openFiles / 4 * 3; n > 0 {
		return n
	}

	return DefaultMaxConnections
}
