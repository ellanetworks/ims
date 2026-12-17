package echo

import (
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/ims/sip/sdp"
)

const loopback = "127.0.0.1"

func offerOf(t *testing.T, lines ...string) *sdp.Session {
	t.Helper()

	head := []string{"v=0", "o=- 1 1 IN IP4 " + loopback, "s=-", "c=IN IP4 " + loopback, "t=0 0"}

	s, err := sdp.Parse([]byte(strings.Join(append(head, lines...), "\r\n") + "\r\n"))
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func newTestSession(t *testing.T, qos bool) *session {
	t.Helper()

	addr := netip.MustParseAddr(loopback)
	m := newSession(addr, newPortPool(addr, 42000, 42099), time.Now)
	m.qos = qos

	t.Cleanup(m.close)

	return m
}

func lines(t *testing.T, s *sdp.Session, i int) []string {
	t.Helper()

	var out []string
	for _, l := range s.Media[i].Lines {
		out = append(out, string(l.Type)+"="+l.Value)
	}

	return out
}

func TestAnswerAudio(t *testing.T) {
	m := newTestSession(t, false)

	answer, err := m.negotiate(offerOf(t,
		"m=audio 4000 RTP/AVP 96 97 98 100",
		"b=AS:41",
		"a=rtpmap:96 EVS/16000",
		"a=rtpmap:97 AMR-WB/16000",
		"a=fmtp:97 mode-change-capability=2",
		"a=rtpmap:98 telephone-event/8000",
		"a=rtpmap:100 telephone-event/16000",
		"a=fmtp:100 0-15",
		"a=ptime:20",
		"a=maxptime:240",
		"a=sendonly",
		"a=x-unknown:1",
	))
	if err != nil {
		t.Fatal(err)
	}

	port := m.streams[0].port

	want := []string{
		"m=audio " + itoa(port) + " RTP/AVP 96 100",
		"b=AS:41",
		"a=rtpmap:96 EVS/16000",
		"a=rtpmap:100 telephone-event/16000",
		"a=fmtp:100 0-15",
		"a=ptime:20",
		"a=maxptime:240",
		"a=recvonly",
	}

	if got := lines(t, answer, 0); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("answer:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if !strings.Contains(string(answer.Bytes()), "\r\nc=IN IP4 "+loopback+"\r\n") {
		t.Fatalf("no c= line for %s:\n%s", loopback, answer.Bytes())
	}
}

func TestAnswerVideo(t *testing.T) {
	m := newTestSession(t, false)

	answer, err := m.negotiate(offerOf(t,
		"m=audio 4000 RTP/AVP 0",
		"m=video 4002 RTP/AVPF 99 100 101",
		"a=rtpmap:99 rtx/90000",
		"a=fmtp:99 apt=100",
		"a=rtpmap:100 H264/90000",
		"a=fmtp:100 profile-level-id=42e01f",
		"a=rtpmap:101 H265/90000",
		"a=rtcp-fb:* nack",
		"a=rtcp-fb:100 nack pli",
		"a=rtcp-fb:101 ccm fir",
		"a=extmap:7/sendonly urn:3gpp:video-orientation",
		"a=imageattr:100 send [x=640,y=480] recv [x=320,y=240]",
		"m=video 4004 RTP/AVP 100",
		"a=rtpmap:100 H264/90000",
		"m=audio 4006 RTP/AVP 0",
		"m=text 4008 RTP/AVP 98",
	))
	if err != nil {
		t.Fatal(err)
	}

	port := m.streams[1].port

	want := []string{
		"m=video " + itoa(port) + " RTP/AVPF 100",
		"a=rtpmap:100 H264/90000",
		"a=fmtp:100 profile-level-id=42e01f",
		"a=rtcp-fb:* nack",
		"a=rtcp-fb:100 nack pli",
		"a=extmap:7/recvonly urn:3gpp:video-orientation",
		"a=sendrecv",
	}

	if got := lines(t, answer, 1); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("answer:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	for i, kind := range []string{"video", "audio", "text"} {
		if p := answer.Media[i+2].Port(); p != 0 || answer.Media[i+2].Type() != kind {
			t.Fatalf("stream %d: %s port %d, want %s port 0", i+2, answer.Media[i+2].Type(), p, kind)
		}
	}
}

func TestAnswerRejected(t *testing.T) {
	for name, offer := range map[string][]string{
		"no audio":     {"m=video 4000 RTP/AVP 100", "a=rtpmap:100 H264/90000"},
		"audio off":    {"m=audio 0 RTP/AVP 0"},
		"only events":  {"m=audio 4000 RTP/AVP 101", "a=rtpmap:101 telephone-event/8000"},
		"not RTP":      {"m=audio 4000 UDP/TLS/RTP/SAVP 0"},
		"other family": {"m=audio 4000 RTP/AVP 0", "c=IN IP6 ::1"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestSession(t, false)

			if _, err := m.negotiate(offerOf(t, offer...)); !errors.Is(err, errNoAudio) {
				t.Fatalf("got %v, want %v", err, errNoAudio)
			}

			if len(m.streams) != 0 && m.streams[0] != nil {
				t.Fatal("a stream was opened for a rejected offer")
			}
		})
	}
}

func TestAnswerUpdateKeepsPorts(t *testing.T) {
	m := newTestSession(t, false)

	first, err := m.negotiate(offerOf(t, "m=audio 4000 RTP/AVP 0", "m=video 4002 RTP/AVP 100", "a=rtpmap:100 H264/90000"))
	if err != nil {
		t.Fatal(err)
	}

	second, err := m.negotiate(offerOf(t, "m=audio 4000 RTP/AVP 0", "m=video 4002 RTP/AVP 100", "a=rtpmap:100 H264/90000"))
	if err != nil {
		t.Fatal(err)
	}

	if string(first.Bytes()) != string(second.Bytes()) {
		t.Fatalf("an unchanged offer changed the answer:\n%s\n%s", first.Bytes(), second.Bytes())
	}

	audio := m.streams[0].port

	third, err := m.negotiate(offerOf(t, "m=audio 4010 RTP/AVP 0 101", "a=rtpmap:101 telephone-event/8000", "a=sendonly",
		"m=video 0 RTP/AVP 100"))
	if err != nil {
		t.Fatal(err)
	}

	if third.Media[0].Port() != audio {
		t.Fatalf("audio moved from %d to %d", audio, third.Media[0].Port())
	}

	if third.Media[1].Port() != 0 || m.streams[1] != nil {
		t.Fatal("video still open after the phone removed it")
	}

	if o := origin(t, third); o == origin(t, second) {
		t.Fatal("o= version unchanged after a new answer")
	}

	if got := m.answered[0].remote.Port; got != 4010 {
		t.Fatalf("remote RTP port %d, want 4010", got)
	}
}

func origin(t *testing.T, s *sdp.Session) string {
	t.Helper()

	for _, l := range s.Lines {
		if l.Type == 'o' {
			return l.Value
		}
	}

	return ""
}

func TestAnswerNoRTCP(t *testing.T) {
	m := newTestSession(t, false)

	if _, err := m.negotiate(offerOf(t, "m=audio 4000 RTP/AVP 0", "b=RS:0", "b=RR:0")); err != nil {
		t.Fatal(err)
	}

	if !m.answered[0].rtcpOff {
		t.Fatal("RTCP on with b=RS:0 and b=RR:0")
	}
}

func TestAnswerPreconditions(t *testing.T) {
	m := newTestSession(t, true)

	offer := []string{
		"m=audio 4000 RTP/AVP 0",
		"a=curr:qos local none",
		"a=curr:qos remote none",
		"a=des:qos mandatory local sendrecv",
		"a=des:qos optional remote sendrecv",
	}

	answer, err := m.negotiate(offerOf(t, offer...))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"a=curr:qos local sendrecv",
		"a=curr:qos remote none",
		"a=des:qos mandatory remote sendrecv",
		"a=des:qos optional local sendrecv",
		"a=conf:qos remote sendrecv",
	}

	got := lines(t, answer, 0)
	if strings.Join(got[1:len(got)-1], "\n") != strings.Join(want, "\n") {
		t.Fatalf("answer:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if m.met() {
		t.Fatal("met before the phone reserved")
	}

	offer[1] = "a=curr:qos local sendrecv"

	answer, err = m.negotiate(offerOf(t, offer...))
	if err != nil {
		t.Fatal(err)
	}

	if !m.met() {
		t.Fatalf("not met after the phone reserved:\n%s", answer.Bytes())
	}

	if strings.Contains(string(answer.Bytes()), "a=conf:") {
		t.Fatal("conf still asked after the phone reserved")
	}
}

func TestAnswerPreconditionsOff(t *testing.T) {
	m := newTestSession(t, false)

	answer, err := m.negotiate(offerOf(t, "m=audio 4000 RTP/AVP 0", "a=curr:qos local none", "a=des:qos mandatory local sendrecv"))
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(answer.Bytes()), "qos") || !m.met() {
		t.Fatalf("preconditions in an answer without them:\n%s", answer.Bytes())
	}
}

func itoa(p uint16) string {
	return strconv.Itoa(int(p))
}

func TestAnswerPreconditionsAsymmetric(t *testing.T) {
	for name, tc := range map[string]struct {
		curr, des, wantCurr, wantDes string
		met                          bool
	}{
		"downlink only, uplink wanted": {"local recv", "mandatory local send", "remote send", "mandatory remote recv", false},
		"uplink reserved":              {"local send", "mandatory local send", "remote recv", "mandatory remote recv", true},
		"e2e uplink reserved":          {"e2e send", "mandatory e2e send", "e2e recv", "mandatory e2e recv", true},
		"e2e downlink only":            {"e2e recv", "mandatory e2e send", "e2e send", "mandatory e2e recv", false},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestSession(t, true)

			answer, err := m.negotiate(offerOf(t, "m=audio 4000 RTP/AVP 0", "a=curr:qos "+tc.curr, "a=des:qos "+tc.des))
			if err != nil {
				t.Fatal(err)
			}

			body := string(answer.Bytes())
			if !strings.Contains(body, "a=curr:qos "+tc.wantCurr+"\r\n") || !strings.Contains(body, "a=des:qos "+tc.wantDes+"\r\n") {
				t.Fatalf("want curr %q and des %q in:\n%s", tc.wantCurr, tc.wantDes, body)
			}

			if m.met() != tc.met {
				t.Fatalf("met = %t, want %t", m.met(), tc.met)
			}
		})
	}
}

func TestAnswerTiming(t *testing.T) {
	m := newTestSession(t, false)

	offer, err := sdp.Parse([]byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=3034423619 3042462419\r\n" +
		"r=604800 3600 0 90000\r\nm=audio 4000 RTP/AVP 0\r\n"))
	if err != nil {
		t.Fatal(err)
	}

	answer, err := m.negotiate(offer)
	if err != nil {
		t.Fatal(err)
	}

	if body := string(answer.Bytes()); !strings.Contains(body, "\r\nt=3034423619 3042462419\r\nr=604800 3600 0 90000\r\n") {
		t.Fatalf("t= and r= of the offer not in the answer:\n%s", body)
	}
}

func TestAnswerEVS(t *testing.T) {
	for name, tc := range map[string]struct {
		fmtp, want string
	}{
		"symmetric":       {"br=5.9-24.4;bw=nb-swb", "br=5.9-24.4;bw=nb-swb"},
		"asymmetric":      {"br-send=9.6-24.4;br-recv=5.9-13.2", "br-recv=9.6-13.2;br-send=9.6-13.2"},
		"send only given": {"br-send=13.2;bw-send=swb", "br-recv=13.2;bw-recv=swb"},
		"bandwidths":      {"bw-send=wb-fb;bw-recv=nb-swb", "bw-recv=wb-swb;bw-send=wb-swb"},
		"channels":        {"ch-send=1;ch-recv=1", "ch-recv=1;ch-send=1"},
		"dtx-recv kept":   {"dtx-recv=0;cmr=1", "cmr=1;dtx-recv=0"},
		"others kept":     {"hf-only=1;max-red=220", "hf-only=1;max-red=220"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestSession(t, false)

			answer, err := m.negotiate(offerOf(t, "m=audio 4000 RTP/AVP 96", "a=rtpmap:96 EVS/16000", "a=fmtp:96 "+tc.fmtp))
			if err != nil {
				t.Fatal(err)
			}

			if body := string(answer.Bytes()); !strings.Contains(body, "a=fmtp:96 "+tc.want+"\r\n") {
				t.Fatalf("want a=fmtp:96 %s in:\n%s", tc.want, body)
			}
		})
	}
}

func TestAnswerEVSNoMirror(t *testing.T) {
	m := newTestSession(t, false)

	answer, err := m.negotiate(offerOf(t,
		"m=audio 4000 RTP/AVP 96 97 98",
		"a=rtpmap:96 EVS/16000",
		"a=fmtp:96 br-send=24.4;br-recv=13.2",
		"a=rtpmap:97 EVS/16000",
		"a=fmtp:97 ch-send=2;ch-recv=1",
		"a=rtpmap:98 AMR-WB/16000",
	))
	if err != nil {
		t.Fatal(err)
	}

	codecs, _ := answer.Media[0].Codecs()
	if len(codecs) != 1 || codecs[0].Encoding != "AMR-WB" {
		t.Fatalf("codecs %+v, want AMR-WB when no EVS payload type can be mirrored", codecs)
	}
}

func TestAnswerHeaderExtensions(t *testing.T) {
	m := newTestSession(t, false)

	if _, err := m.negotiate(offerOf(t,
		"m=audio 4000 RTP/AVP 0",
		"a=extmap:1 urn:ietf:params:rtp-hdrext:ssrc-audio-level",
		"a=extmap:2/sendonly urn:3gpp:video-orientation",
		"a=extmap:3/recvonly urn:ietf:params:rtp-hdrext:toffset",
		"a=extmap:4/inactive urn:example",
	)); err != nil {
		t.Fatal(err)
	}

	if got := m.answered[0].sendExt; !slices.Equal(got, []uint8{1, 3}) {
		t.Fatalf("extensions the echo may send: %v, want [1 3]", got)
	}
}

func TestAnswerFailedReinviteKeepsMedia(t *testing.T) {
	addr := netip.MustParseAddr(loopback)
	m := newSession(addr, newPortPool(addr, 42500, 42501), time.Now)
	t.Cleanup(m.close)

	if _, err := m.negotiate(offerOf(t, "m=audio 4000 RTP/AVP 0")); err != nil {
		t.Fatal(err)
	}

	audio := m.streams[0]

	_, err := m.negotiate(offerOf(t, "m=audio 4000 RTP/AVP 0", "m=video 4002 RTP/AVP 100", "a=rtpmap:100 H264/90000"))
	if !errors.Is(err, ErrNoPorts) {
		t.Fatalf("got %v, want %v", err, ErrNoPorts)
	}

	if len(m.streams) != 1 || m.streams[0] != audio || audio.stopped {
		t.Fatal("the audio of the call was lost to a failed re-INVITE")
	}
}

func TestAnswerExtendedRangeExtmap(t *testing.T) {
	m := newTestSession(t, false)

	answer, err := m.negotiate(offerOf(t,
		"m=audio 4000 RTP/AVP 0",
		"a=extmap:1 urn:ietf:params:rtp-hdrext:ssrc-audio-level",
		"a=extmap:4096 urn:example:gps-string",
		"a=extmap:4096 urn:example:gps-binary",
	))
	if err != nil {
		t.Fatal(err)
	}

	body := string(answer.Bytes())
	if strings.Contains(body, "a=extmap:4096") || !strings.Contains(body, "a=extmap:1 urn:ietf:params:rtp-hdrext:ssrc-audio-level\r\n") {
		t.Fatalf("want only the extmap with a valid ID in:\n%s", body)
	}
}
