package mobile

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/ellanetworks/ims/mcptt/client"
	"github.com/ellanetworks/ims/mcptt/floor"
	"github.com/ellanetworks/ims/mcptt/floorctl"
	"github.com/ellanetworks/ims/sip/ua"
)

type event struct {
	Version int    `json:"version"`
	Type    string `json:"type"`
	Call    string `json:"call,omitempty"`

	Registered bool   `json:"registered,omitempty"`
	IMPU       string `json:"impu,omitempty"`
	Reason     string `json:"reason,omitempty"`
	RetryAfter int64  `json:"retryAfter,omitempty"`

	Kind   string `json:"kind,omitempty"`
	Group  string `json:"group,omitempty"`
	Caller string `json:"caller,omitempty"`
	Manual bool   `json:"manual,omitempty"`
	Cause  string `json:"cause,omitempty"`

	Emergency     bool   `json:"emergency,omitempty"`
	Initiator     string `json:"initiator,omitempty"`
	UserEmergency bool   `json:"userEmergency,omitempty"`

	Notice   string `json:"notice,omitempty"`
	Party    string `json:"party,omitempty"`
	Duration *int   `json:"duration,omitempty"`

	On   *bool `json:"on,omitempty"`
	Mode *int  `json:"mode,omitempty"`

	Status int    `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

type events struct {
	p Platform

	mu     sync.Mutex
	queue  []event
	wake   chan struct{}
	closed bool
	done   chan struct{}
}

func newEvents(p Platform) *events {
	e := &events{p: p, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go e.run()

	return e
}

func (e *events) emit(ev event) {
	ev.Version = schemaVersion

	e.mu.Lock()

	if e.closed {
		e.mu.Unlock()
		return
	}

	e.queue = append(e.queue, ev)
	e.mu.Unlock()

	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *events) run() {
	defer close(e.done)

	for {
		e.mu.Lock()
		queue, closed := e.queue, e.closed
		e.queue = nil
		e.mu.Unlock()

		for _, ev := range queue {
			if b, err := json.Marshal(ev); err == nil {
				e.p.Event(string(b))
			}
		}

		if closed {
			return
		}

		if len(queue) == 0 {
			<-e.wake
		}
	}
}

func (e *events) close() {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()

	select {
	case e.wake <- struct{}{}:
	default:
	}
}

var notices = map[floor.NoticeKind]string{
	floor.NoticeGranted: "granted", floor.NoticeDenied: "denied", floor.NoticeTaken: "taken", floor.NoticeIdle: "idle",
	floor.NoticeRevoked: "revoked", floor.NoticeRequestTimeout: "timeout", floor.NoticeMediaEnded: "media-ended",
}

func cause(e ua.End, incoming bool) string {
	switch e.Cause {
	case ua.EndBye:
		if e.Remote {
			return "remote"
		}

		return "local"
	case ua.EndRejected:
		return "rejected"
	case ua.EndCancelled:
		if incoming && e.Remote {
			return "missed"
		}

		return "local"
	}

	return "error"
}

func initiator(st client.EmergencyState) string {
	if st.Group != client.EmergencyInProgress && st.Group != client.EmergencyCancelPending || st.By.Scheme == "" {
		return ""
	}

	return st.By.String()
}

// TS 24.379 clause 10.1.1.2.1.2
// TS 24.379 clause 10.1.1.2.1.6
// TS 24.379 clause 12.1.1.3
func (s *Session) emergencyEvent(e client.Event) {
	st := e.Emergency
	out := event{Type: "emergency", Emergency: st.Active(), Initiator: initiator(st), UserEmergency: st.Emergency}

	if e.Group.Scheme != "" {
		out.Group = e.Group.String()
	}

	if e.Response != nil {
		out.Status = e.Response.StatusCode
	}

	if e.Call != nil {
		s.mu.Lock()
		if r, ok := s.byCall[e.Call]; ok {
			out.Call = r.id
			r.state.Emergency = st.Active()
		}
		s.mu.Unlock()
	}

	s.events.emit(out)
}

func (s *Session) clientEvent(e client.Event) {
	if e.Kind == client.EventEmergency {
		s.emergencyEvent(e)
		return
	}

	if e.Call == nil {
		return
	}

	c := s.callOf(e.Call)
	out := event{Call: c.id}

	switch e.Kind {
	case client.EventIncoming:
		em := e.Call.EmergencyState()
		out.Type, out.Kind = "call", "incoming"
		out.Group, out.Caller, out.Manual = e.Call.Group().String(), e.Call.Caller().String(), e.Call.Manual()
		out.Emergency, out.Initiator = em.Active(), initiator(em)

		s.update(c, func(st *callState) {
			st.State, st.Group, st.Caller, st.Emergency = "incoming", out.Group, out.Caller, out.Emergency
		})
	case client.EventEstablished:
		em := e.Call.EmergencyState()
		out.Type, out.Kind = "call", "established"
		out.Emergency, out.Initiator = em.Active(), initiator(em)

		s.update(c, func(st *callState) { st.State, st.Emergency = "established", out.Emergency })
	case client.EventFailed:
		if s.retry(c, e.Response) {
			return
		}

		out.Type, out.Kind, out.Cause = "call", "ended", "rejected"

		if e.Response != nil {
			out.Status = e.Response.StatusCode
		} else {
			out.Cause = "error"
		}

		if e.Err != nil {
			out.Error = e.Err.Error()
		}

		defer s.forget(e.Call)
	case client.EventEnded:
		out.Type, out.Kind, out.Cause = "call", "ended", cause(e.End, e.Call.Incoming())

		if e.End.Response != nil {
			out.Status = e.End.Response.StatusCode
		}

		defer s.forget(e.Call)
	case client.EventFloor:
		out.Type, out.Notice, out.Party = "floor", notices[e.Floor.Kind], e.Floor.Party
		out.Emergency = e.Floor.Indicator&floorctl.IndicatorEmergency != 0

		if d := int(e.Floor.Duration / time.Second); d > 0 {
			out.Duration = &d
		}

		s.update(c, func(st *callState) {
			st.Floor = out.Notice

			switch e.Floor.Kind {
			case floor.NoticeTaken:
				st.Talker = e.Floor.Party
			case floor.NoticeGranted:
				st.Talker = s.set.MCPTTID
			case floor.NoticeIdle, floor.NoticeRevoked:
				st.Talker = ""
			}
		})
	case client.EventTransmit:
		on, mode := e.Transmitting, e.Mode
		out.Type, out.On = "transmit", &on

		if on {
			out.Mode = &mode
		}

		s.update(c, func(st *callState) { st.Transmitting = on })
	case client.EventModeRequest:
		mode := e.Mode
		out.Type, out.Mode = "mode", &mode
	case client.EventHeard:
		out.Type, out.Party = "heard", e.Party
	default:
		return
	}

	s.events.emit(out)
}
