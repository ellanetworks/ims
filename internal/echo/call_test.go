package echo

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/sdp"
	"github.com/ellanetworks/ims/sip/siptest"
	"github.com/ellanetworks/ims/sip/transaction"
)

type caller struct {
	t     *testing.T
	n     *siptest.Net
	peer  *siptest.Peer
	echo  netip.AddrPort
	media *phone

	callID string
	cseq   int
	toTag  string
	target string
	invite int
	sdpVer int
}

func newCaller(t *testing.T) *caller {
	t.Helper()

	n := siptest.NewNet(t)
	addr := netip.MustParseAddr(loopback)

	l := transaction.New(n.Config(transaction.Config{Handler: nopHandler{}}))

	t.Cleanup(func() { _ = l.Close() })

	a, err := Start(context.Background(), Config{
		Addresses: []netip.Addr{addr}, Transaction: n.Config(transaction.Config{}), MinPort: 42600, MaxPort: 42699,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		n.Await(func() { _ = a.Shutdown(context.Background()) }, 2*64*transaction.DefaultT1)
	})

	return &caller{
		t: t, n: n, peer: siptest.NewPeer(t, l, netip.AddrPortFrom(addr, sip.DefaultPort)),
		echo: netip.AddrPortFrom(addr, Port), media: newPhone(t), callID: fmt.Sprintf("echo-%s", t.Name()),
	}
}

func (c *caller) offer(qos string, extra ...string) string {
	rtp, rtcp := endpoint(c.media.rtp), endpoint(c.media.rtcp)

	c.sdpVer++

	lines := []string{
		"v=0", fmt.Sprintf("o=- 1 %d IN IP4 %s", c.sdpVer, loopback), "s=-", "c=IN IP4 " + loopback, "t=0 0",
		fmt.Sprintf("m=audio %d RTP/AVP 0 101", rtp.Port),
		fmt.Sprintf("a=rtcp:%d", rtcp.Port),
		"a=rtpmap:101 telephone-event/8000",
	}

	if qos != "" {
		lines = append(lines, "a=curr:qos local "+qos, "a=curr:qos remote none",
			"a=des:qos mandatory local sendrecv", "a=des:qos none remote sendrecv")
	}

	return strings.Join(append(lines, extra...), "\r\n") + "\r\n"
}

func (c *caller) request(method, uri, header, body string) {
	c.t.Helper()

	c.cseq++
	if method == "INVITE" {
		c.invite = c.cseq
	}

	cseq := c.cseq
	if method == "ACK" {
		cseq = c.invite
	}

	to := "<sip:1234@ims.test;user=phone>"
	if c.toTag != "" {
		to += ";tag=" + c.toTag
	}

	msg := fmt.Sprintf("%s %s SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP %s;branch=z9hG4bK-%s-%d\r\n"+
		"Max-Forwards: 70\r\n"+
		"From: <sip:+15550001111@ims.test>;tag=caller\r\n"+
		"To: %s\r\n"+
		"Call-ID: %s\r\n"+
		"CSeq: %d %s\r\n"+
		"Contact: <sip:%s>\r\n",
		method, uri, c.peer.Addr(), strings.ToLower(method), c.cseq, to, c.callID, cseq, method, c.peer.Addr())

	if header != "" {
		msg += header + "\r\n"
	}

	if body != "" {
		msg += "Content-Type: application/sdp\r\n"
	}

	msg += fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)

	m, err := sip.Parse([]byte(msg))
	if err != nil {
		c.t.Fatalf("parse %q: %v", msg, err)
	}

	c.peer.Send(sip.UDP, c.echo, m)
}

func (c *caller) inDialog(method, header, body string) {
	c.t.Helper()

	c.request(method, c.target, header, body)
}

func (c *caller) response(method string) *sip.Response {
	c.t.Helper()

	for {
		res, _ := c.peer.RecvResponse()

		cseq, err := res.Header.CSeq()
		if err != nil {
			c.t.Fatal(err)
		}

		if cseq.Method != method || res.StatusCode == 100 {
			continue
		}

		if tag := toTag(res.Header.Get("To")); tag != "" {
			c.toTag = tag
		}

		if contact := res.Header.Get("Contact"); contact != "" {
			c.target = strings.Trim(strings.SplitN(contact, ";", 2)[0], "<>")
			if i := strings.Index(contact, ">"); i > 0 {
				c.target = strings.TrimPrefix(contact[:i], "<")
			}
		}

		return res
	}
}

func toTag(to string) string {
	_, tag, ok := strings.Cut(to, ";tag=")
	if !ok {
		return ""
	}

	tag, _, _ = strings.Cut(tag, ";")

	return tag
}

func (c *caller) answer(res *sip.Response) *sdp.Session {
	c.t.Helper()

	s, err := sdp.Parse(res.Body)
	if err != nil {
		c.t.Fatalf("answer in %d: %v\n%s", res.StatusCode, err, res.Body)
	}

	return s
}

func (c *caller) echoes(answer *sdp.Session) {
	c.t.Helper()

	e, err := answer.RTPEndpoint(0)
	if err != nil {
		c.t.Fatal(err)
	}

	b := rtpPacket(0x11111111, 1, "voice")
	if _, err := c.media.rtp.WriteToUDPAddrPort(b, netip.AddrPortFrom(e.Addr, e.Port)); err != nil {
		c.t.Fatal(err)
	}

	got, ok := c.media.recv(c.media.rtp, time.Second)
	if !ok || string(got[12:]) != "voice" || binary.BigEndian.Uint32(got[8:]) == 0x11111111 {
		c.t.Fatalf("no echo of the RTP: %x", got)
	}
}

const (
	preconditions = "Supported: 100rel, precondition, timer"
	plain         = "Supported: 100rel, timer"
)

func TestCallWithPreconditions(t *testing.T) {
	c := newCaller(t)

	c.request("INVITE", "sip:echo.ims.test", preconditions, c.offer("none"))

	res := c.response("INVITE")
	if res.StatusCode != 183 || !res.Header.HasOptionTag("Require", sip.OptionTag100rel) ||
		!res.Header.HasOptionTag("Require", sip.OptionTagPrecondition) {
		t.Fatalf("got %d, want a reliable 183 with preconditions:\n%s", res.StatusCode, res)
	}

	if body := string(res.Body); !strings.Contains(body, "a=conf:qos remote sendrecv") ||
		!strings.Contains(body, "a=curr:qos local sendrecv") {
		t.Fatalf("answer does not ask for confirmation:\n%s", body)
	}

	rseq, _ := res.Header.RSeq()
	c.inDialog("PRACK", fmt.Sprintf("RAck: %d %d INVITE", rseq, c.invite), "")

	if res := c.response("PRACK"); res.StatusCode != 200 {
		t.Fatalf("PRACK got %d", res.StatusCode)
	}

	c.peer.RecvNone(50 * time.Millisecond)

	c.inDialog("UPDATE", "Require: precondition", c.offer("sendrecv"))

	res = c.response("UPDATE")
	if res.StatusCode != 200 || strings.Contains(string(res.Body), "a=conf:") {
		t.Fatalf("UPDATE got %d:\n%s", res.StatusCode, res)
	}

	answer := c.answer(res)

	if res := c.response("INVITE"); res.StatusCode != 200 {
		t.Fatalf("INVITE got %d, want 200 once the preconditions are met", res.StatusCode)
	}

	c.inDialog("ACK", "", "")
	c.echoes(answer)

	c.inDialog("BYE", "", "")

	if res := c.response("BYE"); res.StatusCode != 200 {
		t.Fatalf("BYE got %d", res.StatusCode)
	}
}

func TestCallWithoutPreconditions(t *testing.T) {
	c := newCaller(t)

	c.request("INVITE", "sip:echo.ims.test", plain, c.offer(""))

	res := c.response("INVITE")
	if res.StatusCode != 200 || res.Header.HasOptionTag("Require", sip.OptionTagPrecondition) {
		t.Fatalf("got %d, want 200:\n%s", res.StatusCode, res)
	}

	c.inDialog("ACK", "", "")
	c.echoes(c.answer(res))
}

func TestCallPreconditionsMetInOffer(t *testing.T) {
	c := newCaller(t)

	c.request("INVITE", "sip:echo.ims.test", preconditions, c.offer("sendrecv"))

	if res := c.response("INVITE"); res.StatusCode != 200 {
		t.Fatalf("got %d, want 200 when the phone already reserved", res.StatusCode)
	}
}

func TestCallPreconditionsUnmet(t *testing.T) {
	c := newCaller(t)

	c.request("INVITE", "sip:echo.ims.test", preconditions, c.offer("none"))

	res := c.response("INVITE")
	rseq, _ := res.Header.RSeq()
	c.inDialog("PRACK", fmt.Sprintf("RAck: %d %d INVITE", rseq, c.invite), "")
	c.response("PRACK")

	c.n.Advance(preconditionTimeout)

	res = c.response("INVITE")
	if res.StatusCode != 580 {
		t.Fatalf("got %d, want 580", res.StatusCode)
	}

	failure, err := sdp.Parse(res.Body)
	if err != nil {
		t.Fatalf("580 without a failure description: %v", err)
	}

	if len(failure.Media) != 1 || failure.Media[0].Port() != 0 {
		t.Fatalf("failure description:\n%s\nwant one m= line with port 0", res.Body)
	}

	if body := string(res.Body); !strings.Contains(body, "a=des:qos failure remote sendrecv") {
		t.Fatalf("failure description does not name the unmet precondition:\n%s", body)
	}
}

func TestCallSilentUntilAnswered(t *testing.T) {
	c := newCaller(t)

	c.request("INVITE", "sip:echo.ims.test", preconditions, c.offer("none"))

	res := c.response("INVITE")
	answer := c.answer(res)

	e, err := answer.RTPEndpoint(0)
	if err != nil {
		t.Fatal(err)
	}

	b := rtpPacket(0x11111111, 1, "early")
	if _, err := c.media.rtp.WriteToUDPAddrPort(b, netip.AddrPortFrom(e.Addr, e.Port)); err != nil {
		t.Fatal(err)
	}

	if got, ok := c.media.recv(c.media.rtp, 200*time.Millisecond); ok {
		t.Fatalf("media echoed while the preconditions were not met: %x", got)
	}
}

func TestCallHeldNotHungUp(t *testing.T) {
	c := newCaller(t)

	c.request("INVITE", "sip:echo.ims.test", plain, c.offer(""))

	res := c.response("INVITE")
	c.inDialog("ACK", "", "")
	c.echoes(c.answer(res))

	c.inDialog("INVITE", plain, c.offer("", "a=sendonly"))

	res = c.response("INVITE")
	if res.StatusCode != 200 || !strings.Contains(string(res.Body), "a=recvonly") {
		t.Fatalf("hold got %d:\n%s", res.StatusCode, res.Body)
	}

	c.inDialog("ACK", "", "")

	c.n.Advance(3 * idleTimeout)
	c.peer.RecvNone(50 * time.Millisecond)
}

func TestCallIdle(t *testing.T) {
	c := newCaller(t)

	c.request("INVITE", "sip:echo.ims.test", plain, c.offer(""))

	res := c.response("INVITE")
	c.inDialog("ACK", "", "")

	c.echoes(c.answer(res))

	c.n.Advance(idleTimeout - time.Second)
	c.peer.RecvNone(50 * time.Millisecond)

	c.n.Advance(2 * time.Second)

	req, _ := c.peer.RecvRequest()
	if req.Method != "BYE" {
		t.Fatalf("got %s, want a BYE after %s without media", req.Method, idleTimeout)
	}
}

func TestCallRejected(t *testing.T) {
	for name, tc := range map[string]struct {
		header, body string
		code         int
	}{
		"no offer":  {plain, "", 488},
		"no audio":  {plain, "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=video 4000 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n", 488},
		"no 100rel": {"Require: precondition", "", 421},
		"IPv6 only": {plain, "v=0\r\no=- 1 1 IN IP6 ::1\r\ns=-\r\nc=IN IP6 ::1\r\nt=0 0\r\nm=audio 4000 RTP/AVP 0\r\n", 488},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCaller(t)

			body := tc.body
			if tc.code == 421 {
				body = c.offer("none")
			}

			c.request("INVITE", "sip:echo.ims.test", tc.header, body)

			if res := c.response("INVITE"); res.StatusCode != tc.code {
				t.Fatalf("got %d, want %d:\n%s", res.StatusCode, tc.code, res)
			}
		})
	}
}

type nopHandler struct{}

func (nopHandler) HandleRequest(context.Context, *transaction.ServerTransaction, *sip.Request) {}

func (nopHandler) HandleCancel(context.Context, *transaction.ServerTransaction, *sip.Request) {}

func (nopHandler) HandleAck(context.Context, *sip.Request) {}

func (nopHandler) HandleTransactionError(context.Context, *transaction.ServerTransaction, error) {}
