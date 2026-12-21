package echo

import (
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ellanetworks/ims/sip/sdp"
)

type session struct {
	addr    netip.Addr
	pool    *portPool
	cname   string
	now     func() time.Time
	id      uint64
	version uint64
	qos     bool

	mu       sync.Mutex
	streams  []*stream
	answered []answered
	last     []string
	offer    *sdp.Session
	live     bool
}

func newSession(addr netip.Addr, pool *portPool, now func() time.Time) *session {
	id := uint64(now().Unix())<<16 | uint64(randomSSRC()&0xffff)

	return &session{addr: addr, pool: pool, cname: "echo@" + addr.String(), now: now, id: id}
}

// RFC 3264 section 6
// RFC 3264 section 8
func (m *session) negotiate(offer *sdp.Session) (*sdp.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	accepted := make([]answered, len(offer.Media))
	ok := make([]bool, len(offer.Media))
	descs := make([]sdp.MediaDesc, len(offer.Media))
	taken := map[string]bool{}

	for i, om := range offer.Media {
		desc, err := om.Desc()
		if err != nil {
			return nil, err
		}

		descs[i] = desc

		if a, yes := m.accept(offer, i, desc, taken); yes {
			accepted[i], ok[i], taken[desc.Type] = a, true, true
		}
	}

	if !taken[sdp.Audio] {
		return nil, errNoAudio
	}

	next, err := m.reconcile(accepted, ok)
	if err != nil {
		return nil, err
	}

	var body []string

	for i, om := range offer.Media {
		if !ok[i] {
			body = append(body, "m="+disabled(descs[i]).String())
			continue
		}

		body = append(body, m.mline(om, descs[i], accepted[i], next[i].port)...)
	}

	version := m.version
	if m.last == nil || !slices.Equal(m.last, body) {
		m.version++
	}

	answer, err := build(append(m.header(offer), body...))
	if err != nil {
		m.version = version

		for _, s := range next {
			if s != nil && !slices.Contains(m.streams, s) {
				s.close()
			}
		}

		return nil, err
	}

	for _, s := range m.streams {
		if s != nil && !slices.Contains(next, s) {
			s.close()
		}
	}

	for i, s := range next {
		if s != nil {
			s.configure(accepted[i], m.live)
		}
	}

	m.streams, m.last, m.answered, m.offer = next, body, accepted, offer

	return answer, nil
}

func (m *session) reconcile(accepted []answered, ok []bool) ([]*stream, error) {
	next := make([]*stream, len(accepted))

	var opened []*stream

	for i := range accepted {
		if !ok[i] {
			continue
		}

		if i < len(m.streams) && m.streams[i] != nil && m.streams[i].kind == accepted[i].kind {
			next[i] = m.streams[i]
			continue
		}

		s, err := openStream(m.pool, accepted[i].kind, m.cname, m.now)
		if err != nil {
			for _, o := range opened {
				o.close()
			}

			return nil, err
		}

		opened = append(opened, s)
		next[i] = s
	}

	return next, nil
}

// RFC 3312 section 6
func (m *session) activate() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.live = true

	for i, s := range m.streams {
		if s != nil {
			s.configure(m.answered[i], true)
		}
	}
}

// RFC 3312 section 8
func (m *session) failure() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.offer == nil {
		return nil
	}

	lines := m.header(m.offer)

	for i, om := range m.offer.Media {
		desc, err := om.Desc()
		if err != nil {
			return nil
		}

		lines = append(lines, "m="+disabled(desc).String())

		if i < len(m.answered) && m.answered[i].qos != nil {
			for _, p := range m.answered[i].qos.failed() {
				lines = append(lines, "a="+p.Kind+":"+p.String())
			}
		}
	}

	s, err := build(lines)
	if err != nil {
		return nil
	}

	return s.Bytes()
}

// RFC 3312 section 6
func (m *session) met() bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	for i, a := range m.answered {
		if m.streams[i] != nil && a.qos != nil && !a.qos.met() {
			return false
		}
	}

	return true
}

func (m *session) twoWay() bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	for i, a := range m.answered {
		if m.streams[i] != nil && a.direction == sdp.SendRecv {
			return true
		}
	}

	return false
}

func (m *session) lastHeard() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()

	var last time.Time

	for _, s := range m.streams {
		if s != nil && s.lastHeard().After(last) {
			last = s.lastHeard()
		}
	}

	return last
}

func (m *session) close() {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, s := range m.streams {
		if s != nil {
			s.close()
		}
	}

	m.streams = nil
}

func offerQoS(offer *sdp.Session) bool {
	for _, om := range offer.Media {
		pres, _ := om.Preconditions()
		if slices.ContainsFunc(pres, func(p sdp.Precondition) bool { return strings.EqualFold(p.Type, sdp.QoS) }) {
			return true
		}
	}

	return false
}
