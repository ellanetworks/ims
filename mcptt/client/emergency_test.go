package client_test

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/ellanetworks/ims/mcptt/client"
	"github.com/ellanetworks/ims/mcptt/floorctl"
	"github.com/ellanetworks/ims/mcptt/rtp"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/ua"
)

func infoOf(t *testing.T, m sip.Message) *mcpttinfo.Params {
	t.Helper()

	part, ok, err := m.Env().Content().Find(mcpttinfo.ContentType)
	if !ok || err != nil {
		t.Fatalf("no mcptt-info in %s", m)
	}

	info, err := mcpttinfo.Decode(part.Body)
	if err != nil || info.Params == nil {
		t.Fatalf("mcptt-info %v", err)
	}

	return info.Params
}

func indicated(c *mcpttinfo.Content) string {
	if c == nil {
		return "absent"
	}

	if v, ok := c.Bool(); ok && v {
		return "true"
	}

	return "false"
}

func emergencyEvents(es []client.Event) []client.Event {
	var out []client.Event

	for _, e := range es {
		if e.Kind == client.EventEmergency {
			out = append(out, e)
		}
	}

	return out
}

func floorRequests(e *env, from netip.Addr) *[]floorctl.Indicator {
	var got []floorctl.Indicator

	e.m.Lose(func(src, _ netip.AddrPort, b []byte) bool {
		if src.Addr() != from {
			return false
		}

		ps, _ := rtp.ParseRTCP(b)
		for _, p := range ps {
			app, ok := p.(*rtp.App)
			if !ok || app.Name != floorctl.Name {
				continue
			}

			if msg, err := floorctl.Decode(app); err == nil && msg.Type == floorctl.Request {
				var i floorctl.Indicator
				if msg.Indicator != nil {
					i = *msg.Indicator
				}

				got = append(got, i)
			}
		}

		return false
	})

	return &got
}

// TS 24.379 clause 6.2.8.1.1
// TS 24.379 clause 6.2.8.1.2
// TS 24.379 clause 6.2.8.1.4
// TS 24.379 clause 10.1.1.2.1.2
// TS 24.380 clause 6.2.4.3.5
func TestEmergencyGroupCall(t *testing.T) {
	e := newEnv(t)
	b := e.user("bob", 2, netip.AddrPort{}, nil)
	s := e.standIn(b)
	s.memberParams = func(p *mcpttinfo.Params) { p.EmergencyInd, p.AlertInd = mcpttinfo.Bool(true), mcpttinfo.Bool(false) }
	a := e.user("alice", 1, s.addr, nil)
	requests := floorRequests(e, netip.AddrFrom4([4]byte{192, 0, 2, 1}))

	ca, err := a.Call(context.Background(), mustURI(t, fire), client.Emergency())
	if err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	p := infoOf(t, s.inviteReq)
	if indicated(p.EmergencyInd) != "true" || indicated(p.AlertInd) != "false" || s.inviteReq.Header.Has("Resource-Priority") {
		t.Errorf("INVITE emergency-ind %s, alert-ind %s, Resource-Priority %q",
			indicated(p.EmergencyInd), indicated(p.AlertInd), s.inviteReq.Header.Get("Resource-Priority"))
	}

	want := client.EmergencyState{Emergency: true, Group: client.EmergencyInProgress, Call: client.EmergencyGranted, By: mustURI(t, a.id)}
	if got := a.EmergencyState(mustURI(t, fire)); got.Emergency != want.Emergency || got.Group != want.Group || got.Call != want.Call || got.By.String() != a.id {
		t.Errorf("alice's state %+v", got)
	}

	if es := emergencyEvents(a.events.take()); len(es) == 0 || es[len(es)-1].Emergency.Group != client.EmergencyInProgress {
		t.Errorf("alice's emergency events %+v", es)
	}

	var incoming *client.Call

	for _, ev := range b.events.take() {
		if ev.Kind == client.EventIncoming {
			incoming = ev.Call
		}
	}

	if incoming == nil {
		t.Fatal("bob not invited")
	}

	if st := incoming.EmergencyState(); !st.Active() || st.Emergency || st.By.String() != a.id {
		t.Errorf("bob's state %+v", st)
	}

	ca.PressPTT()
	e.n.Quiesce()

	if len(*requests) == 0 || (*requests)[0]&floorctl.IndicatorEmergency == 0 {
		t.Errorf("Floor Request indicators %v", *requests)
	}

	ca.ReleasePTT()
	e.n.Advance(time.Second)

	var r result

	ca.SetEmergency(context.Background(), false, r.done)
	e.n.Quiesce()

	if r.code(t) != 200 || len(s.reinvites) != 1 {
		t.Fatalf("cancel %d, %d re-INVITEs", r.code(t), len(s.reinvites))
	}

	req := s.reinvites[0]
	p = infoOf(t, req)

	if indicated(p.EmergencyInd) != "false" || p.SessionType != mcpttinfo.SessionPrearranged || req.Header.Has("Resource-Priority") {
		t.Errorf("cancel emergency-ind %s, session-type %q, Resource-Priority %q", indicated(p.EmergencyInd), p.SessionType, req.Header.Get("Resource-Priority"))
	}

	if u, _ := p.RequestURI.URI(); u != fire {
		t.Errorf("cancel mcptt-request-uri %q", u)
	}

	if got := a.EmergencyState(mustURI(t, fire)); got.Emergency || got.Group != client.NoEmergency || got.Call != client.EmergencyCapable {
		t.Errorf("alice's state after the cancel %+v", got)
	}
}

// TS 24.379 clause 6.2.8.1.5
func TestEmergencyCallRefused(t *testing.T) {
	e := newEnv(t)
	s := e.standIn()
	s.refuse = &ua.Reply{Code: 403, Bodies: []sip.BodyPart{infoBody(t, &mcpttinfo.Params{
		EmergencyInd: mcpttinfo.Bool(false), AlertInd: mcpttinfo.Bool(false),
	})}}
	a := e.user("alice", 1, s.addr, nil)

	if _, err := a.Call(context.Background(), mustURI(t, fire), client.Emergency()); err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	if got := a.EmergencyState(mustURI(t, fire)); got.Emergency || got.Active() || got.Call != client.EmergencyCapable || a.Emergency() {
		t.Errorf("state after the refusal %+v", got)
	}

	es := emergencyEvents(a.events.take())
	if len(es) == 0 || es[len(es)-1].Response == nil || es[len(es)-1].Response.StatusCode != 403 {
		t.Fatalf("emergency events %+v", es)
	}
}

// TS 24.379 clause 10.1.1.2.1.3
// TS 24.379 clause 10.1.1.2.1.4
// TS 24.379 clause 6.2.8.1.5
func TestEmergencyUpgradeRefused(t *testing.T) {
	e := newEnv(t)
	b := e.user("bob", 2, netip.AddrPort{}, nil)
	s := e.standIn(b)
	a := e.user("alice", 1, s.addr, nil)

	ca, _ := call(t, e, a, b)
	a.events.take()

	s.reinviteReply = &ua.Reply{Code: 403, Bodies: []sip.BodyPart{infoBody(t, &mcpttinfo.Params{
		EmergencyInd: mcpttinfo.Bool(false), AlertInd: mcpttinfo.Bool(false),
	})}}

	var r result

	ca.SetEmergency(context.Background(), true, r.done)
	e.n.Quiesce()

	if r.code(t) != 403 || len(s.reinvites) != 1 {
		t.Fatalf("upgrade %d, %d re-INVITEs", r.code(t), len(s.reinvites))
	}

	if p := infoOf(t, s.reinvites[0]); indicated(p.EmergencyInd) != "true" || indicated(p.AlertInd) != "false" {
		t.Errorf("upgrade emergency-ind %s, alert-ind %s", indicated(p.EmergencyInd), indicated(p.AlertInd))
	}

	if got := ca.EmergencyState(); got.Emergency || got.Active() || got.Call != client.EmergencyCapable {
		t.Errorf("state after the refusal %+v", got)
	}

	s.reinviteReply = nil
	r = result{}

	ca.SetEmergency(context.Background(), true, r.done)
	e.n.Quiesce()

	if got := ca.EmergencyState(); r.code(t) != 200 || !got.Emergency || got.Group != client.EmergencyInProgress || got.Call != client.EmergencyGranted {
		t.Errorf("state after the upgrade %+v", got)
	}

	s.reinviteReply = &ua.Reply{Code: 403, Bodies: []sip.BodyPart{infoBody(t, &mcpttinfo.Params{EmergencyInd: mcpttinfo.Bool(true)})}}
	r = result{}

	ca.SetEmergency(context.Background(), false, r.done)
	e.n.Quiesce()

	if got := ca.EmergencyState(); r.code(t) != 403 || got.Emergency || got.Group != client.EmergencyInProgress {
		t.Errorf("state after the refused cancel %+v", got)
	}
}

// TS 24.379 clause 10.1.1.2.1.6
// TS 24.379 clause 6.2.8.1.17
func TestEmergencyReinviteFromServer(t *testing.T) {
	e := newEnv(t)
	b := e.user("bob", 2, netip.AddrPort{}, nil)
	s := e.standIn(b)
	a := e.user("alice", 1, s.addr, nil)

	_, cb := call(t, e, a, b)
	requests := floorRequests(e, netip.AddrFrom4([4]byte{192, 0, 2, 2}))

	b.events.take()

	reinvite := func(on bool) *sip.Response {
		t.Helper()

		ss := s.sessions[0]
		local, _, _ := ss.Negotiated()
		p := &mcpttinfo.Params{EmergencyInd: mcpttinfo.Bool(on), CallingUserID: mcpttinfo.URI(a.id)}

		var r result
		if err := ss.Reinvite(context.Background(), ua.Change{
			Header: sip.Header{{Name: "Resource-Priority", Value: "mcpttp.15"}},
			Bodies: []sip.BodyPart{ua.SDP(local), infoBody(t, p)},
		}, r.done); err != nil {
			t.Fatal(err)
		}

		e.n.Quiesce()

		if r.code(t) != 200 {
			t.Fatalf("re-INVITE %d", r.code(t))
		}

		return r.res
	}

	res := reinvite(true)
	checkContact(t, res)

	if st := cb.EmergencyState(); st.Group != client.EmergencyInProgress || st.By.String() != a.id || st.Emergency {
		t.Errorf("bob's state after the upgrade %+v", st)
	}

	es := emergencyEvents(b.events.take())
	if len(es) != 1 || es[0].Group.String() != fire || es[0].Call != cb {
		t.Fatalf("bob's emergency events %+v", es)
	}

	cb.PressPTT()
	e.n.Quiesce()

	if len(*requests) == 0 || (*requests)[0]&floorctl.IndicatorEmergency == 0 {
		t.Errorf("Floor Request indicators %v", *requests)
	}

	cb.ReleasePTT()
	e.n.Advance(time.Second)

	reinvite(false)

	if st := cb.EmergencyState(); st.Active() {
		t.Errorf("bob's state after the cancel %+v", st)
	}

	*requests = nil

	cb.PressPTT()
	e.n.Quiesce()

	if len(*requests) == 0 || (*requests)[0]&floorctl.IndicatorEmergency != 0 {
		t.Errorf("Floor Request indicators after the cancel %v", *requests)
	}
}

// TS 24.379 clause 12.1.1.3
func TestEmergencyNotification(t *testing.T) {
	e := newEnv(t)
	b := e.user("bob", 2, netip.AddrPort{}, nil)
	server := e.agent(e.n.Addr(), b.addr, nil)

	notify := func(p *mcpttinfo.Params) int {
		t.Helper()

		req := sip.NewRequest("MESSAGE", mustURI(t, b.id))
		req.Header.Set("To", "<"+b.id+">")
		req.Header.Set("From", "<sip:mcptt-controlling@mcptt.example.com>")
		req.SetBodies(infoBody(t, p))

		var r result
		if err := server.Request(context.Background(), req, r.done); err != nil {
			t.Fatal(err)
		}

		e.n.Quiesce()

		return r.code(t)
	}

	on := &mcpttinfo.Params{CallingGroupID: mcpttinfo.URI(fire), CallingUserID: mcpttinfo.URI("sip:alice@mcptt.example.com"), EmergencyInd: mcpttinfo.Bool(true)}
	if code := notify(on); code != 200 {
		t.Fatalf("MESSAGE %d", code)
	}

	st := b.EmergencyState(mustURI(t, fire))
	if st.Group != client.EmergencyInProgress || st.By.String() != "sip:alice@mcptt.example.com" {
		t.Errorf("state after the notification %+v", st)
	}

	es := b.events.take()
	if len(emergencyEvents(es)) != 1 || len(es) != 2 {
		t.Errorf("events %v", kinds(es))
	}

	off := &mcpttinfo.Params{CallingGroupID: mcpttinfo.URI(fire), CallingUserID: mcpttinfo.URI("sip:carol@mcptt.example.com"), EmergencyInd: mcpttinfo.Bool(false)}
	notify(off)

	if st := b.EmergencyState(mustURI(t, fire)); st.Active() || st.By.String() != "sip:carol@mcptt.example.com" {
		t.Errorf("state after the cancellation %+v", st)
	}
}

// TS 24.379 clause G.1
func TestClearEmergency(t *testing.T) {
	e := newEnv(t)
	b := e.user("bob", 2, netip.AddrPort{}, nil)
	s := e.standIn(b)
	a := e.user("alice", 1, s.addr, nil)

	ca, err := a.Call(context.Background(), mustURI(t, fire), client.Emergency())
	if err != nil {
		t.Fatal(err)
	}

	e.n.Quiesce()

	ca.Leave(context.Background())
	e.n.Quiesce()

	if st := a.EmergencyState(mustURI(t, fire)); !st.Emergency || st.Group != client.EmergencyInProgress || st.Call != client.EmergencyCapable {
		t.Errorf("state after the release %+v", st)
	}

	a.events.take()
	a.ClearEmergency()
	e.n.Quiesce()

	if a.Emergency() || len(emergencyEvents(a.events.take())) != 1 {
		t.Error("emergency state not cleared")
	}
}

func infoBody(t *testing.T, p *mcpttinfo.Params) sip.BodyPart {
	t.Helper()

	b, err := mcpttinfo.Encode(mcpttinfo.Info{Params: p})
	if err != nil {
		t.Fatal(err)
	}

	return sip.NewBodyPart(mcpttinfo.ContentType, b)
}

func checkContact(t *testing.T, res *sip.Response) {
	t.Helper()

	cs, err := res.Header.Contacts()
	if err != nil || len(cs) != 1 {
		t.Fatalf("Contact %v", res.Header.Values("Contact"))
	}

	if fs, _ := cs[0].Features(); !fs.Has("g.3gpp.mcptt") || len(fs.Tokens("g.3gpp.icsi-ref")) != 1 {
		t.Errorf("Contact features %v", fs)
	}
}
