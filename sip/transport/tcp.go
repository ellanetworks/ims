package transport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/internal/sockopt"
)

var errNoConn = errors.New("no connection for the flow")

var crlf = []byte("\r\n")

const (
	drainTimeout = time.Second
	flushPoll    = 10 * time.Millisecond
)

type conn struct {
	flow    sip.Flow
	ready   chan struct{}
	done    chan struct{}
	nc      net.Conn
	tcp     *net.TCPConn
	err     error
	inbound bool
	slot    *slot
	peers   []*x509.Certificate
	first   time.Time

	wmu    sync.Mutex
	active atomic.Int64
	closed atomic.Bool
	ponged atomic.Bool
}

func newConn(f sip.Flow) *conn {
	return &conn{flow: f, ready: make(chan struct{}), done: make(chan struct{})}
}

func (c *conn) touch() {
	c.active.Store(time.Now().UnixNano())
}

func (c *conn) lastActive() time.Time {
	return time.Unix(0, c.active.Load())
}

func (c *conn) close() {
	c.closed.Store(true)

	if c.tcp == nil {
		return
	}

	if tc, ok := c.nc.(*tls.Conn); ok {
		go closeTLS(tc, c.tcp)
		return
	}

	_ = c.tcp.Close()
}

// RFC 8446 section 6.1
func closeTLS(tc *tls.Conn, raw *net.TCPConn) {
	timer := time.AfterFunc(drainTimeout, func() { _ = raw.Close() })
	defer timer.Stop()

	_ = tc.Close()
}

func (c *conn) abort() {
	c.closed.Store(true)

	if c.tcp != nil {
		_ = c.tcp.SetLinger(0)
		_ = c.tcp.Close()
	}
}

func (t *Transport) write(c *conn, b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	_ = c.nc.SetWriteDeadline(time.Now().Add(t.writeTimeout))

	if _, err := c.nc.Write(b); err != nil {
		c.close()
		return err
	}

	c.touch()

	return nil
}

func (t *Transport) conn(ctx context.Context, f sip.Flow, dial, request bool) (*conn, error) {
	return t.acquire(ctx, f, dial, request, false)
}

// SIPconnect 2.0 section 17.2
// RFC 5922 section 7.3
func (t *Transport) acquire(ctx context.Context, f sip.Flow, dial, request, own bool) (*conn, error) {
	strict := request && f.Transport == sip.TLS

	var v *verifier
	if strict {
		v = t.reuseVerifier(f)
	}

	for range 2 {
		c, err := t.pooled(f, dial, strict, v)
		if err != nil {
			return nil, err
		}

		if _, err := t.await(ctx, c); err != nil {
			if own && ctx.Err() != nil {
				t.abandon(c)
			}

			return nil, err
		}

		if !strict || c.inbound || v.accepts(c) {
			return c, nil
		}

		c.abort()
		t.abandon(c)

		if !dial {
			break
		}
	}

	return nil, fmt.Errorf("%w: %s", ErrUnauthorizedConnection, f)
}

func (t *Transport) pooled(f sip.Flow, dial, strict bool, v *verifier) (*conn, error) {
	t.mu.Lock()

	if t.closed {
		t.mu.Unlock()
		return nil, ErrClosed
	}

	c, ok := t.conns[f]
	if ok && c.closed.Load() {
		delete(t.conns, f)

		ok = false
	}

	if ok && strict && c.inbound && !v.accepts(c) {
		t.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrUnauthorizedConnection, f)
	}

	if !ok && f.Transport == sip.TLS {
		c = t.reusable(f, v, strict)
		ok = c != nil
	}

	switch {
	case ok:
		t.mu.Unlock()
	case !dial:
		t.mu.Unlock()
		return nil, errNoConn
	default:
		c = newConn(f)
		t.conns[f] = c
		t.wg.Add(1)
		t.mu.Unlock()

		go t.dial(c)
	}

	return c, nil
}

func (t *Transport) await(ctx context.Context, c *conn) (*conn, error) {
	select {
	case <-c.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if c.err != nil {
		return nil, c.err
	}

	return c, nil
}

func (t *Transport) dial(c *conn) {
	defer t.wg.Done()

	local := c.flow.Local.String()

	d := net.Dialer{
		LocalAddr: net.TCPAddrFromAddrPort(c.flow.Local),
		Timeout:   t.dialTimeout,
		Control: func(network, address string, rc syscall.RawConn) error {
			if err := sockopt.ReusePort(network, address, rc); err != nil {
				return err
			}

			if t.control != nil {
				return t.control(network, local, rc)
			}

			return nil
		},
	}

	d.SetMultipathTCP(false)

	nc, err := t.dialFunc(t.ctx, &d, network("tcp", c.flow.Remote.Addr()), c.flow.Remote.String())

	if errors.Is(err, syscall.EADDRNOTAVAIL) {
		t.awaitAccept(c)
	}

	sc := nc

	if err == nil && c.flow.Transport == sip.TLS {
		sc, err = t.clientHandshake(nc, c.flow)
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if c.nc != nil {
		return
	}

	defer close(c.ready)

	if err == nil && (t.closed || c.closed.Load() || t.conns[c.flow] != c) {
		_ = nc.Close()
		err = ErrClosed
	}

	if err != nil {
		c.err = err

		if t.conns[c.flow] == c {
			delete(t.conns, c.flow)
		}

		return
	}

	c.tcp = nc.(*net.TCPConn)
	c.nc = sc

	if tc, ok := sc.(*tls.Conn); ok {
		c.peers = tc.ConnectionState().PeerCertificates
	}

	c.touch()
	t.index(c)
	t.wg.Add(1)

	go t.readTCP(c)

	t.log.Debug("SIP connection dialed", slog.String("flow", c.flow.String()))
}

func (t *Transport) awaitAccept(c *conn) {
	timer := time.NewTimer(t.dialTimeout)
	defer timer.Stop()

	select {
	case <-c.ready:
	case <-timer.C:
	case <-t.ctx.Done():
	}
}

func (t *Transport) accept(l *listener) {
	defer t.wg.Done()

	var backoff time.Duration

	for {
		nc, err := l.tcp.AcceptTCP()
		if errors.Is(err, net.ErrClosed) {
			return
		}

		if err != nil && socketFailed(err) {
			t.fail(l, err)
			return
		}

		if err != nil {
			backoff = retryBackoff(backoff)
			t.log.Warn("SIP accept failed", slog.String("local", l.local.String()), slog.Any("error", err),
				slog.Duration("retry", backoff))

			if !t.pause(backoff) {
				return
			}

			continue
		}

		backoff = 0

		f := sip.Flow{Transport: sip.TCP, Local: l.local, Remote: unmap(nc.RemoteAddr().(*net.TCPAddr).AddrPort())}

		s, ok := t.admit(f, nc)
		if !ok {
			continue
		}

		first := time.Now().Add(t.messageTimeout(t.idleOf(s)))

		if l.tls != nil {
			f.Transport = sip.TLS
			if !t.startHandshake(l, f, nc, s, first) {
				return
			}

			continue
		}

		if !t.register(f, nc, nc, nil, s, first) {
			return
		}
	}
}

type source struct {
	local  netip.AddrPort
	prefix netip.Prefix
}

type slot struct {
	source    source
	untrusted bool
	idle      time.Duration
}

func sourceOf(f sip.Flow) source {
	a := f.Remote.Addr().Unmap().WithZone("")

	bits := 32
	if a.Is6() {
		bits = 64
	}

	p, _ := a.Prefix(bits)

	return source{local: f.Local, prefix: p}
}

func refuse(nc *net.TCPConn) {
	_ = nc.SetLinger(0)
	_ = nc.Close()
}

func (t *Transport) admit(f sip.Flow, nc *net.TCPConn) (*slot, bool) {
	if t.acceptFunc != nil && !t.acceptFunc(f.Local, f.Remote) {
		t.log.Debug("SIP connection refused: source not allowed", slog.String("flow", f.String()))
		refuse(nc)

		return nil, false
	}

	var a Admission
	if t.admission != nil {
		a = t.admission(f.Local, f.Remote)
	}

	s := &slot{source: sourceOf(f), untrusted: a.Untrusted, idle: a.IdleTimeout}

	t.mu.Lock()

	switch {
	case a.PerSource > 0 && t.inbound[s.source] >= a.PerSource:
		t.mu.Unlock()
		t.log.Warn("SIP connection refused: too many connections from the source", slog.String("flow", f.String()),
			slog.String("source", s.source.prefix.String()), slog.Int("limit", a.PerSource))
		refuse(nc)

		return nil, false
	case a.Untrusted && t.untrusted >= t.maxUntrusted():
		t.mu.Unlock()
		t.log.Warn("SIP connection refused: too many connections from untrusted sources", slog.String("flow", f.String()),
			slog.Int("limit", t.maxUntrusted()))
		refuse(nc)

		return nil, false
	}

	t.inbound[s.source]++

	if s.untrusted {
		t.untrusted++
	}

	t.mu.Unlock()

	return s, true
}

func (t *Transport) maxUntrusted() int {
	return max(t.maxConns/4, 1)
}

func (t *Transport) idleOf(s *slot) time.Duration {
	if s != nil && s.idle > 0 {
		return s.idle
	}

	return t.idleTimeout
}

func (t *Transport) release(s *slot) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.releaseLocked(s)
}

func (t *Transport) releaseLocked(s *slot) {
	if n := t.inbound[s.source]; n > 1 {
		t.inbound[s.source] = n - 1
	} else {
		delete(t.inbound, s.source)
	}

	if s.untrusted {
		t.untrusted--
	}
}

func (t *Transport) register(f sip.Flow, raw *net.TCPConn, nc net.Conn, peers []*x509.Certificate, s *slot, first time.Time) bool {
	c := newConn(f)
	c.nc = nc
	c.tcp = raw
	c.inbound = true
	c.peers = peers
	c.first = first
	c.touch()
	close(c.ready)

	t.mu.Lock()

	if t.closed {
		t.releaseLocked(s)
		t.mu.Unlock()

		_ = raw.Close()

		return false
	}

	if old := t.conns[f]; old != nil && old.nc == nil && !old.closed.Load() {
		if f.Transport == sip.TLS {
			t.releaseLocked(s)
			t.mu.Unlock()
			t.log.Debug("SIP TLS connection refused: a dial on the flow is pending", slog.String("flow", f.String()))
			c.abort()

			return true
		}

		old.slot = s
		t.adopt(old, raw, nc)
		t.mu.Unlock()

		return true
	}

	if len(t.conns)+int(t.handshaking.Load()) >= t.maxConns {
		t.releaseLocked(s)
		t.mu.Unlock()
		t.log.Warn("SIP connection refused: too many connections", slog.String("flow", f.String()), slog.Int("limit", t.maxConns))
		c.abort()

		return true
	}

	if old := t.conns[f]; old != nil {
		old.close()
	}

	c.slot = s
	t.conns[f] = c

	if len(peers) > 0 {
		t.index(c)
	}

	t.wg.Add(1)

	go t.readTCP(c)

	t.mu.Unlock()

	t.log.Debug("SIP connection accepted", slog.String("flow", f.String()))

	return true
}

func (t *Transport) adopt(c *conn, raw *net.TCPConn, nc net.Conn) {
	c.nc = nc
	c.tcp = raw
	c.touch()
	close(c.ready)
	t.wg.Add(1)

	go t.readTCP(c)

	t.log.Debug("SIP connection accepted for a dial", slog.String("flow", c.flow.String()))
}

func (t *Transport) readTCP(c *conn) {
	defer t.wg.Done()

	var cause error

	defer func() { t.forget(c, cause) }()

	idle := t.idleOf(c.slot)
	r := &idleReader{c: c, first: c.first, idle: idle, window: t.messageTimeout(idle)}
	sr := sip.NewStreamReader(r, t.maxSize)
	sr.OnStart(r.started)

	for {
		m, ka, err := sr.Next()

		r.start = time.Time{}

		var (
			perr *sip.ParseError
			terr *sip.TooLargeError
		)

		switch {
		case err == nil && m != nil:
			r.first = time.Time{}

			var raw []byte
			if t.capture != nil {
				raw = sr.Raw()
			}

			t.deliver(m, c.flow, raw)
		case err == nil:
			switch ka {
			case sip.KeepalivePing:
				if err := t.write(c, crlf); err != nil {
					cause = err
					return
				}
			case sip.KeepalivePong:
				t.tcpPong(c)
			}
		case errors.As(err, &terr):
			cause = err

			t.tooLarge(c, terr)

			return
		case errors.As(err, &perr):
			t.malformed(err, c.flow)
		case errors.Is(err, os.ErrDeadlineExceeded):
			t.log.Debug("closing idle SIP connection", slog.String("flow", c.flow.String()))
			c.abort()

			cause = errors.New("idle")

			return
		default:
			switch {
			case errors.Is(err, io.EOF) && c.flow.Transport == sip.TLS && !c.inbound:
				t.abortFlushed(c)
			case errors.Is(err, io.EOF):
			case !errors.Is(err, net.ErrClosed):
				t.log.Debug("SIP connection closed", slog.String("flow", c.flow.String()), slog.Any("error", err))
			}

			cause = err

			return
		}
	}
}

// RFC 8446 section 6.1
func (t *Transport) abortFlushed(c *conn) {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	if tc, ok := c.nc.(*tls.Conn); ok {
		_ = tc.CloseWrite()
	}

	if rc, err := c.tcp.SyscallConn(); err == nil {
		deadline := time.Now().Add(drainTimeout)

		for time.Now().Before(deadline) {
			if n, err := sockopt.Unsent(rc); err != nil || n == 0 {
				break
			}

			time.Sleep(flushPoll)
		}
	}

	c.abort()
}

func (t *Transport) tooLarge(c *conn, err *sip.TooLargeError) {
	t.log.Debug("closing connection after an oversized message", slog.String("flow", c.flow.String()), slog.Any("error", err))

	req := err.Request
	if req == nil || req.Method == "ACK" {
		return
	}

	req.Flow = c.flow

	if stampVia(req) != nil {
		return
	}

	b := tooLargeResponse(req).Bytes()
	if t.captured(c.flow, true, b, t.write(c, b)) != nil {
		return
	}

	if cw, ok := c.nc.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}

	_ = c.nc.SetReadDeadline(time.Now().Add(drainTimeout))
	_, _ = io.CopyN(io.Discard, c.nc, int64(t.maxSize))
}

func tooLargeResponse(req *sip.Request) *sip.Response {
	res := sip.NewResponse(req, 513, "")
	_ = res.Header.SetToTag(sip.NewStatelessTag())

	return res
}

func (t *Transport) forget(c *conn, cause error) {
	c.close()

	t.mu.Lock()

	if t.conns[c.flow] == c {
		delete(t.conns, c.flow)
	}

	t.unindex(c)

	if c.slot != nil {
		t.releaseLocked(c.slot)
		c.slot = nil
	}

	close(c.done)

	closed := t.closed
	t.mu.Unlock()

	if closed || t.onLost == nil {
		return
	}

	go t.onLost(c.flow, fmt.Errorf("%w: %s: %w", ErrConnectionLost, c.flow, cause))
}

type idleReader struct {
	c      *conn
	first  time.Time
	start  time.Time
	idle   time.Duration
	window time.Duration
}

func (t *Transport) messageTimeout(idle time.Duration) time.Duration {
	return min(t.firstTimeout, idle)
}

func (r *idleReader) started() {
	r.start = time.Now()
}

func (r *idleReader) deadline() time.Time {
	if !r.first.IsZero() {
		return r.first
	}

	d := r.c.lastActive().Add(r.idle)

	if !r.start.IsZero() {
		d = minTime(d, r.start.Add(r.window))
	}

	return d
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}

	return a
}

func (r *idleReader) Read(p []byte) (int, error) {
	for {
		_ = r.c.nc.SetReadDeadline(r.deadline())

		n, err := r.c.nc.Read(p)
		if n > 0 {
			r.c.touch()

			return n, nil
		}

		if errors.Is(err, os.ErrDeadlineExceeded) && time.Now().Before(r.deadline()) {
			continue
		}

		return n, err
	}
}

type peerKey struct {
	local netip.AddrPort
	addr  netip.Addr
}

func keyOf(f sip.Flow) peerKey {
	return peerKey{local: f.Local, addr: f.Remote.Addr()}
}

func (t *Transport) index(c *conn) {
	if c.flow.Transport != sip.TLS {
		return
	}

	k := keyOf(c.flow)
	t.peers[k] = append(t.peers[k], c)
}

func (t *Transport) unindex(c *conn) {
	if c.flow.Transport != sip.TLS {
		return
	}

	k := keyOf(c.flow)

	cs := slices.DeleteFunc(t.peers[k], func(x *conn) bool { return x == c })
	if len(cs) == 0 {
		delete(t.peers, k)
	} else {
		t.peers[k] = cs
	}
}

// SIPconnect 2.0 section 17.1.1.2
// SIPconnect 2.0 section 17.2
// RFC 5922 section 7.4
func (t *Transport) reusable(f sip.Flow, v *verifier, strict bool) *conn {
	var found *conn

	for _, c := range t.peers[keyOf(f)] {
		if c.closed.Load() || c.nc == nil || strict && !v.accepts(c) {
			continue
		}

		if !c.inbound {
			return c
		}

		if found == nil {
			found = c
		}
	}

	return found
}
