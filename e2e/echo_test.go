//go:build e2e && linux

package e2e

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/sdp"
	"github.com/ellanetworks/ims/testue"
)

const echoNumber = "1234"

func dialEcho(t *testing.T, cfg testue.Config, opts testue.CallOptions) (*testue.Call, *netns) {
	t.Helper()

	u, ns, _ := newUEIn(t, 0, sip.UDP, cfg)
	register(t, u)

	c, err := u.MMTel().Invite("sip:"+echoNumber+"@"+homeDomain, opts)
	if err != nil {
		t.Fatalf("Invite: %v", err)
	}

	if res, err := c.Wait(ctx(t)); err != nil || res.StatusCode != 200 {
		t.Fatalf("Wait = %v, %v, want 200 from the echo server", res, err)
	}

	t.Cleanup(func() {
		bye, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := c.Bye(bye); err != nil {
			t.Errorf("Bye: %v", err)
		}
	})

	return c, ns
}

func mediaSocket(t *testing.T, ns *netns, at sdp.Endpoint) *net.UDPConn {
	t.Helper()

	var (
		c   *net.UDPConn
		err error
	)

	ns.Do(func() {
		c, err = net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(at.Addr, at.Port)))
	})

	if err != nil {
		t.Fatalf("listen on %s: %v", at, err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func rtp(ssrc uint32, seq uint16, payload string) []byte {
	b := []byte{2 << 6, 0}
	b = binary.BigEndian.AppendUint16(b, seq)
	b = binary.BigEndian.AppendUint32(b, uint32(seq)*160)
	b = binary.BigEndian.AppendUint32(b, ssrc)

	return append(b, payload...)
}

func roundTrip(t *testing.T, c *net.UDPConn, to sdp.Endpoint, b []byte, accept func([]byte) bool) []byte {
	t.Helper()

	buf := make([]byte, 2048)
	deadline := time.Now().Add(5 * time.Second)

	for time.Now().Before(deadline) {
		if _, err := c.WriteToUDPAddrPort(b, netip.AddrPortFrom(to.Addr, to.Port)); err != nil {
			t.Fatal(err)
		}

		_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))

		for {
			n, err := c.Read(buf)
			if err != nil {
				break
			}

			if accept(buf[:n]) {
				return buf[:n]
			}
		}
	}

	t.Fatalf("nothing back from the echo server at %s", to)

	return nil
}

func echoed(t *testing.T, c *net.UDPConn, to sdp.Endpoint, ssrc uint32, payload string) uint32 {
	t.Helper()

	got := roundTrip(t, c, to, rtp(ssrc, 1, payload), func(b []byte) bool {
		return len(b) >= 12 && b[1] < 192 && string(b[12:]) == payload
	})

	back := binary.BigEndian.Uint32(got[8:])
	if back == ssrc {
		t.Fatalf("RTP came back with the phone's SSRC %08x", ssrc)
	}

	return back
}

// TS 29.513 clause 7.2.3
func TestEchoCall(t *testing.T) {
	var (
		core   *netns
		before int
	)

	if os.Getenv("E2E_RAT") == "5g" {
		core = enter(t, pidOf(t, "E2E_OPEN5GS_PID"))
		before = qosFlows(t, core)
	}

	c, ns := dialEcho(t, testue.Config{}, testue.CallOptions{Preconditions: true})

	if !c.PreconditionsMet() {
		t.Fatal("answered before the preconditions were met")
	}

	s, ok := c.Stream(sdp.Audio)
	if !ok {
		t.Fatalf("streams %+v, want the audio", c.Streams())
	}

	echoed(t, mediaSocket(t, ns, s.Local), s.Remote, 0x0a0b0c0d, "voice")

	if core != nil {
		waitQoSFlows(t, core, before+1)
	}
}

// RFC 4585 section 6.3.1
func TestEchoVideoCall(t *testing.T) {
	if os.Getenv("E2E_RAT") != "5g" {
		t.Skip("video: run with E2E_RAT=5g")
	}

	c, ns := dialEcho(t, testue.Config{MMTel: testue.MMTelConfig{Video: true}}, testue.CallOptions{Video: true})

	s, ok := c.Stream(sdp.Video)
	if !ok {
		t.Fatalf("streams %+v, want the video", c.Streams())
	}

	conn := mediaSocket(t, ns, s.Local)
	ours := echoed(t, conn, s.Remote, 0x01020304, "frame")

	remote := c.RemoteSDP()

	to, err := remote.RTCPEndpoint(s.Index)
	if err != nil {
		t.Fatal(err)
	}

	if remote.Media[s.Index].RTCPMux() {
		to = s.Remote
	} else {
		local, err := c.LocalSDP().RTCPEndpoint(s.Index)
		if err != nil {
			t.Fatal(err)
		}

		conn = mediaSocket(t, ns, local)
	}

	pli := []byte{2<<6 | 1, 206, 0, 2}
	pli = binary.BigEndian.AppendUint32(pli, 0x01020304)
	pli = binary.BigEndian.AppendUint32(pli, ours)

	got := roundTrip(t, conn, to, pli, func(b []byte) bool {
		for len(b) >= 12 {
			n := 4 * (int(binary.BigEndian.Uint16(b[2:])) + 1)
			if n > len(b) {
				return false
			}

			if b[1] == 206 && b[0]&0x1f == 1 {
				return binary.BigEndian.Uint32(b[4:]) == ours && binary.BigEndian.Uint32(b[8:]) == 0x01020304
			}

			b = b[n:]
		}

		return false
	})

	if len(got) == 0 {
		t.Fatal("no PLI back")
	}
}
