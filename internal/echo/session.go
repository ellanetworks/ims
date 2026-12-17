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

	if err := m.reconcile(accepted, ok); err != nil {
		return nil, err
	}

	var body []string

	for i, om := range offer.Media {
		if !ok[i] {
			body = append(body, "m="+disabled(descs[i]).String())
			continue
		}

		body = append(body, m.mline(om, descs[i], accepted[i], i)...)
	}

	if m.last == nil || !slices.Equal(m.last, body) {
		m.version++
	}

	m.last, m.answered = body, accepted

	return build(append(m.header(), body...))
}

func (m *session) reconcile(accepted []answered, ok []bool) error {
	for i := len(accepted); i < len(m.streams); i++ {
		if m.streams[i] != nil {
			m.streams[i].close()
		}
	}

	if len(m.streams) > len(accepted) {
		m.streams = m.streams[:len(accepted)]
	}

	for len(m.streams) < len(accepted) {
		m.streams = append(m.streams, nil)
	}

	for i, s := range m.streams {
		if s != nil && (!ok[i] || s.kind != accepted[i].kind) {
			s.close()
			m.streams[i] = nil
		}
	}

	for i := range accepted {
		if !ok[i] || m.streams[i] != nil {
			continue
		}

		s, err := openStream(m.pool, accepted[i].kind, m.cname, m.now)
		if err != nil {
			return err
		}

		m.streams[i] = s
	}

	for i, s := range m.streams {
		if s != nil {
			s.configure(accepted[i])
		}
	}

	return nil
}

func (m *session) portOf(i int) uint16 {
	return m.streams[i].port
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

func (m *session) expectsMedia() bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	for i, a := range m.answered {
		if m.streams[i] != nil && a.direction.Receives() {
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
