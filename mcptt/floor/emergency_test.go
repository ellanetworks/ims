package floor

import (
	"testing"

	"github.com/ellanetworks/ims/mcptt/floorctl"
)

func emergencyRequest() floorctl.Message {
	return floorctl.Message{Type: floorctl.Request, Indicator: ptr(floorctl.IndicatorEmergency)}
}

func emergencyOn(msg floorctl.Message) bool {
	return msg.Indicator != nil && *msg.Indicator&floorctl.IndicatorEmergency != 0
}

// TS 24.380 clause 8.2.3.15
func TestEmergencyIndicator(t *testing.T) {
	s, out, _, ms := started(t)
	s.SetEmergency(true)

	ms[0].Receive(floorctl.Message{Type: floorctl.Request})

	sent := out.take()
	want(t, sent, "a:Granted", "b:Taken", "c:Taken")

	for _, m := range sent {
		if !emergencyOn(m.msg) {
			t.Errorf("%s:%s without the emergency indicator", m.to, name(m.msg.Type))
		}
	}

	s.SetEmergency(false)
	ms[0].Receive(floorctl.Message{Type: floorctl.Release})

	for _, m := range out.take() {
		if m.msg.Indicator != nil {
			t.Errorf("%s:%s with indicator %v once the emergency ended", m.to, name(m.msg.Type), *m.msg.Indicator)
		}
	}
}

// TS 24.380 clause 6.3.4.4.7
func TestPreempt(t *testing.T) {
	s, out, _, ms := granted(t)
	s.SetEmergency(true)
	ms[1].SetPreEmptive(true)

	ms[1].Receive(emergencyRequest())

	sent := out.take()
	want(t, sent, "a:Revoke")

	if sent[0].msg.RejectCause.Cause != floorctl.RevokePreempted || !emergencyOn(sent[0].msg) || s.state != gPendingRevoke {
		t.Fatalf("revoke %+v, general %d", sent[0].msg, s.state)
	}

	ms[0].Receive(floorctl.Message{Type: floorctl.Release})

	sent = out.take()
	want(t, sent, "b:Granted", "a:Taken", "c:Taken")

	if s.granted != ms[1] || sent[1].msg.GrantedPartyID != "b" {
		t.Errorf("granted %v, Floor Taken %+v", s.granted, sent[2].msg)
	}
}

// TS 24.380 clause 4.1.1.4
func TestPreemptNeeds(t *testing.T) {
	for _, c := range []struct {
		name               string
		preemptive, talker bool
		indicator          bool
	}{
		{"not pre-emptive", false, false, true},
		{"no emergency indicator", true, false, false},
		{"pre-emptive talker", true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, out, _, ms := granted(t)
			s.SetEmergency(true)
			ms[1].SetPreEmptive(c.preemptive)
			ms[0].SetPreEmptive(c.talker)

			msg := floorctl.Message{Type: floorctl.Request}
			if c.indicator {
				msg = emergencyRequest()
			}

			ms[1].Receive(msg)

			for _, m := range out.take() {
				if m.msg.Type == floorctl.Revoke {
					t.Fatalf("Floor Revoke to %s", m.to)
				}
			}

			if s.granted != ms[0] || s.preemptor != nil {
				t.Errorf("granted %v, preemptor %v", s.granted, s.preemptor)
			}
		})
	}
}

// TS 24.380 clause 6.3.4.3.6
func TestImplicitRequestIdle(t *testing.T) {
	s, out, _, ms := started(t)
	s.SetEmergency(true)

	ms[2].ImplicitRequest()
	want(t, out.take(), "c:Granted", "a:Taken", "b:Taken")
}

// TS 24.380 clause 6.3.4.4.12
func TestImplicitRequestTaken(t *testing.T) {
	s, out, _, ms := granted(t)
	s.SetEmergency(true)

	ms[2].SetPreEmptive(true)
	ms[2].ImplicitRequest()
	want(t, out.take(), "a:Revoke")

	ms[0].Receive(floorctl.Message{Type: floorctl.Release})
	want(t, out.take(), "c:Granted", "a:Taken", "b:Taken")

	ms[1].ImplicitRequest()
	want(t, out.take(), "c:Revoke")

	ms[0].ImplicitRequest()
	ms[2].Receive(floorctl.Message{Type: floorctl.Release})
	want(t, out.take(), "a:Granted", "b:Taken", "c:Taken")
}

func TestPreemptorLeaves(t *testing.T) {
	s, out, _, ms := granted(t)
	ms[1].SetPreEmptive(true)
	ms[1].Receive(emergencyRequest())
	out.take()

	ms[1].SetPreEmptive(false)
	ms[0].Receive(floorctl.Message{Type: floorctl.Release})

	if s.granted != nil || s.state != gIdle {
		t.Errorf("granted %v, general %d", s.granted, s.state)
	}
}

// TS 24.380 clause 6.3.4.4.12
func TestJoinPreempting(t *testing.T) {
	s, out, _, _ := granted(t)
	s.SetEmergency(true)

	d := s.JoinPreempting(member("d", 400))

	want(t, out.take(), "a:Revoke")

	s.members[0].Receive(floorctl.Message{Type: floorctl.Release})
	want(t, out.take(), "d:Granted", "a:Taken", "b:Taken", "c:Taken")

	if s.granted != d {
		t.Errorf("granted %v", s.granted)
	}

	e := s.JoinPreempting(member("e", 500))

	want(t, out.take(), "d:Revoke")

	if s.preemptor != e {
		t.Errorf("pre-emptor %v", s.preemptor)
	}
}

func TestJoinPreemptingIdle(t *testing.T) {
	s, out, _, _ := started(t)

	s.JoinPreempting(member("d", 400))
	want(t, out.take(), "d:Granted", "a:Taken", "b:Taken", "c:Taken")
}
