package echo

import (
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/ellanetworks/ims/sip/sdp"
)

type phone struct {
	t    *testing.T
	rtp  *net.UDPConn
	rtcp *net.UDPConn
}

func newPhone(t *testing.T) *phone {
	t.Helper()

	p := &phone{t: t, rtp: listen(t), rtcp: listen(t)}

	return p
}

func listen(t *testing.T) *net.UDPConn {
	t.Helper()

	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(loopback)})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func endpoint(c *net.UDPConn) sdp.Endpoint {
	a := c.LocalAddr().(*net.UDPAddr).AddrPort()
	return sdp.Endpoint{Addr: a.Addr().Unmap(), Port: a.Port()}
}

func openTestStream(t *testing.T, p *phone, a answered) *stream {
	t.Helper()

	addr := netip.MustParseAddr(loopback)

	s, err := openStream(newPortPool(addr, 42100, 42199), a.kind, "echo@test", time.Now)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.close)

	a.remote, a.rtcp = endpoint(p.rtp), endpoint(p.rtcp)
	s.configure(a, true)

	return s
}

func audio(d sdp.Direction) answered {
	return answered{kind: sdp.Audio, format: format{RTPMap: sdp.RTPMap{Payload: 0, Encoding: "PCMU", ClockRate: 8000}}, direction: d}
}

func rtpPacket(ssrc uint32, seq uint16, payload string) []byte {
	b := []byte{2 << 6, 0}
	b = binary.BigEndian.AppendUint16(b, seq)
	b = binary.BigEndian.AppendUint32(b, uint32(seq)*160)
	b = binary.BigEndian.AppendUint32(b, ssrc)

	return append(b, payload...)
}

func (p *phone) send(c *net.UDPConn, s *stream, port uint16, b []byte) {
	p.t.Helper()

	if _, err := c.WriteToUDPAddrPort(b, netip.AddrPortFrom(netip.MustParseAddr(loopback), port)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *phone) recv(c *net.UDPConn, within time.Duration) ([]byte, bool) {
	p.t.Helper()

	_ = c.SetReadDeadline(time.Now().Add(within))

	buf := make([]byte, bufferSize)

	n, err := c.Read(buf)
	if err != nil {
		return nil, false
	}

	return buf[:n], true
}

func TestStreamReflectsRTP(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 1, "hello"))

	got, ok := p.recv(p.rtp, time.Second)
	if !ok {
		t.Fatal("no RTP back")
	}

	ssrc := binary.BigEndian.Uint32(got[8:])
	if ssrc == 0x11111111 {
		t.Fatal("RTP came back with the phone's SSRC")
	}

	if string(got[12:]) != "hello" || binary.BigEndian.Uint16(got[2:]) != 1 {
		t.Fatalf("payload or sequence changed: %x", got)
	}

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 2, "again"))

	if got, _ := p.recv(p.rtp, time.Second); binary.BigEndian.Uint32(got[8:]) != ssrc {
		t.Fatal("the echo SSRC changed between packets")
	}

	p.send(p.rtp, s, s.port, rtpPacket(0x22222222, 1, "other"))

	if got, _ := p.recv(p.rtp, time.Second); binary.BigEndian.Uint32(got[8:]) == ssrc {
		t.Fatal("two phone sources share an echo SSRC")
	}

	if s.lastHeard().IsZero() {
		t.Fatal("RTP not recorded as heard")
	}
}

func TestStreamDropsStrangers(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	stranger := listen(t)
	p.send(stranger, s, s.port, rtpPacket(0x11111111, 1, "x"))

	if _, ok := p.recv(stranger, 200*time.Millisecond); ok {
		t.Fatal("RTP from a stranger was answered")
	}

	if _, ok := p.recv(p.rtp, 50*time.Millisecond); ok {
		t.Fatal("RTP from a stranger reached the phone")
	}

	if !s.lastHeard().IsZero() {
		t.Fatal("a stranger kept the call alive")
	}
}

func TestStreamRespectsDirection(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.RecvOnly))

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 1, "x"))

	if _, ok := p.recv(p.rtp, 200*time.Millisecond); ok {
		t.Fatal("RTP sent back on a recvonly stream")
	}

	if s.lastHeard().IsZero() {
		t.Fatal("RTP on a recvonly stream not recorded as heard")
	}
}

func feedback(pt, fmtType byte, sender, media uint32, fci ...uint32) []byte {
	b := []byte{2<<6 | fmtType, pt}
	b = binary.BigEndian.AppendUint16(b, uint16(2+len(fci)*2))
	b = binary.BigEndian.AppendUint32(b, sender)
	b = binary.BigEndian.AppendUint32(b, media)

	for _, f := range fci {
		b = binary.BigEndian.AppendUint32(b, f)
		b = binary.BigEndian.AppendUint32(b, 1<<24)
	}

	return b
}

func packets(b []byte) map[byte][]byte {
	out := map[byte][]byte{}

	for len(b) >= 4 {
		n := 4 * (int(binary.BigEndian.Uint16(b[2:])) + 1)
		if n > len(b) {
			break
		}

		out[b[1]] = b[:n]
		b = b[n:]
	}

	return out
}

func TestStreamReflectsFeedback(t *testing.T) {
	p := newPhone(t)

	a := audio(sdp.SendRecv)
	a.kind = sdp.Video
	s := openTestStream(t, p, a)

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 1, "frame"))

	got, _ := p.recv(p.rtp, time.Second)
	ours := binary.BigEndian.Uint32(got[8:])

	p.send(p.rtcp, s, s.port+1, feedback(typePSFB, 1, 0x11111111, ours))

	got, ok := p.recv(p.rtcp, time.Second)
	if !ok {
		t.Fatal("no PLI back")
	}

	pli, ok := packets(got)[typePSFB]
	if !ok {
		t.Fatalf("no PSFB in %x", got)
	}

	if binary.BigEndian.Uint32(pli[4:]) != ours || binary.BigEndian.Uint32(pli[8:]) != 0x11111111 {
		t.Fatalf("PLI SSRCs not swapped: %x", pli)
	}

	if _, ok := packets(got)[typeSR]; !ok {
		t.Fatalf("feedback not in a compound packet led by a report: %x", got)
	}

	p.send(p.rtcp, s, s.port+1, feedback(typePSFB, fmtFIR, 0x11111111, 0, ours))

	got, _ = p.recv(p.rtcp, time.Second)

	fir := packets(got)[typePSFB]
	if binary.BigEndian.Uint32(fir[12:]) != 0x11111111 {
		t.Fatalf("FIR target not the phone's SSRC: %x", fir)
	}
}

func TestStreamDropsFeedbackForStrangers(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	p.send(p.rtcp, s, s.port+1, feedback(typePSFB, 1, 0x11111111, 0x33333333))

	if _, ok := p.recv(p.rtcp, 200*time.Millisecond); ok {
		t.Fatal("feedback about an unknown source answered")
	}
}

func TestStreamMuxedRTCP(t *testing.T) {
	p := newPhone(t)

	a := audio(sdp.SendRecv)
	a.mux = true
	s := openTestStream(t, p, a)

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 1, "x"))

	got, _ := p.recv(p.rtp, time.Second)
	ours := binary.BigEndian.Uint32(got[8:])

	p.send(p.rtp, s, s.port, feedback(typeRTPFB, 1, 0x11111111, ours, 5))

	got, ok := p.recv(p.rtp, time.Second)
	if !ok || packets(got)[typeRTPFB] == nil {
		t.Fatalf("no NACK back on the muxed port: %x", got)
	}
}

func TestReport(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	for seq := uint16(1); seq <= 10; seq++ {
		if seq == 5 {
			continue
		}

		p.send(p.rtp, s, s.port, rtpPacket(0x11111111, seq, "x"))
		_, _ = p.recv(p.rtp, time.Second)
	}

	s.mu.Lock()
	b := s.reportLocked(time.Now())
	ours := s.sources[0x11111111].ours
	s.mu.Unlock()

	sr := packets(b)[typeSR]
	if sr == nil || packets(b)[typeSDES] == nil {
		t.Fatalf("no SR and SDES in %x", b)
	}

	if sr[0]&0x1f != 1 || binary.BigEndian.Uint32(sr[4:]) != ours {
		t.Fatalf("SR header %x", sr[:8])
	}

	if packets := binary.BigEndian.Uint32(sr[20:]); packets != 9 {
		t.Fatalf("SR sender packet count %d, want 9", packets)
	}

	block := sr[28:]
	if binary.BigEndian.Uint32(block) != 0x11111111 {
		t.Fatalf("report block about %x", block[:4])
	}

	if lost := binary.BigEndian.Uint32(block[4:]) & 0xffffff; lost != 1 {
		t.Fatalf("cumulative lost %d, want 1", lost)
	}

	if highest := binary.BigEndian.Uint32(block[8:]); highest != 10 {
		t.Fatalf("highest sequence %d, want 10", highest)
	}
}

func TestReportBeforeMedia(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	s.mu.Lock()
	b := s.reportLocked(time.Now())
	s.mu.Unlock()

	rr := packets(b)[typeRR]
	if rr == nil || rr[0]&0x1f != 0 {
		t.Fatalf("want an empty RR before any media, got %x", b)
	}
}

func TestByeOnClose(t *testing.T) {
	p := newPhone(t)

	addr := netip.MustParseAddr(loopback)

	s, err := openStream(newPortPool(addr, 42200, 42299), sdp.Audio, "echo@test", time.Now)
	if err != nil {
		t.Fatal(err)
	}

	a := audio(sdp.SendRecv)
	a.remote, a.rtcp = endpoint(p.rtp), endpoint(p.rtcp)
	s.configure(a, true)

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 1, "x"))
	got, _ := p.recv(p.rtp, time.Second)
	ours := binary.BigEndian.Uint32(got[8:])

	s.mu.Lock()
	_ = s.reportLocked(time.Now())
	s.mu.Unlock()

	s.close()

	got, ok := p.recv(p.rtcp, time.Second)
	if !ok || packets(got)[typeBYE] == nil {
		t.Fatalf("no RTCP BYE on close: %x", got)
	}

	if first := got[1]; first != typeSR && first != typeRR {
		t.Fatalf("BYE compound packet starts with %d, want a report", first)
	}

	if !containsSSRC(packets(got)[typeBYE][4:], ours) {
		t.Fatalf("BYE %x does not list the echo SSRC %08x", packets(got)[typeBYE], ours)
	}
}

func containsSSRC(b []byte, ssrc uint32) bool {
	for ; len(b) >= 4; b = b[4:] {
		if binary.BigEndian.Uint32(b) == ssrc {
			return true
		}
	}

	return false
}

func TestNoByeWithoutSending(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	s.close()

	if got, ok := p.recv(p.rtcp, 200*time.Millisecond); ok {
		t.Fatalf("BYE from a stream that never sent: %x", got)
	}
}

func TestNoRTCPWhenOff(t *testing.T) {
	p := newPhone(t)

	addr := netip.MustParseAddr(loopback)

	s, err := openStream(newPortPool(addr, 42300, 42399), sdp.Video, "echo@test", time.Now)
	if err != nil {
		t.Fatal(err)
	}

	a := audio(sdp.SendRecv)
	a.rtcpOff = true
	a.remote, a.rtcp = endpoint(p.rtp), endpoint(p.rtcp)
	s.configure(a, true)

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 1, "x"))
	got, _ := p.recv(p.rtp, time.Second)

	p.send(p.rtcp, s, s.port+1, feedback(typePSFB, 1, 0x11111111, binary.BigEndian.Uint32(got[8:])))

	s.close()

	if got, ok := p.recv(p.rtcp, 200*time.Millisecond); ok {
		t.Fatalf("RTCP sent with b=RS:0 and b=RR:0: %x", got)
	}
}

func TestPoolExhausted(t *testing.T) {
	addr := netip.MustParseAddr(loopback)
	pool := newPortPool(addr, 42400, 42401)

	s, err := openStream(pool, sdp.Audio, "echo@test", time.Now)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := openStream(pool, sdp.Audio, "echo@test", time.Now); err == nil {
		t.Fatal("a second stream got a port from a pool of one pair")
	}

	s.close()

	s, err = openStream(pool, sdp.Audio, "echo@test", time.Now)
	if err != nil {
		t.Fatalf("pair not released on close: %v", err)
	}

	s.close()
}

func TestStreamSilentWhileSuspended(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))
	s.configure(s.cfg, false)

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 1, "x"))

	if got, ok := p.recv(p.rtp, 200*time.Millisecond); ok {
		t.Fatalf("RTP reflected before the preconditions were met: %x", got)
	}

	if s.lastHeard().IsZero() {
		t.Fatal("RTP before the answer not recorded as heard")
	}

	s.mu.Lock()
	sources := len(s.sources)
	s.mu.Unlock()

	if sources != 0 {
		t.Fatal("a source was recorded while suspended")
	}
}

func TestStreamDemuxOnlyWithMux(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	b := rtpPacket(0x11111111, 1, "marked")
	b[1] = 0x80 | 72

	p.send(p.rtp, s, s.port, b)

	got, ok := p.recv(p.rtp, time.Second)
	if !ok || string(got[12:]) != "marked" {
		t.Fatalf("RTP with the marker bit and payload type 72 not reflected without rtcp-mux: %x", got)
	}
}

func TestStreamSourceLeaves(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 1, "x"))
	got, _ := p.recv(p.rtp, time.Second)
	ours := binary.BigEndian.Uint32(got[8:])

	s.mu.Lock()
	_ = s.reportLocked(time.Now())
	s.mu.Unlock()

	rr := []byte{2 << 6, typeRR, 0, 1}
	rr = binary.BigEndian.AppendUint32(rr, 0x11111111)
	bye := []byte{2<<6 | 1, typeBYE, 0, 1}
	bye = binary.BigEndian.AppendUint32(bye, 0x11111111)

	p.send(p.rtcp, s, s.port+1, append(rr, bye...))

	got, ok := p.recv(p.rtcp, time.Second)
	if !ok || !containsSSRC(packets(got)[typeBYE][4:], ours) {
		t.Fatalf("no BYE for the echo of the source that left: %x", got)
	}

	p.send(p.rtp, s, s.port, rtpPacket(0x11111111, 2, "back"))

	if got, _ := p.recv(p.rtp, time.Second); binary.BigEndian.Uint32(got[8:]) == ours {
		t.Fatal("an SSRC was reused after its BYE")
	}
}

func TestStreamSourcesTimeOut(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendRecv))

	for i := range uint32(maxSources) {
		p.send(p.rtp, s, s.port, rtpPacket(0x100+i, 1, "x"))
		_, _ = p.recv(p.rtp, time.Second)
	}

	p.send(p.rtp, s, s.port, rtpPacket(0x999, 1, "full"))

	if _, ok := p.recv(p.rtp, 200*time.Millisecond); ok {
		t.Fatal("more sources than maxSources were reflected")
	}

	s.mu.Lock()
	gone := s.timeOut(time.Now().Add(sourceTimeout))
	s.mu.Unlock()

	if len(gone) != maxSources {
		t.Fatalf("%d sources timed out, want %d", len(gone), maxSources)
	}

	p.send(p.rtp, s, s.port, rtpPacket(0x999, 1, "room"))

	if _, ok := p.recv(p.rtp, time.Second); !ok {
		t.Fatal("no room for a new source after the others timed out")
	}
}

func TestStreamRTCPKeepsAlive(t *testing.T) {
	p := newPhone(t)
	s := openTestStream(t, p, audio(sdp.SendOnly))

	rr := []byte{2 << 6, typeRR, 0, 1}
	rr = binary.BigEndian.AppendUint32(rr, 0x11111111)
	p.send(p.rtcp, s, s.port+1, rr)

	deadline := time.Now().Add(time.Second)
	for s.lastHeard().IsZero() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	if s.lastHeard().IsZero() {
		t.Fatal("RTCP from the phone not recorded as heard")
	}
}

func extension(profile uint16, elements ...byte) []byte {
	for len(elements)%4 != 0 {
		elements = append(elements, 0)
	}

	b := rtpPacket(0x11111111, 1, "")
	b[0] |= 0x10
	b = binary.BigEndian.AppendUint16(b, profile)
	b = binary.BigEndian.AppendUint16(b, uint16(len(elements)/4))
	b = append(b, elements...)

	return append(b, "payload"...)
}

func TestStripExtensions(t *testing.T) {
	oneByte := extension(0xbede, 0x10, 0xaa, 0x31, 0xbb, 0xcc, 0x00, 0x50, 0xdd)

	got := stripExtensions(append([]byte(nil), oneByte...), []uint8{3, 5})
	want := extension(0xbede, 0x31, 0xbb, 0xcc, 0x50, 0xdd)

	if string(got) != string(want) {
		t.Fatalf("one-byte:\n got %x\nwant %x", got, want)
	}

	if got := stripExtensions(append([]byte(nil), oneByte...), nil); got[0]&0x10 != 0 || string(got[12:]) != "payload" {
		t.Fatalf("all extensions removed: %x", got)
	}

	twoByte := extension(0x1000, 1, 1, 0xaa, 2, 2, 0xbb, 0xcc)
	want = extension(0x1000, 2, 2, 0xbb, 0xcc)

	if got := stripExtensions(append([]byte(nil), twoByte...), []uint8{2}); string(got) != string(want) {
		t.Fatalf("two-byte:\n got %x\nwant %x", got, want)
	}
}

func TestJitterAcrossTimestampWrap(t *testing.T) {
	var r received

	start := time.Now()

	for i := range uint32(50) {
		ts := uint32(1<<32-160*25) + 160*i
		r.update(1, uint16(i), ts, start.Add(time.Duration(i)*20*time.Millisecond), 8000)
	}

	if r.jitter > 1 {
		t.Fatalf("jitter %f across a timestamp wrap, want about 0", r.jitter)
	}
}

func TestSRBeforeFirstRTP(t *testing.T) {
	var r received

	now := time.Now()
	r.lastSR(0x12345678, now)
	r.update(1, 1, 160, now, 8000)

	if r.sr != 0x12345678 || r.srAt.IsZero() {
		t.Fatal("an SR before the first RTP packet was forgotten")
	}
}
