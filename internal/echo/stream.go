package echo

import (
	crand "crypto/rand"
	"encoding/binary"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ellanetworks/ims/sip/sdp"
)

const (
	bufferSize = 2048

	rtpVersion = 2

	maxSources = 8

	// RFC 3550 section 6.2
	reportInterval = 5 * time.Second
)

// RFC 3550 section 12.1
// RFC 4585 section 6.1
const (
	typeSR    = 200
	typeRR    = 201
	typeSDES  = 202
	typeBYE   = 203
	typeRTPFB = 205
	typePSFB  = 206
)

// RFC 4585 section 6.2
// RFC 5104 section 4.2
// RFC 5104 section 4.3
const (
	fmtTMMBR = 3
	fmtTMMBN = 4
	fmtFIR   = 4
)

type stream struct {
	kind  string
	port  uint16
	rtp   *net.UDPConn
	rtcp  *net.UDPConn
	pool  *portPool
	cname string
	now   func() time.Time

	heard atomic.Int64

	mu      sync.Mutex
	cfg     answered
	self    uint32
	ours    map[uint32]uint32
	sent    sent
	recv    received
	stopped bool

	done chan struct{}
	wg   sync.WaitGroup
}

type sent struct {
	packets   uint32
	octets    uint32
	timestamp uint32
	at        time.Time
}

func openStream(pool *portPool, kind, cname string, now func() time.Time) (*stream, error) {
	port, rtpConn, rtcpConn, err := pool.open()
	if err != nil {
		return nil, err
	}

	s := &stream{
		kind: kind, port: port, rtp: rtpConn, rtcp: rtcpConn, pool: pool, cname: cname, now: now,
		self: randomSSRC(), ours: map[uint32]uint32{}, done: make(chan struct{}),
	}

	s.wg.Add(3)

	go s.readRTP()
	go s.readRTCP()
	go s.report()

	return s, nil
}

func (s *stream) configure(a answered) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.cfg = a
}

func (s *stream) close() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}

	s.stopped = true
	bye := s.byeLocked()
	s.mu.Unlock()

	if bye != nil {
		s.sendRTCP(bye)
	}

	close(s.done)

	_ = s.rtp.Close()
	_ = s.rtcp.Close()

	s.wg.Wait()
	s.pool.release(s.port)
}

func (s *stream) readRTP() {
	defer s.wg.Done()

	buf := make([]byte, bufferSize)

	for {
		n, from, err := s.rtp.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}

		if isRTCP(buf[:n]) {
			s.onRTCP(buf[:n], from, true)
			continue
		}

		s.onRTP(buf[:n], from)
	}
}

func (s *stream) readRTCP() {
	defer s.wg.Done()

	buf := make([]byte, bufferSize)

	for {
		n, from, err := s.rtcp.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}

		s.onRTCP(buf[:n], from, false)
	}
}

// RFC 5761 section 4
func isRTCP(b []byte) bool {
	return len(b) >= 2 && b[1] >= 192 && b[1] <= 223
}

func same(a netip.AddrPort, e sdp.Endpoint) bool {
	return a.Addr().Unmap() == e.Addr.Unmap() && a.Port() == e.Port
}

// RFC 3550 section 8.2
// RFC 3550 section 5.1
func (s *stream) onRTP(b []byte, from netip.AddrPort) {
	if len(b) < 12 || b[0]>>6 != rtpVersion {
		return
	}

	s.mu.Lock()

	if !same(from, s.cfg.remote) || !s.cfg.direction.Receives() {
		s.mu.Unlock()
		return
	}

	now := s.now()
	s.heard.Store(now.UnixNano())

	phone := binary.BigEndian.Uint32(b[8:])
	seq := binary.BigEndian.Uint16(b[2:])
	ts := binary.BigEndian.Uint32(b[4:])

	if !s.recv.started || s.recv.ssrc == phone {
		s.recv.update(phone, seq, ts, now, s.cfg.format.ClockRate)
	}

	ours, ok := s.ssrcFor(phone)
	if !ok || !s.cfg.direction.Sends() {
		s.mu.Unlock()
		return
	}

	binary.BigEndian.PutUint32(b[8:], ours)

	if ours == s.self {
		s.sent.packets++
		s.sent.octets += uint32(len(b) - headerLen(b))
		s.sent.timestamp, s.sent.at = ts, now
	}

	to := netip.AddrPortFrom(s.cfg.remote.Addr, s.cfg.remote.Port)
	s.mu.Unlock()

	_, _ = s.rtp.WriteToUDPAddrPort(b, to)
}

// RFC 3550 section 5.1
// RFC 3550 section 5.3.1
func headerLen(b []byte) int {
	n := 12 + 4*int(b[0]&0x0f)

	if b[0]&0x10 != 0 && len(b) >= n+4 {
		n += 4 + 4*int(binary.BigEndian.Uint16(b[n+2:]))
	}

	if b[0]&0x20 != 0 && len(b) > n {
		n += int(b[len(b)-1])
	}

	return min(n, len(b))
}

// RFC 3550 section 8.1
// RFC 3550 section 8.2
func (s *stream) ssrcFor(phone uint32) (uint32, bool) {
	if ours, ok := s.ours[phone]; ok {
		return ours, true
	}

	if len(s.ours) >= maxSources {
		return 0, false
	}

	if len(s.ours) == 0 {
		for s.self == phone {
			s.self = randomSSRC()
		}

		s.ours[phone] = s.self

		return s.self, true
	}

	for {
		ours := randomSSRC()
		if _, taken := s.ours[ours]; taken || ours == phone || ours == s.self || s.mapped(ours) {
			continue
		}

		s.ours[phone] = ours

		return ours, true
	}
}

func (s *stream) mapped(ours uint32) bool {
	_, ok := s.phoneOf(ours)
	return ok
}

func (s *stream) phoneOf(ours uint32) (uint32, bool) {
	for phone, o := range s.ours {
		if o == ours {
			return phone, true
		}
	}

	return 0, false
}

func randomSSRC() uint32 {
	var b [4]byte

	_, _ = crand.Read(b[:])

	return binary.BigEndian.Uint32(b[:])
}

// RFC 3550 section 6.1
// RFC 4585 section 3.1
// RFC 5761 section 4
func (s *stream) onRTCP(b []byte, from netip.AddrPort, muxed bool) {
	s.mu.Lock()

	switch {
	case muxed && (!s.cfg.mux || !same(from, s.cfg.remote)):
		s.mu.Unlock()
		return
	case !muxed && !same(from, s.cfg.rtcp):
		s.mu.Unlock()
		return
	}

	now := s.now()

	var feedback []byte

	for len(b) >= 4 {
		size := 4 * (int(binary.BigEndian.Uint16(b[2:])) + 1)
		if b[0]>>6 != rtpVersion || size > len(b) {
			break
		}

		p := b[:size]
		b = b[size:]

		switch pt := p[1]; {
		case pt == typeSR && len(p) >= 20:
			s.recv.lastSR(binary.BigEndian.Uint32(p[4:]), binary.BigEndian.Uint32(p[10:]), now)
		case (pt == typeRTPFB || pt == typePSFB) && len(p) >= 12:
			if out, ok := s.reflectFeedback(p); ok {
				feedback = append(feedback, out...)
			}
		}
	}

	if feedback == nil || s.cfg.rtcpOff {
		s.mu.Unlock()
		return
	}

	packet := append(s.reportLocked(now), feedback...)
	s.mu.Unlock()

	s.sendRTCP(packet)
}

// RFC 4585 section 6.1
func (s *stream) reflectFeedback(p []byte) ([]byte, bool) {
	out := append([]byte(nil), p...)

	f := out[0] & 0x1f
	if out[1] == typePSFB && f == fmtFIR || out[1] == typeRTPFB && (f == fmtTMMBR || f == fmtTMMBN) {
		return s.reflectFCI(out)
	}

	ours := binary.BigEndian.Uint32(out[8:])

	phone, ok := s.phoneOf(ours)
	if !ok {
		return nil, false
	}

	binary.BigEndian.PutUint32(out[4:], ours)
	binary.BigEndian.PutUint32(out[8:], phone)

	return out, true
}

// RFC 5104 section 4.2.1.2
// RFC 5104 section 4.2.2.2
// RFC 5104 section 4.3.1.2
func (s *stream) reflectFCI(out []byte) ([]byte, bool) {
	var sender uint32

	for fci := out[12:]; len(fci) >= 8; fci = fci[8:] {
		phone, ok := s.phoneOf(binary.BigEndian.Uint32(fci))
		if !ok {
			return nil, false
		}

		if sender == 0 {
			sender = binary.BigEndian.Uint32(fci)
		}

		binary.BigEndian.PutUint32(fci, phone)
	}

	if sender == 0 {
		return nil, false
	}

	binary.BigEndian.PutUint32(out[4:], sender)

	return out, true
}

func (s *stream) sendRTCP(b []byte) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()

	if cfg.mux {
		_, _ = s.rtp.WriteToUDPAddrPort(b, netip.AddrPortFrom(cfg.remote.Addr, cfg.remote.Port))
		return
	}

	_, _ = s.rtcp.WriteToUDPAddrPort(b, netip.AddrPortFrom(cfg.rtcp.Addr, cfg.rtcp.Port))
}

// RFC 3550 section 6.2
// RFC 3550 section 6.3.1
// RFC 3556 section 2
func (s *stream) report() {
	defer s.wg.Done()

	for {
		t := time.NewTimer(time.Duration((0.5 + rand.Float64()) * float64(reportInterval)))

		select {
		case <-s.done:
			t.Stop()
			return
		case <-t.C:
		}

		s.mu.Lock()

		var packet []byte
		if !s.cfg.rtcpOff && s.cfg.remote.Port != 0 {
			packet = s.reportLocked(s.now())
		}

		s.mu.Unlock()

		if packet != nil {
			s.sendRTCP(packet)
		}
	}
}

// RFC 3550 section 6.1
// RFC 3550 section 6.4.1
// RFC 3550 section 6.4.2
// RFC 3550 section 6.5.1
func (s *stream) reportLocked(now time.Time) []byte {
	ours := s.self

	var blocks []byte
	if s.recv.started {
		blocks = s.recv.block(now)
	}

	count := byte(len(blocks) / 24)

	var b []byte

	if s.sent.packets > 0 {
		b = binary.BigEndian.AppendUint16(b, uint16(rtpVersion)<<14|uint16(count)<<8|typeSR)
		b = binary.BigEndian.AppendUint16(b, uint16(6+6*int(count)))
		b = binary.BigEndian.AppendUint32(b, ours)
		b = binary.BigEndian.AppendUint64(b, ntp(now))
		b = binary.BigEndian.AppendUint32(b, s.rtpTime(now))
		b = binary.BigEndian.AppendUint32(b, s.sent.packets)
		b = binary.BigEndian.AppendUint32(b, s.sent.octets)
	} else {
		b = binary.BigEndian.AppendUint16(b, uint16(rtpVersion)<<14|uint16(count)<<8|typeRR)
		b = binary.BigEndian.AppendUint16(b, uint16(1+6*int(count)))
		b = binary.BigEndian.AppendUint32(b, ours)
	}

	b = append(b, blocks...)

	return append(b, sdes(ours, s.cname)...)
}

// RFC 3550 section 6.4.1
func (s *stream) rtpTime(now time.Time) uint32 {
	elapsed := now.Sub(s.sent.at)

	return s.sent.timestamp + uint32(elapsed.Seconds()*float64(s.cfg.format.ClockRate))
}

// RFC 3550 section 6.6
func (s *stream) byeLocked() []byte {
	if s.cfg.rtcpOff || s.cfg.remote.Port == 0 {
		return nil
	}

	b := s.reportLocked(s.now())
	ours := s.self

	b = binary.BigEndian.AppendUint16(b, uint16(rtpVersion)<<14|1<<8|typeBYE)
	b = binary.BigEndian.AppendUint16(b, 1)

	return binary.BigEndian.AppendUint32(b, ours)
}

// RFC 3550 section 6.5
// RFC 3550 section 6.5.1
func sdes(ssrc uint32, cname string) []byte {
	cname = cname[:min(len(cname), 255)]

	chunk := binary.BigEndian.AppendUint32(nil, ssrc)
	chunk = append(chunk, 1, byte(len(cname)))
	chunk = append(chunk, cname...)
	chunk = append(chunk, 0)

	for len(chunk)%4 != 0 {
		chunk = append(chunk, 0)
	}

	b := binary.BigEndian.AppendUint16(nil, uint16(rtpVersion)<<14|1<<8|typeSDES)
	b = binary.BigEndian.AppendUint16(b, uint16(len(chunk)/4))

	return append(b, chunk...)
}

// RFC 3550 section 4
func ntp(t time.Time) uint64 {
	const epoch = 2208988800

	secs := uint64(t.Unix() + epoch)
	frac := uint64(t.Nanosecond()) << 32 / uint64(time.Second)

	return secs<<32 | frac
}

func (s *stream) lastHeard() time.Time {
	if n := s.heard.Load(); n != 0 {
		return time.Unix(0, n)
	}

	return time.Time{}
}
