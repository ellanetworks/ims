package echo

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/ellanetworks/ims/sip/sdp"
)

var errNoAudio = errors.New("echo: no audio stream to echo in the offer")

const telephoneEvent = "telephone-event"

var videoRepair = []string{"rtx", "red", "ulpfec", "flexfec"}

var kept = []string{
	"rtpmap", "fmtp", "ptime", "maxptime", "rtcp-fb", "rtcp-mux", "rtcp-rsize", "extmap", "imageattr", "framesize",
	"framerate", "mid", "label",
}

type format struct {
	sdp.RTPMap
	events    uint8
	hasEvents bool
}

type answered struct {
	kind      string
	format    format
	direction sdp.Direction
	remote    sdp.Endpoint
	rtcp      sdp.Endpoint
	mux       bool
	rtcpOff   bool
	qos       *qos
}

// RFC 3264 section 6
func disabled(d sdp.MediaDesc) sdp.MediaDesc {
	d.Port, d.NumPorts = 0, 0
	if len(d.Formats) == 0 {
		d.Formats = []string{"0"}
	}

	return d
}

func (m *session) accept(offer *sdp.Session, i int, desc sdp.MediaDesc, taken map[string]bool) (answered, bool) {
	om := offer.Media[i]

	switch {
	case om.Port() == 0, !strings.EqualFold(desc.Proto, "RTP/AVP") && !strings.EqualFold(desc.Proto, "RTP/AVPF"):
		return answered{}, false
	case desc.Type != sdp.Audio && desc.Type != sdp.Video, taken[desc.Type]:
		return answered{}, false
	}

	f, ok := choose(om, desc.Type)
	if !ok {
		return answered{}, false
	}

	remote, err := offer.RTPEndpoint(i)
	if err != nil || !remote.Addr.IsValid() || remote.Addr.IsUnspecified() || remote.Addr.Is4() != m.addr.Is4() {
		return answered{}, false
	}

	rtcp, err := offer.RTCPEndpoint(i)
	if err != nil {
		return answered{}, false
	}

	rs, hasRS := om.Bandwidth("RS")
	rr, hasRR := om.Bandwidth("RR")

	return answered{
		kind: desc.Type, format: f, direction: offer.MediaDirection(i).Reverse(), remote: remote, rtcp: rtcp,
		mux: om.RTCPMux(), rtcpOff: hasRS && hasRR && rs == 0 && rr == 0, qos: m.offeredQoS(om),
	}, true
}

func choose(om *sdp.Media, kind string) (format, bool) {
	codecs, _ := om.Codecs()

	for _, c := range codecs {
		switch {
		case strings.EqualFold(c.Encoding, telephoneEvent), strings.EqualFold(c.Encoding, "CN"):
			continue
		case kind == sdp.Video && slices.ContainsFunc(videoRepair, func(r string) bool { return strings.EqualFold(r, c.Encoding) }):
			continue
		}

		f := format{RTPMap: c}

		if kind == sdp.Audio {
			for _, e := range codecs {
				if strings.EqualFold(e.Encoding, telephoneEvent) && e.ClockRate == c.ClockRate {
					f.events, f.hasEvents = e.Payload, true
					break
				}
			}
		}

		return f, true
	}

	return format{}, false
}

func (f format) payloads() []uint8 {
	if f.hasEvents {
		return []uint8{f.Payload, f.events}
	}

	return []uint8{f.Payload}
}

// RFC 3264 section 6.1
// RFC 3312 section 5.2
func (m *session) mline(om *sdp.Media, desc sdp.MediaDesc, a answered, i int) []string {
	pts := a.format.payloads()

	formats := make([]string, len(pts))
	for j, pt := range pts {
		formats[j] = strconv.Itoa(int(pt))
	}

	desc.Port, desc.NumPorts, desc.Formats = m.portOf(i), 0, formats

	out := []string{"m=" + desc.String()}

	for _, l := range om.Lines[1:] {
		switch {
		case l.Type == 'b':
			out = append(out, "b="+l.Value)
		case l.Type == 'a':
			if v, ok := keptAttr(l.Value, pts); ok {
				out = append(out, "a="+v)
			}
		}
	}

	if a.qos != nil {
		out = append(out, a.qos.lines()...)
	}

	return append(out, "a="+string(a.direction))
}

func keptAttr(v string, pts []uint8) (string, bool) {
	name, value, _ := strings.Cut(v, ":")
	name = strings.ToLower(name)

	if !slices.Contains(kept, name) {
		return "", false
	}

	switch name {
	case "rtpmap", "fmtp", "rtcp-fb":
		target, _, _ := strings.Cut(strings.TrimSpace(value), " ")
		if target == "*" && name == "rtcp-fb" {
			return v, true
		}

		n, err := strconv.ParseUint(target, 10, 8)
		if err != nil || !slices.Contains(pts, uint8(n)) {
			return "", false
		}
	case "extmap":
		return name + ":" + reverseExtmap(value), true
	case "imageattr":
		return name + ":" + swapImageattr(value), true
	}

	return v, true
}

func reverseExtmap(v string) string {
	id, rest, ok := strings.Cut(v, " ")
	if !ok {
		return v
	}

	n, dir, ok := strings.Cut(id, "/")
	if !ok {
		return v
	}

	return n + "/" + string(sdp.Direction(dir).Reverse()) + " " + rest
}

func swapImageattr(v string) string {
	f := strings.Fields(v)

	for i, w := range f {
		switch strings.ToLower(w) {
		case "send":
			f[i] = "recv"
		case "recv":
			f[i] = "send"
		}
	}

	return strings.Join(f, " ")
}

func (m *session) header() []string {
	ip := sdp.IP4
	if m.addr.Is6() {
		ip = sdp.IP6
	}

	return []string{
		"v=0",
		"o=- " + strconv.FormatUint(m.id, 10) + " " + strconv.FormatUint(m.version, 10) + " IN " + ip + " " + m.addr.String(),
		"s=-",
		"c=IN " + ip + " " + m.addr.String(),
		"t=0 0",
	}
}

func build(lines []string) (*sdp.Session, error) {
	s, err := sdp.Parse([]byte(strings.Join(lines, "\r\n") + "\r\n"))
	if err != nil {
		return nil, fmt.Errorf("echo: build the answer: %w", err)
	}

	return s, nil
}

func familyOf(a netip.Addr) string {
	if a.Is4() {
		return "udp4"
	}

	return "udp6"
}
