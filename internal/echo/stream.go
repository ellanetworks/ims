package echo

import (
	crand "crypto/rand"
	"encoding/binary"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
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

	// RFC 3550 section 6.3.5
	sourceTimeout = 5 * reportInterval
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

	mu       sync.Mutex
	cfg      answered
	live     bool
	self     uint32
	sources  map[uint32]*source
	reported bool
	stopped  bool

	done chan struct{}
	wg   sync.WaitGroup
}

type source struct {
	ours  uint32
	recv  received
	sent  sent
	heard time.Time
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
		self: randomSSRC(), sources: map[uint32]*source{}, done: make(chan struct{}),
	}

	s.wg.Add(3)

	go s.readRTP()
	go s.readRTCP()
	go s.report()

	return s, nil
}

// RFC 3312 section 6
func (s *stream) configure(a answered, live bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.cfg, s.live = a, live
}

func (s *stream) close() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}

	s.stopped = true

	var bye []byte
	if b := s.byeLocked(s.ownSSRCs()); b != nil {
		bye = append(s.reportLocked(s.now()), b...)
	}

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

		if s.muxed() && isRTCP(buf[:n]) {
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

func (s *stream) muxed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.cfg.mux
}

// RFC 5761 section 4
func isRTCP(b []byte) bool {
	return len(b) >= 2 && b[1] >= 192 && b[1] <= 223
}

func same(a netip.AddrPort, e sdp.Endpoint) bool {
	return a.Addr().Unmap() == e.Addr.Unmap() && a.Port() == e.Port
}

// RFC 3550 section 5.1
// RFC 3550 section 8.2
// RFC 3312 section 6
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

	if !s.live {
		s.mu.Unlock()
		return
	}

	phone := binary.BigEndian.Uint32(b[8:])
	ts := binary.BigEndian.Uint32(b[4:])

	src, ok := s.sourceFor(phone, now)
	if !ok {
		s.mu.Unlock()
		return
	}

	src.recv.update(phone, binary.BigEndian.Uint16(b[2:]), ts, now, s.cfg.format.ClockRate)

	if !s.cfg.direction.Sends() {
		s.mu.Unlock()
		return
	}

	if src.ours == 0 {
		src.ours = s.newSSRC(phone)
	}

	b = stripExtensions(b, s.cfg.sendExt)
	binary.BigEndian.PutUint32(b[8:], src.ours)

	src.sent.packets++
	src.sent.octets += uint32(len(b) - headerLen(b))
	src.sent.timestamp, src.sent.at = ts, now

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

// RFC 3550 section 6.3.3
// RFC 3550 section 6.3.5
func (s *stream) sourceFor(phone uint32, now time.Time) (*source, bool) {
	src, ok := s.sources[phone]
	if !ok {
		if len(s.sources) >= maxSources {
			return nil, false
		}

		src = &source{}
		s.sources[phone] = src
	}

	src.heard = now

	return src, true
}

// RFC 3550 section 8.1
// RFC 3550 section 8.2
func (s *stream) newSSRC(phone uint32) uint32 {
	if !s.inUse(s.self) && s.self != phone {
		return s.self
	}

	for {
		ours := randomSSRC()
		if ours != 0 && ours != phone && ours != s.self && !s.inUse(ours) {
			if _, clash := s.sources[ours]; !clash {
				return ours
			}
		}
	}
}

func (s *stream) inUse(ours uint32) bool {
	_, ok := s.phoneOf(ours)
	return ok
}

func (s *stream) phoneOf(ours uint32) (uint32, bool) {
	if ours == 0 {
		return 0, false
	}

	for phone, src := range s.sources {
		if src.ours == ours {
			return phone, true
		}
	}

	return 0, false
}

func (s *stream) ownSSRCs() []uint32 {
	out := []uint32{s.self}

	for _, src := range s.sources {
		if src.ours != 0 && src.ours != s.self {
			out = append(out, src.ours)
		}
	}

	return out
}

func randomSSRC() uint32 {
	var b [4]byte

	_, _ = crand.Read(b[:])

	return binary.BigEndian.Uint32(b[:])
}

// RFC 8285 section 4.2
// RFC 8285 section 4.3
func stripExtensions(b []byte, allowed []uint8) []byte {
	if b[0]&0x10 == 0 {
		return b
	}

	start := 12 + 4*int(b[0]&0x0f)
	if len(b) < start+4 {
		return b
	}

	profile := binary.BigEndian.Uint16(b[start:])
	words := int(binary.BigEndian.Uint16(b[start+2:]))
	end := start + 4 + 4*words

	if len(b) < end {
		return b
	}

	oneByte := profile == 0xbede
	if !oneByte && profile&0xfff0 != 0x1000 {
		return b
	}

	var kept []byte

	for data := b[start+4 : end]; len(data) > 0; {
		if data[0] == 0 {
			data = data[1:]
			continue
		}

		var id uint8

		var size int

		if oneByte {
			id, size = data[0]>>4, 1+int(data[0]&0x0f)+1

			if id == 15 {
				break
			}
		} else {
			if len(data) < 2 {
				break
			}

			id, size = data[0], 2+int(data[1])
		}

		if size > len(data) {
			break
		}

		if slices.Contains(allowed, id) {
			kept = append(kept, data[:size]...)
		}

		data = data[size:]
	}

	out := append([]byte(nil), b[:start]...)

	if len(kept) > 0 {
		for len(kept)%4 != 0 {
			kept = append(kept, 0)
		}

		out = binary.BigEndian.AppendUint16(out, profile)
		out = binary.BigEndian.AppendUint16(out, uint16(len(kept)/4))
		out = append(out, kept...)
	} else {
		out[0] &^= 0x10
	}

	return append(out, b[end:]...)
}

// RFC 3550 section 6.1
// RFC 3550 section 6.3.3
// RFC 3550 section 6.3.4
// RFC 4585 section 3.1
// RFC 5761 section 4
func (s *stream) onRTCP(b []byte, from netip.AddrPort, muxed bool) {
	s.mu.Lock()

	switch {
	case muxed && !same(from, s.cfg.remote):
		s.mu.Unlock()
		return
	case !muxed && !same(from, s.cfg.rtcp):
		s.mu.Unlock()
		return
	}

	now := s.now()
	s.heard.Store(now.UnixNano())

	var (
		feedback []byte
		left     []uint32
	)

	for len(b) >= 4 {
		size := 4 * (int(binary.BigEndian.Uint16(b[2:])) + 1)
		if b[0]>>6 != rtpVersion || size > len(b) {
			break
		}

		p := b[:size]
		b = b[size:]

		switch pt := p[1]; {
		case pt == typeSR && len(p) >= 20:
			if src, ok := s.sourceFor(binary.BigEndian.Uint32(p[4:]), now); ok {
				src.recv.lastSR(binary.BigEndian.Uint32(p[10:]), now)
			}
		case pt == typeBYE:
			left = append(left, s.leave(p)...)
		case (pt == typeRTPFB || pt == typePSFB) && len(p) >= 12 && s.live:
			if out, ok := s.reflectFeedback(p); ok {
				feedback = append(feedback, out...)
			}
		}
	}

	var packet []byte

	switch {
	case s.cfg.rtcpOff || !s.live:
	case len(left) > 0 && s.reported:
		packet = append(s.reportLocked(now), feedback...)
		packet = append(packet, s.byeLocked(left)...)
	case feedback != nil:
		packet = append(s.reportLocked(now), feedback...)
	}

	s.mu.Unlock()

	if packet != nil {
		s.sendRTCP(packet)
	}
}

// RFC 3550 section 6.3.4
// RFC 3550 section 6.6
func (s *stream) leave(p []byte) []uint32 {
	var ours []uint32

	for i, n := 0, int(p[0]&0x1f); i < n && len(p) >= 8+4*i; i++ {
		phone := binary.BigEndian.Uint32(p[4+4*i:])

		src, ok := s.sources[phone]
		if !ok {
			continue
		}

		delete(s.sources, phone)

		if src.ours != 0 {
			ours = append(ours, src.ours)
		}
	}

	return s.retire(ours)
}

func (s *stream) retire(ours []uint32) []uint32 {
	if slices.Contains(ours, s.self) {
		s.self = randomSSRC()
	}

	return ours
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
// RFC 3550 section 6.3.5
// RFC 3556 section 2
// RFC 3312 section 6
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

		now := s.now()
		gone := s.timeOut(now)

		var packet []byte
		if !s.cfg.rtcpOff && s.cfg.remote.Port != 0 && s.live {
			packet = s.reportLocked(now)

			if len(gone) > 0 {
				packet = append(packet, s.byeLocked(gone)...)
			}
		}

		s.mu.Unlock()

		if packet != nil {
			s.sendRTCP(packet)
		}
	}
}

// RFC 3550 section 6.3.5
func (s *stream) timeOut(now time.Time) []uint32 {
	var ours []uint32

	for phone, src := range s.sources {
		if now.Sub(src.heard) < sourceTimeout {
			continue
		}

		delete(s.sources, phone)

		if src.ours != 0 {
			ours = append(ours, src.ours)
		}
	}

	return s.retire(ours)
}

// RFC 3550 section 6.1
// RFC 3550 section 6.4.1
// RFC 3550 section 6.4.2
// RFC 3550 section 6.5.1
func (s *stream) reportLocked(now time.Time) []byte {
	s.reported = true

	var out []byte

	senders := false

	for _, src := range s.sources {
		if src.ours == 0 || src.sent.packets == 0 {
			continue
		}

		senders = true

		var block []byte
		if src.recv.started {
			block = src.recv.block(now)
		}

		out = append(out, s.senderReport(src, block, now)...)
		out = append(out, sdes(src.ours, s.cname)...)
	}

	if senders {
		return out
	}

	var blocks []byte

	for _, src := range s.sources {
		if src.recv.started && len(blocks) < 31*24 {
			blocks = append(blocks, src.recv.block(now)...)
		}
	}

	count := byte(len(blocks) / 24)

	b := binary.BigEndian.AppendUint16(nil, uint16(rtpVersion)<<14|uint16(count)<<8|typeRR)
	b = binary.BigEndian.AppendUint16(b, uint16(1+6*int(count)))
	b = binary.BigEndian.AppendUint32(b, s.self)
	b = append(b, blocks...)

	return append(b, sdes(s.self, s.cname)...)
}

// RFC 3550 section 6.4.1
func (s *stream) senderReport(src *source, block []byte, now time.Time) []byte {
	count := len(block) / 24

	b := binary.BigEndian.AppendUint16(nil, uint16(rtpVersion)<<14|uint16(count)<<8|typeSR)
	b = binary.BigEndian.AppendUint16(b, uint16(6+6*count))
	b = binary.BigEndian.AppendUint32(b, src.ours)
	b = binary.BigEndian.AppendUint64(b, ntp(now))
	b = binary.BigEndian.AppendUint32(b, src.sent.timestamp+uint32(now.Sub(src.sent.at).Seconds()*float64(s.cfg.format.ClockRate)))
	b = binary.BigEndian.AppendUint32(b, src.sent.packets)
	b = binary.BigEndian.AppendUint32(b, src.sent.octets)

	return append(b, block...)
}

// RFC 3550 section 6.3.7
// RFC 3550 section 6.6
func (s *stream) byeLocked(ours []uint32) []byte {
	if s.cfg.rtcpOff || s.cfg.remote.Port == 0 || !s.reported || len(ours) == 0 {
		return nil
	}

	ours = ours[:min(len(ours), 31)]

	b := binary.BigEndian.AppendUint16(nil, uint16(rtpVersion)<<14|uint16(len(ours))<<8|typeBYE)
	b = binary.BigEndian.AppendUint16(b, uint16(len(ours)))

	for _, o := range ours {
		b = binary.BigEndian.AppendUint32(b, o)
	}

	return b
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
