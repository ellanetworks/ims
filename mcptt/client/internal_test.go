package client

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/ellanetworks/ims/mcptt/controlchannel"
	"github.com/ellanetworks/ims/mcptt/rtp"
)

var addr = netip.MustParseAddr("192.0.2.1")

// TS 24.379 clause 6.2.1
// TS 26.179 clause 4.1.3
// TS 24.380 clause 14.2
func TestOffer(t *testing.T) {
	b, err := offer(addr, 7, 30000, 30002, controlchannel.Params{
		ImplicitRequest: true, Granted: true, FloorSSRC: 1234, HasFloorSSRC: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	want := "v=0\r\no=- 7 1 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\nt=0 0\r\n" +
		"m=audio 30000 RTP/AVP 96\r\ni=speech\r\nb=AS:41\r\na=rtpmap:96 AMR-WB/16000/1\r\n" +
		"a=fmtp:96 mode-change-capability=2;max-red=0\r\na=ptime:20\r\na=maxptime:240\r\n" +
		"m=application 30002 udp MCPTT\r\na=fmtp:MCPTT mc_granted;mc_implicit_request;mc_floor_ssrc=1234\r\n"
	if string(b) != want {
		t.Errorf("offer\n%s\nwant\n%s", b, want)
	}

	b, err = offer(netip.MustParseAddr("2001:db8::1"), 7, 30000, 30002, controlchannel.Params{})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(b), "\r\nb=AS:49\r\n") {
		t.Errorf("IPv6 offer\n%s", b)
	}
}

// TS 24.379 clause 6.2.2
// RFC 3264 section 6
// RFC 4867 section 8.3.1
// TS 24.380 clause 14.3
func TestAnswerOffer(t *testing.T) {
	o := "v=0\r\no=- 1 1 IN IP4 192.0.2.100\r\ns=-\r\nc=IN IP4 192.0.2.100\r\nt=0 0\r\n" +
		"m=audio 20000 RTP/AVP 98 97 96\r\na=rtpmap:98 AMR-WB/16000/1\r\na=fmtp:98 octet-align=1;crc=1\r\n" +
		"a=rtpmap:97 AMR-WB/16000/1\r\na=fmtp:97 octet-align=1;mode-set=0,1;mode-change-period=2;max-red=40;x-vendor=1\r\n" +
		"a=rtpmap:96 AMR-WB/16000/1\r\na=recvonly\r\n" +
		"m=video 20010 RTP/AVP 100\r\na=rtpmap:100 H264/90000\r\n" +
		"m=application 21000 udp MCPTT\r\na=fmtp:MCPTT mc_priority=5;mc_floor_ssrc=99\r\n"

	b, n, err := answerOffer([]byte(o), addr, 7, 30000, 30002, controlchannel.Params{Priority: 255, FloorSSRC: 4, HasFloorSSRC: true})
	if err != nil {
		t.Fatal(err)
	}

	want := "v=0\r\no=- 7 1 IN IP4 192.0.2.1\r\ns=-\r\nc=IN IP4 192.0.2.1\r\nt=0 0\r\n" +
		"m=audio 30000 RTP/AVP 97\r\ni=speech\r\nb=AS:26\r\na=rtpmap:97 AMR-WB/16000/1\r\n" +
		"a=fmtp:97 octet-align=1;mode-set=0,1;mode-change-capability=2;max-red=0\r\n" +
		"a=ptime:20\r\na=maxptime:240\r\na=sendonly\r\n" +
		"m=video 0 RTP/AVP 100\r\na=rtpmap:100 H264/90000\r\n" +
		"m=application 30002 udp MCPTT\r\na=fmtp:MCPTT mc_priority=5;mc_floor_ssrc=4\r\n"
	if string(b) != want {
		t.Errorf("answer\n%s\nwant\n%s", b, want)
	}

	if f := n.format; f.pt != 97 || !f.octetAligned || f.mode != 0 {
		t.Errorf("format %+v", f)
	}

	if r := n.remote; r.audio.String() != "192.0.2.100:20000" || r.rtcp.Port() != 20001 || r.control.String() != "192.0.2.100:21000" {
		t.Errorf("remote %+v", r)
	}

	if !n.offered.HasFloorSSRC || n.offered.FloorSSRC != 99 {
		t.Errorf("offered %+v", n.offered)
	}

	for _, bad := range []string{
		strings.Split(o, "m=application")[0],
		strings.Replace(o, "a=fmtp:97 octet-align=1;mode-set=0,1;mode-change-period=2;max-red=40;x-vendor=1\r\n"+
			"a=rtpmap:96 AMR-WB/16000/1\r\n", "a=fmtp:97 interleaving=4\r\n", 1),
		strings.Replace(o, "RTP/AVP 98 97 96", "RTP/SAVP 98 97 96", 1),
	} {
		if _, _, err := answerOffer([]byte(bad), addr, 7, 30000, 30002, controlchannel.Params{}); err == nil {
			t.Errorf("answered\n%s", bad)
		}
	}
}

// TS 24.380 clause 14.4
// RFC 4867 section 8.3.1
func TestTakeAnswer(t *testing.T) {
	local := controlchannel.Params{ImplicitRequest: true, FloorSSRC: 4, HasFloorSSRC: true}
	a := "v=0\r\no=- 1 1 IN IP4 192.0.2.100\r\ns=-\r\nc=IN IP4 192.0.2.100\r\nt=0 0\r\n" +
		"m=audio 20000 RTP/AVP 96\r\na=rtpmap:96 AMR-WB/16000/1\r\na=fmtp:96 mode-set=8\r\n" +
		"m=application 21000 udp MCPTT\r\na=fmtp:MCPTT mc_queueing;mc_implicit_request;mc_ssrc=77;mc_floor_ssrc=5\r\n"

	n, err := takeAnswer([]byte(a), local)
	if err != nil {
		t.Fatal(err)
	}

	if c := n.control; !c.ImplicitRequest || c.Queueing || !c.HasSSRC || c.SSRC != 77 || c.FloorSSRC != 5 || n.format.mode != 8 {
		t.Errorf("negotiated %+v", n)
	}

	for _, bad := range []string{
		strings.Replace(a, "mode-set=8", "octet-align=1", 1),
		strings.Replace(a, "m=application 21000", "m=application 0", 1),
		strings.Replace(a, "m=audio 20000 RTP/AVP 96", "m=audio 20000 RTP/AVP 97", 1),
	} {
		if _, err := takeAnswer([]byte(bad), local); err == nil {
			t.Errorf("taken\n%s", bad)
		}
	}
}

// TS 22.179 clause 6.15.3.2
func TestHeardTrack(t *testing.T) {
	var h Heard

	pkt := func(seq uint16, ts uint32, marker bool) {
		h.track(rtp.Packet{Sequence: seq, Timestamp: ts, Marker: marker}, 1)
	}

	pkt(10, 0, true)
	pkt(11, 320, false)
	pkt(13, 960, false)
	pkt(16, 960+320*20, false)
	pkt(17, 960+320*21, false)
	pkt(19, 960+320*50, true)

	if h.Bursts != 3 || h.MidLost != 1 || h.InitialLost != 2 || h.TrailingLost != 1 {
		t.Errorf("%+v", h)
	}
}

// TS 33.180 clause B.5
func TestSetToken(t *testing.T) {
	c := &Client{cfg: Config{Token: "first"}}

	if got := c.token(); got != "first" {
		t.Fatalf("token = %q, want the configured one", got)
	}

	c.SetToken("refreshed")

	if got := c.token(); got != "refreshed" {
		t.Fatalf("token = %q, want the refreshed one", got)
	}
}
