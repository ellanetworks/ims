package media_test

import (
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/ellanetworks/ims/mcptt/floorctl"
	"github.com/ellanetworks/ims/mcptt/media"
	"github.com/ellanetworks/ims/mcptt/media/mediatest"
	"github.com/ellanetworks/ims/mcptt/rtp"
)

var attacker = netip.MustParseAddr("198.51.100.7")

func (e *env) peer(port uint16) *mediatest.Peer {
	e.t.Helper()

	p, err := e.net.Peer(netip.AddrPortFrom(attacker, port))
	if err != nil {
		e.t.Fatal(err)
	}

	return p
}

func floorPacket(t *testing.T, typ floorctl.Type, ssrc uint32) []byte {
	t.Helper()

	app, err := (&floorctl.Message{Type: typ, SSRC: ssrc}).App()
	if err != nil {
		t.Fatal(err)
	}

	b, err := rtp.AppendRTCP(nil, app)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func (cl *client) floorCount() int {
	cl.mu.Lock()
	defer cl.mu.Unlock()

	return len(cl.floor)
}

// TS 24.380 clause 4.3.3.1
func TestFloorFromAnotherSource(t *testing.T) {
	e := newEnv(t)
	c := e.r.NewCall()
	shared := e.client(c, 1, media.LegConfig{SharedControl: true})
	own := e.client(c, 2, media.LegConfig{})
	single := e.client(c, 3, media.LegConfig{SharedControl: true})
	single.leg.SetMultiplexed(false)
	ssrc, _ := shared.leg.FloorSSRC()
	spoof := e.peer(4002)

	for _, typ := range []floorctl.Type{floorctl.Release, floorctl.Request} {
		_ = spoof.WriteTo(floorPacket(t, typ, ssrc), shared.leg.Control())
		_ = spoof.WriteTo(floorPacket(t, typ, 77), own.leg.Control())
		_ = spoof.WriteTo(floorPacket(t, typ, 78), single.leg.Control())
	}

	e.n.Quiesce()

	for name, cl := range map[string]*client{"shared": shared, "own": own, "single": single} {
		if n := cl.floorCount(); n != 0 {
			t.Errorf("%s: %d spoofed floor control messages delivered", name, n)
		}
	}

	if d := e.r.Stats().Dropped.Load(); d != 6 {
		t.Errorf("dropped %d", d)
	}

	_ = shared.audio.WriteTo(floorPacket(t, floorctl.Release, ssrc), shared.leg.Control())
	_ = own.audio.WriteTo(floorPacket(t, floorctl.Release, 77), own.leg.Control())

	e.n.Quiesce()

	if shared.floorCount() != 1 || own.floorCount() != 1 {
		t.Errorf("from the peer's address: shared %d, own %d", shared.floorCount(), own.floorCount())
	}
}

func TestFloorBeforeRemote(t *testing.T) {
	e := newEnv(t)
	c := e.r.NewCall()

	var got atomic.Int32

	l, err := c.AddLeg(media.LegConfig{OnFloor: func(floorctl.Message) { got.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}

	_ = e.peer(4002).WriteTo(floorPacket(t, floorctl.Request, 1), l.Control())

	e.n.Quiesce()

	if n := got.Load(); n != 0 {
		t.Errorf("%d delivered", n)
	}
}

// RFC 3550 section 8.2
func TestMediaFromAnotherSource(t *testing.T) {
	e := newEnv(t)
	c := e.r.NewCall()
	a := e.client(c, 1, media.LegConfig{PayloadType: 96})
	b := e.client(c, 2, media.LegConfig{PayloadType: 96})
	m := e.client(c, 3, media.LegConfig{PayloadType: 96, Mux: true})
	c.Forward(a.leg, true)

	spoof := e.peer(4000)
	_ = spoof.WriteTo(packet(t, a.leg.AudioSSRC(), 1, 1), a.leg.Audio())

	sr, _ := rtp.AppendRTCP(nil, &rtp.SenderReport{SSRC: a.leg.AudioSSRC()})
	_ = spoof.WriteTo(sr, a.leg.RTCP())
	_ = spoof.WriteTo(sr, m.leg.Audio())

	e.n.Quiesce()

	if n := len(b.audio.Take()) + len(b.rtcp.Take()) + len(m.audio.Take()) + len(a.rtcp.Take()); n != 0 || a.media.Load() != 0 {
		t.Fatalf("%d injected packets forwarded, %d reported", n, a.media.Load())
	}

	if d := e.r.Stats().Dropped.Load(); d != 3 {
		t.Errorf("dropped %d", d)
	}

	_ = a.rtcp.WriteTo(packet(t, a.leg.AudioSSRC(), 2, 1), a.leg.Audio())
	_ = a.audio.WriteTo(sr, a.leg.RTCP())

	e.n.Quiesce()

	if len(b.audio.Take()) != 1 || len(b.rtcp.Take()) != 1 {
		t.Error("media from the peer's address on another port not forwarded")
	}
}
