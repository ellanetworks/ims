package controlling

import (
	"context"
	"log/slog"

	"github.com/ellanetworks/ims/mcptt/controlchannel"
	"github.com/ellanetworks/ims/mcptt/identity"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/sdp"
	"github.com/ellanetworks/ims/sip/ua"
)

func (s *session) inDialog(ctx context.Context, m *member, r *ua.Request) {
	if r.Message().Method != "INVITE" || s.released || m.state != joined {
		_ = r.RespondDefault()
		return
	}

	s.reinvited(ctx, m, r)
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.379 clause 6.3.3.1.18
func (s *session) received(ctx context.Context, m *member, msg sip.Message) {
	req, ok := msg.(*sip.Request)
	if !ok || req.Method != "ACK" || m.pendingInfo == nil {
		return
	}

	p := m.pendingInfo
	m.pendingInfo = nil
	s.sendInfo(ctx, m, p)
}

// TS 24.379 clause 10.1.1.4.2
func (s *session) joinedInEmergency(ctx context.Context, m *member) {
	e := &s.grp.em
	gid := s.g.ID()

	if !e.on {
		s.c.setEmergency(ctx, gid, s.grp, m.id)
		s.upgraded(ctx)
		s.reinviteAll(ctx, m, m.id)

		return
	}

	if e.cache(m.id) {
		s.c.savePriority(ctx, gid, e)
	}

	s.notifyOthers(ctx, m.id)
}

// TS 24.379 clause 10.1.1.4.7
func (s *session) reinvited(ctx context.Context, m *member, r *ua.Request) {
	req := r.Message()
	snap := s.c.cfg.Source.Current()
	host := snap.ControllingPSI().Host
	e := &s.grp.em

	info, _ := infoOf(req)
	in := indicatorsOf(info.Params)
	claims := claimsEmergency(req)

	if in.emergency == nil && in.alert == nil && in.peril == nil && !claims {
		_ = r.RespondDefault()
		return
	}

	refuse := func(rp ua.Reply, reason string) {
		s.logMember(ctx, slog.LevelInfo, "priority re-INVITE refused", m, slog.Int("code", rp.Code), slog.String("reason", reason))
		_ = r.Respond(rp)
	}

	refuseWith := func(body sip.BodyPart, reason string) {
		refuse(ua.Reply{Code: 403, Bodies: []sip.BodyPart{body}}, reason)
	}

	switch {
	case !valid(info.Params):
		refuse(ua.Reply{Code: 403, Header: sip.Header{identity.Warning(host, identity.WarnInvalidCombination)}}, identity.WarnInvalidCombination)
		return
	case is(in.emergency, true) && !authorisedEmergency(snap, s.g, m.id):
		refuseWith(emergencyRefusal(), "emergency call not authorised")
		return
	case is(in.peril, true):
		refuseWith(perilRefusal(), "imminent peril call not authorised")
		return
	case claims && in.emergency == nil && !e.on:
		refuse(ua.Reply{Code: 403}, "emergency Resource-Priority without an emergency call")
		return
	case is(in.emergency, false) && !authorisedCancel(snap, m.id):
		refuseWith(cancelRefusal(), "emergency cancellation not authorised")
		return
	case is(in.emergency, false) && e.on && s.emergencyTalker(m):
		refuseWith(cancelRefusal(), "another user in emergency is talking")
		return
	}

	sess := m.leg.Session()
	if sess == nil {
		_ = r.Reject(481)
		return
	}

	local, _, ok := sess.Negotiated()
	if !ok {
		_ = r.Reject(500)
		return
	}

	gid := s.g.ID()

	switch {
	case is(in.emergency, true) && e.on:
		if e.cache(m.id) {
			s.c.savePriority(ctx, gid, e)
			s.notifyOthers(ctx, m.id)
		}

		s.preempting(m, r)
	case is(in.emergency, true):
		s.c.setEmergency(ctx, gid, s.grp, m.id)
		s.upgraded(ctx)
		s.reinviteAll(ctx, m, m.id)
		s.notifyAffiliated(ctx, true, m, m.id)
		s.preempting(m, r)
	case is(in.emergency, false) && e.on:
		s.c.clearEmergency(ctx, gid, s.grp, "cancelled", m.id)
		s.downgraded(ctx)
		s.reinviteAll(ctx, m, m.id)
		s.notifyAffiliated(ctx, false, nil, m.id)
	}

	header := sip.Header{{Name: "Supported", Value: "norefersub"}, {Name: "Supported", Value: "tdialog"}}
	if in.emergency != nil {
		header = append(header, resourcePriority(e.on))
	}

	if p := infoAfter(in); p != nil {
		header = append(header, identity.Warning(host, identity.WarnInfoPending))
		m.pendingInfo = p
	}

	if err := r.Respond(ua.Reply{Code: 200, Header: header, Bodies: []sip.BodyPart{ua.SDP(local)}}); err != nil {
		m.pendingInfo = nil
		s.logMember(ctx, slog.LevelWarn, "priority re-INVITE not answered", m, slog.Any("error", err))
	}
}

// TS 24.379 clause 10.1.1.4.7
func (s *session) emergencyTalker(m *member) bool {
	fm, _ := s.fs.Talker()
	if fm == nil {
		return false
	}

	t := s.floors[fm]

	return t != nil && t != m && s.grp.em.initiator(t.id)
}

// TS 24.380 clause 6.3.4.4.12
func (s *session) preempting(m *member, r *ua.Request) {
	if m.fm == nil {
		return
	}

	m.fm.SetPreEmptive(true)

	if implicitRequested(r.Message()) {
		m.fm.ImplicitRequest()
	}
}

// TS 24.380 clause 14.3.5
func implicitRequested(req *sip.Request) bool {
	offer, err := sdp.Parse(sessionSDP(req))
	if err != nil {
		return false
	}

	for _, md := range offer.Media {
		if p, err := controlchannel.MediaParams(md); err == nil && p.ImplicitRequest {
			return true
		}
	}

	return false
}
