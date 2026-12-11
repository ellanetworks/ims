package client

import (
	"context"
	"errors"

	"github.com/ellanetworks/ims/mcptt/floorctl"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/ua"
)

type GroupEmergency int

// TS 24.379 clause G.3
const (
	NoEmergency GroupEmergency = iota
	EmergencyInProgress
	EmergencyCancelPending
	EmergencyConfirmPending
)

func (g GroupEmergency) String() string {
	switch g {
	case EmergencyInProgress:
		return "in-progress"
	case EmergencyCancelPending:
		return "cancel-pending"
	case EmergencyConfirmPending:
		return "confirm-pending"
	}

	return "no-emergency"
}

type CallEmergency int

// TS 24.379 clause G.4
const (
	EmergencyCapable CallEmergency = iota
	EmergencyRequested
	EmergencyGranted
)

func (c CallEmergency) String() string {
	switch c {
	case EmergencyRequested:
		return "emergency-call-requested"
	case EmergencyGranted:
		return "emergency-call-granted"
	}

	return "emergency-gc-capable"
}

// TS 24.379 clause 4.6.1
type EmergencyState struct {
	Emergency bool
	Group     GroupEmergency
	Call      CallEmergency
	By        sip.URI
}

func (s EmergencyState) Active() bool { return s.Group != NoEmergency }

func (s EmergencyState) same(o EmergencyState) bool {
	return s.Emergency == o.Emergency && s.Group == o.Group && s.Call == o.Call && s.By.String() == o.By.String()
}

type groupEmergency struct {
	meg  GroupEmergency
	megc CallEmergency
	by   sip.URI
}

type CallOption func(*Call)

// TS 24.379 clause 6.2.8.1.1
func Emergency() CallOption {
	return func(call *Call) { call.requested = true }
}

// TS 24.379 clause 6.2.8.1.2
func ResourcePriority(rp sip.ResourcePriority) CallOption {
	return func(call *Call) { call.rp = &rp }
}

var ErrNoSession = errors.New("client: the call has no session")

// TS 24.379 clause 4.6.1
func (c *Client) Emergency() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.mes
}

// TS 24.379 clause 4.6.1
func (c *Client) EmergencyState(group sip.URI) EmergencyState {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.stateLocked(groupKey(group))
}

// TS 24.379 clause G.1
func (c *Client) ClearEmergency() {
	c.transition(sip.URI{}, nil, func(mes *bool, _ *groupEmergency) { *mes = false })
}

func (c *Client) stateLocked(k string) EmergencyState {
	g := c.em[k]

	return EmergencyState{Emergency: c.mes, Group: g.meg, Call: g.megc, By: g.by}
}

func (c *Client) transition(group sip.URI, res *sip.Response, f func(mes *bool, g *groupEmergency)) {
	k := groupKey(group)

	c.mu.Lock()
	before := c.stateLocked(k)
	g := c.em[k]
	f(&c.mes, &g)

	if g.meg == NoEmergency && g.megc == EmergencyCapable && g.by.Scheme == "" {
		delete(c.em, k)
	} else if k != "" {
		c.em[k] = g
	}

	after := c.stateLocked(k)
	call := c.groups[k]
	c.mu.Unlock()

	if call != nil && before.Active() != after.Active() {
		call.st.Post(func() { call.indicate(after.Active()) })
	}

	if before.same(after) && res == nil {
		return
	}

	e := Event{Kind: EventEmergency, Call: call, Group: group, Emergency: after, Response: res}

	c.st.Post(func() { c.emit(e) })
}

// TS 24.379 clause 6.2.8.1.1
func (call *Call) requestEmergency() bool {
	var set bool

	call.c.transition(call.group, nil, func(mes *bool, g *groupEmergency) {
		if !*mes {
			*mes, set = true, true
		}

		g.megc = EmergencyRequested

		if g.meg != EmergencyInProgress {
			g.meg = EmergencyConfirmPending
		}
	})

	return set
}

// TS 24.379 clause 6.2.8.1.4
func (call *Call) emergencyGranted(res *sip.Response) {
	call.c.transition(call.group, res, func(_ *bool, g *groupEmergency) {
		if g.megc == EmergencyRequested || g.megc == EmergencyGranted {
			g.meg, g.megc, g.by = EmergencyInProgress, EmergencyGranted, call.c.cfg.MCPTTID
		}
	})
}

// TS 24.379 clause 6.2.8.1.5
func (call *Call) emergencyRefused(res *sip.Response, setMES bool) {
	call.c.transition(call.group, res, func(mes *bool, g *groupEmergency) {
		if g.megc != EmergencyRequested && g.megc != EmergencyGranted {
			return
		}

		g.megc = EmergencyCapable

		if g.meg == EmergencyConfirmPending {
			g.meg = NoEmergency
		}

		if setMES {
			*mes = false
		}
	})
}

// TS 24.379 clause 6.2.8.1.17
func (call *Call) emergencyReleased() {
	call.c.transition(call.group, nil, func(_ *bool, g *groupEmergency) {
		switch g.megc {
		case EmergencyRequested:
			g.megc = EmergencyCapable

			if g.meg == EmergencyConfirmPending {
				g.meg = NoEmergency
			}
		case EmergencyGranted:
			g.megc = EmergencyCapable
		}
	})
}

// TS 24.379 clause 10.1.1.2.1.2
// TS 24.379 clause 10.1.1.2.1.6
// TS 24.379 clause 12.1.1.3
func (c *Client) noticed(group, by sip.URI, on bool) {
	c.transition(group, nil, func(_ *bool, g *groupEmergency) {
		g.by = by

		if on {
			g.meg = EmergencyInProgress
			return
		}

		g.meg = NoEmergency

		if g.megc == EmergencyGranted {
			g.megc = EmergencyCapable
		}
	})
}

// TS 24.380 clause 6.2.4.3.5
func (call *Call) indicate(on bool) {
	if call.part != nil {
		call.part.SetIndicator(indicator(on))
	}
}

// TS 24.380 clause 8.2.3.15
func indicator(on bool) floorctl.Indicator {
	if on {
		return floorctl.IndicatorEmergency
	}

	return 0
}

func (call *Call) EmergencyState() EmergencyState { return call.c.EmergencyState(call.group) }

// TS 24.379 clause 10.1.1.2.1.3
// TS 24.379 clause 10.1.1.2.1.4
func (call *Call) SetEmergency(ctx context.Context, on bool, done func(*sip.Response, error), opts ...CallOption) {
	var o Call
	for _, f := range opts {
		f(&o)
	}

	call.st.Post(func() {
		if err := call.setEmergency(ctx, on, o.rp, done); err != nil && done != nil {
			done(nil, err)
		}
	})
}

func (call *Call) setEmergency(ctx context.Context, on bool, rp *sip.ResourcePriority, done func(*sip.Response, error)) error {
	if call.sess == nil || call.ended {
		return ErrNoSession
	}

	local, _, ok := call.sess.Negotiated()
	if !ok {
		return ErrNoSession
	}

	p := &mcpttinfo.Params{EmergencyInd: mcpttinfo.Bool(on)}

	var answered func(*sip.Response, error)

	if on {
		p.AlertInd = mcpttinfo.Bool(false)
		answered = call.upgrading()
	} else {
		p.SessionType = mcpttinfo.SessionPrearranged
		p.RequestURI = mcpttinfo.URI(call.group.String())
		answered = call.cancelling()
	}

	info, err := mcpttinfo.Encode(mcpttinfo.Info{Params: p})
	if err != nil {
		answered(nil, err)
		return err
	}

	c := ua.Change{
		Header: sip.Header{{Name: "Contact", Value: call.c.contact().String()}},
		Bodies: []sip.BodyPart{ua.SDP(local), sip.NewBodyPart(mcpttinfo.ContentType, info)},
	}

	if rp != nil {
		c.Header.Add("Resource-Priority", rp.String())
	}

	build := func() (ua.Change, error) { return c, nil }

	err = call.sess.Modify(ctx, ua.Modification{Method: "INVITE", Build: build}, func(res *sip.Response, err error) {
		answered(res, err)

		if done != nil {
			done(res, err)
		}
	})
	if err != nil {
		answered(nil, err)
	}

	return err
}

// TS 24.379 clause 10.1.1.2.1.3
// TS 24.379 clause 6.2.8.1.1
func (call *Call) upgrading() func(*sip.Response, error) {
	set := call.requestEmergency()

	return func(res *sip.Response, err error) {
		if err == nil && res != nil && res.StatusCode < 300 {
			call.emergencyGranted(res)
			return
		}

		call.emergencyRefused(res, set)
	}
}

// TS 24.379 clause 10.1.1.2.1.4
// TS 24.379 clause 6.2.8.1.3
// TS 24.379 clause 6.2.8.1.14
func (call *Call) cancelling() func(*sip.Response, error) {
	call.c.transition(call.group, nil, func(mes *bool, g *groupEmergency) {
		if g.megc == EmergencyGranted {
			*mes = false
		}

		g.meg = EmergencyCancelPending
	})

	return func(res *sip.Response, err error) {
		call.c.transition(call.group, res, func(_ *bool, g *groupEmergency) {
			if err == nil && res != nil && res.StatusCode < 300 {
				g.meg, g.megc, g.by = NoEmergency, EmergencyCapable, call.c.cfg.MCPTTID
				return
			}

			g.meg = EmergencyInProgress
		})
	}
}

// TS 24.379 clause 10.1.1.2.1.1
// TS 24.379 clause 6.2.8.1.1
// TS 24.379 clause 6.2.8.1.2
func (call *Call) emergencyParams(p *mcpttinfo.Params, req *sip.Request) {
	if call.requested {
		p.EmergencyInd, p.AlertInd = mcpttinfo.Bool(true), mcpttinfo.Bool(false)
	}

	if call.rp != nil {
		req.Header.Set("Resource-Priority", call.rp.String())
	}
}

// TS 24.379 clause 10.1.1.2.1.6
func (call *Call) reinvited(r *ua.Request, p *mcpttinfo.Params) {
	if p != nil && p.EmergencyInd != nil {
		if on, ok := p.EmergencyInd.Bool(); ok {
			call.c.noticed(call.group, contentURI(p.CallingUserID), on)
		}
	}

	if !r.Refresh() {
		_ = r.RespondDefault()
		return
	}

	_ = r.AnswerUnchanged(ua.Change{Header: sip.Header{{Name: "Contact", Value: call.c.contact().String()}}})
}

// TS 24.379 clause 10.1.1.2.1.6
// TS 24.379 clause 6.2.8.1.13
func (call *Call) inDialog(_ context.Context, _ *ua.Session, r *ua.Request) {
	req := r.Message()
	p := infoParams(req)

	if p != nil {
		call.c.emit(Event{Kind: EventInfo, Call: call, Method: req.Method, Info: p})
	}

	switch req.Method {
	case "INVITE":
		call.reinvited(r, p)
	case "INFO":
		_ = r.Respond(ua.Reply{Code: 200})
	default:
		_ = r.RespondDefault()
	}
}

// TS 24.379 clause 12.1.1.3
func (c *Client) OnRequest(r *ua.Request) {
	req := r.Message()
	if req.Method != "MESSAGE" {
		_ = r.Reject(405)
		return
	}

	p := infoParams(req)
	if p == nil {
		_ = r.Reject(415)
		return
	}

	_ = r.Respond(ua.Reply{Code: 200})

	c.emit(Event{Kind: EventInfo, Method: req.Method, Info: p})

	if p.EmergencyInd == nil {
		return
	}

	if on, ok := p.EmergencyInd.Bool(); ok {
		c.noticed(contentURI(p.CallingGroupID), contentURI(p.CallingUserID), on)
	}
}

func infoParams(req *sip.Request) *mcpttinfo.Params {
	part, ok, err := req.Content().Find(mcpttinfo.ContentType)
	if !ok || err != nil {
		return nil
	}

	info, err := mcpttinfo.Decode(part.Body)
	if err != nil {
		return nil
	}

	return info.Params
}
