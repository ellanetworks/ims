package echo

import (
	"github.com/ellanetworks/ims/sip/sdp"
)

type qos struct {
	segmented bool
	peer      string
	desired   []sdp.Precondition
}

func (m *session) offeredQoS(om *sdp.Media) *qos {
	if !m.qos {
		return nil
	}

	pres, _ := om.Preconditions()

	q := &qos{peer: sdp.QoSNone}
	found := false

	for _, p := range pres {
		if p.Type != sdp.QoS {
			continue
		}

		found = true

		switch {
		case p.Kind == sdp.Current && p.Status == sdp.StatusLocal:
			q.segmented, q.peer = true, p.Direction
		case p.Kind == sdp.Current && p.Status == sdp.StatusE2E:
			q.peer = p.Direction
		case p.Kind == sdp.Current:
			q.segmented = true
		case p.Kind == sdp.Desired:
			q.segmented = q.segmented || p.Status != sdp.StatusE2E
			q.desired = append(q.desired, p.Invert())
		}
	}

	if !found {
		return nil
	}

	return q
}

// RFC 3312 section 5.2
// RFC 3312 section 6
// RFC 3312 section 7
func (q *qos) preconditions() []sdp.Precondition {
	var out []sdp.Precondition

	if q.segmented {
		out = append(out,
			sdp.Precondition{Kind: sdp.Current, Type: sdp.QoS, Status: sdp.StatusLocal, Direction: sdp.QoSSendRecv},
			sdp.Precondition{Kind: sdp.Current, Type: sdp.QoS, Status: sdp.StatusRemote, Direction: q.peer})
	} else {
		out = append(out, sdp.Precondition{Kind: sdp.Current, Type: sdp.QoS, Status: sdp.StatusE2E, Direction: q.peer})
	}

	out = append(out, q.desired...)

	if q.peer != sdp.QoSSendRecv {
		status := sdp.StatusRemote
		if !q.segmented {
			status = sdp.StatusE2E
		}

		out = append(out, sdp.Precondition{Kind: sdp.Confirmed, Type: sdp.QoS, Status: status, Direction: sdp.QoSSendRecv})
	}

	return out
}

func (q *qos) lines() []string {
	pres := q.preconditions()

	out := make([]string, len(pres))
	for i, p := range pres {
		out[i] = "a=" + p.Kind + ":" + p.String()
	}

	return out
}

// RFC 3312 section 6
func (q *qos) met() bool {
	return sdp.PreconditionsMet(q.preconditions())
}
