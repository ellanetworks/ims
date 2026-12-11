package controlling

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/ellanetworks/ims/internal/mcptt/participating"
	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/mcptt/identity"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/ua"
	"go.opentelemetry.io/otel/trace"
)

// TS 24.379 annex G.2
type Priority struct {
	By      []sip.URI
	Started time.Time
	Until   time.Time
}

// TS 24.379 annex G.2
type Priorities interface {
	Priority(ctx context.Context, group sip.URI) (Priority, bool, error)
	SavePriority(ctx context.Context, group sip.URI, p Priority, on bool) error
}

// TS 24.379 annex G.2
type emergency struct {
	on      bool
	by      []sip.URI
	started time.Time
	until   time.Time
	tng2    *ua.Timer
}

const priorityTimeout = 2 * time.Second

func (e *emergency) initiator(id sip.URI) bool {
	k := settings.Key(id)
	return slices.ContainsFunc(e.by, func(u sip.URI) bool { return settings.Key(u) == k })
}

func (e *emergency) cache(id sip.URI) bool {
	if e.initiator(id) {
		return false
	}

	e.by = append(e.by, id)

	return true
}

func (e *emergency) stopTNG2() {
	if e.tng2 != nil {
		e.tng2.Stop()
		e.tng2 = nil
	}
}

// TS 24.379 annex G.2
func (c *Controlling) loadPriority(ctx context.Context, gid sip.URI, grp *group) {
	p := c.cfg.Priorities
	if p == nil || grp.sess != nil {
		return
	}

	lctx, cancel := context.WithTimeout(ctx, priorityTimeout)
	defer cancel()

	got, ok, err := p.Priority(lctx, gid)
	if err != nil {
		c.cfg.Logger.WarnContext(ctx, "group emergency state not read", slog.String("group", gid.String()), slog.Any("error", err))
		return
	}

	e := &grp.em
	now := c.now()

	if !ok || !now.Before(got.Until) {
		if e.on {
			e.stopTNG2()
			*e = emergency{}
		}

		return
	}

	if e.on && e.until.Equal(got.Until) {
		return
	}

	e.stopTNG2()
	*e = emergency{on: true, by: got.By, started: got.Started, until: got.Until}
	e.tng2 = grp.st.AfterFunc(got.Until.Sub(now), func() { c.expireTNG2(gid, grp) })
}

func (c *Controlling) savePriority(ctx context.Context, gid sip.URI, e *emergency) {
	p := c.cfg.Priorities
	if p == nil {
		return
	}

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), priorityTimeout)
	defer cancel()

	if err := p.SavePriority(sctx, gid, Priority{By: slices.Clone(e.by), Started: e.started, Until: e.until}, e.on); err != nil {
		c.cfg.Logger.WarnContext(ctx, "group emergency state not shared", slog.String("group", gid.String()), slog.Any("error", err))
	}
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.379 clause 6.3.3.5.2
func (c *Controlling) setEmergency(ctx context.Context, gid sip.URI, grp *group, by sip.URI) {
	e := &grp.em
	limit := c.cfg.Source.Current().EmergencyGroupTimeLimit()
	now := c.now()

	*e = emergency{on: true, by: []sip.URI{by}, started: now, until: now.Add(limit)}
	e.tng2 = grp.st.AfterFunc(limit, func() { c.expireTNG2(gid, grp) })

	c.cfg.Logger.InfoContext(ctx, "group emergency started", slog.String("group", gid.String()), slog.String("by", by.String()),
		slog.Duration("time_limit", limit))
	c.cfg.Metrics.count(changeStarted)
	c.savePriority(ctx, gid, e)
}

// TS 24.379 clause 10.1.1.4.7
// TS 24.379 clause 6.3.3.1.16
func (c *Controlling) clearEmergency(ctx context.Context, gid sip.URI, grp *group, cause string, by sip.URI) {
	e := &grp.em
	e.stopTNG2()
	*e = emergency{}

	attrs := []any{slog.String("group", gid.String()), slog.String("cause", cause)}
	if by.Scheme != "" {
		attrs = append(attrs, slog.String("by", by.String()))
	}

	c.cfg.Logger.InfoContext(ctx, "group emergency ended", attrs...)

	change := changeExpired
	if cause == "cancelled" {
		change = changeCancelled
	}

	c.cfg.Metrics.count(change)
	c.savePriority(ctx, gid, e)
}

// TS 24.379 clause 6.3.3.1.16
func (c *Controlling) expireTNG2(gid sip.URI, grp *group) {
	if !grp.em.on {
		return
	}

	ctx, span := c.detached.Start(c.cfg.Agent.Layer().Lifetime(), "group emergency time limit", grp.cause)
	defer span.End()

	grp.em.tng2 = nil
	c.clearEmergency(ctx, gid, grp, "time limit", sip.URI{})

	if s := grp.sess; s != nil && !s.released {
		s.downgraded(ctx)
		s.reinviteAll(ctx, nil, sip.URI{})
		s.notifyAffiliated(ctx, false, nil, sip.URI{})

		return
	}

	c.notifyGroup(ctx, gid, false, sip.URI{}, func(sip.URI) bool { return false })
}

type indicators struct {
	emergency, alert, peril *bool
}

func indicatorsOf(p *mcpttinfo.Params) indicators {
	get := func(c *mcpttinfo.Content) *bool {
		if c == nil {
			return nil
		}

		v, ok := c.Bool()
		if !ok {
			return nil
		}

		return &v
	}

	return indicators{emergency: get(p.EmergencyInd), alert: get(p.AlertInd), peril: get(p.ImminentPerilInd)}
}

func present(p *mcpttinfo.Params) (emergency, alert, peril bool) {
	return p.EmergencyInd != nil, p.AlertInd != nil, p.ImminentPerilInd != nil
}

func is(b *bool, v bool) bool { return b != nil && *b == v }

// TS 24.379 clause 6.3.3.1.17
func valid(p *mcpttinfo.Params) bool {
	e, a, ip := present(p)
	in := indicatorsOf(p)

	switch {
	case !e && !ip:
		return true
	case ip:
		return !e && !a
	case in.emergency == nil:
		return false
	case *in.emergency:
		return a
	default:
		return true
	}
}

// TS 24.379 clause 6.3.3.1.13.2
func authorisedEmergency(snap *settings.Snapshot, g *settings.Group, caller sip.URI) bool {
	u := snap.User(caller)
	return u != nil && u.AllowEmergencyGroupCall && g.AllowEmergencyCall
}

// TS 24.379 clause 6.3.3.1.13.4
func authorisedCancel(snap *settings.Snapshot, caller sip.URI) bool {
	u := snap.User(caller)
	return u != nil && u.AllowCancelGroupEmergency
}

// TS 24.379 clause 6.3.3.1.14
func emergencyRefusal() sip.BodyPart {
	return infoPart(&mcpttinfo.Params{EmergencyInd: mcpttinfo.Bool(false), AlertInd: mcpttinfo.Bool(false)})
}

// TS 24.379 clause 10.1.1.4.2
func perilRefusal() sip.BodyPart {
	return infoPart(&mcpttinfo.Params{ImminentPerilInd: mcpttinfo.Bool(false)})
}

// TS 24.379 clause 10.1.1.4.7
func cancelRefusal() sip.BodyPart {
	return infoPart(&mcpttinfo.Params{EmergencyInd: mcpttinfo.Bool(true)})
}

func infoPart(p *mcpttinfo.Params) sip.BodyPart {
	b, _ := mcpttinfo.Encode(mcpttinfo.Info{Params: p})
	return sip.NewBodyPart(mcpttinfo.ContentType, b)
}

// TS 24.379 clause 10.1.1.4.2
func claimsEmergency(req *sip.Request) bool {
	rs, err := req.Header.ResourcePriorities()
	if err != nil {
		return false
	}

	return slices.ContainsFunc(rs, settings.EmergencyResourcePriority.Equal)
}

// TS 24.379 clause 6.3.3.1.19
func resourcePriority(on bool) sip.Field {
	r := settings.NormalResourcePriority
	if on {
		r = settings.EmergencyResourcePriority
	}

	return sip.Field{Name: "Resource-Priority", Value: r.String()}
}

func (s *session) upgraded(ctx context.Context) {
	s.prioritised()
	s.log.InfoContext(ctx, "group call upgraded to an emergency call")
}

// TS 24.379 clause 6.3.3.5.2
// TS 24.380 clause 4.1.1.4
func (s *session) prioritised() {
	s.fs.SetEmergency(true)

	for _, m := range s.members {
		if m.fm != nil && s.grp.em.initiator(m.id) {
			m.fm.SetPreEmptive(true)
		}
	}

	if s.tng3 != nil {
		s.tng3.Stop()
		s.tng3 = nil
	}

	s.ends = s.grp.em.until
}

// TS 24.379 clause 6.3.3.5.2
func (s *session) downgraded(ctx context.Context) {
	s.fs.SetEmergency(false)

	for _, m := range s.members {
		if m.fm != nil {
			m.fm.SetPreEmptive(false)
		}
	}

	s.startTNG3()
	s.log.InfoContext(ctx, "group call back to a normal call")
}

// TS 24.379 clause 6.3.3.1.6
// TS 24.379 clause 6.3.3.1.10
func (s *session) reinviteAll(ctx context.Context, except *member, by sip.URI) {
	on := s.grp.em.on

	p := &mcpttinfo.Params{EmergencyInd: mcpttinfo.Bool(on)}
	if on {
		p.AlertInd = mcpttinfo.Bool(false)
	}

	if by.Scheme != "" {
		p.CallingUserID = mcpttinfo.URI(by.String())
	}

	for _, m := range s.members {
		if m == except || m.state != joined || m.leg == nil {
			continue
		}

		s.reinvite(ctx, m, p)
	}
}

func (s *session) reinvite(ctx context.Context, m *member, p *mcpttinfo.Params) {
	sess := m.leg.Session()
	if sess == nil {
		return
	}

	local, _, ok := sess.Negotiated()
	if !ok {
		return
	}

	c := ua.Change{
		Header: sip.Header{resourcePriority(s.grp.em.on)},
		Bodies: []sip.BodyPart{ua.SDP(local), infoPart(p)},
	}

	build := func() (ua.Change, error) { return c, nil }

	err := sess.Modify(ctx, ua.Modification{Method: "INVITE", Build: build}, func(res *sip.Response, err error) {
		if err == nil && res != nil && res.StatusCode < 300 {
			return
		}

		code := 0
		if res != nil {
			code = res.StatusCode
		}

		s.logMember(ctx, slog.LevelWarn, "priority re-INVITE failed", m, slog.Int("code", code), slog.Any("error", err))
	})
	if err != nil {
		s.logMember(ctx, slog.LevelWarn, "priority re-INVITE not sent", m, slog.Any("error", err))
	}
}

// TS 24.379 clause 6.3.3.1.11
func (s *session) notifyAffiliated(ctx context.Context, on bool, except *member, by sip.URI) {
	participants := map[string]bool{}

	for _, m := range s.members {
		if m.state == joined {
			participants[settings.Key(m.id)] = true
		}
	}

	if except != nil {
		participants[settings.Key(except.id)] = true
	}

	s.c.notifyGroup(ctx, s.g.ID(), on, by, func(id sip.URI) bool { return participants[settings.Key(id)] })
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.379 clause 10.1.1.4.7
func (s *session) notifyOthers(ctx context.Context, by sip.URI) {
	k := settings.Key(by)
	s.c.notifyGroup(ctx, s.g.ID(), true, by, func(id sip.URI) bool { return settings.Key(id) == k })
}

// TS 24.379 clause 6.3.3.1.11
// TS 24.379 clause 6.3.3.1.16
func (c *Controlling) notifyGroup(ctx context.Context, gid sip.URI, on bool, by sip.URI, skip func(sip.URI) bool) {
	snap := c.cfg.Source.Current()
	psi := snap.ControllingPSI()

	for _, a := range c.cfg.Affiliations.Members(c.now(), gid) {
		if skip(a.ID) {
			continue
		}

		p := &mcpttinfo.Params{
			RequestURI: mcpttinfo.URI(a.ID.String()), CallingGroupID: mcpttinfo.URI(gid.String()), EmergencyInd: mcpttinfo.Bool(on),
		}
		if by.Scheme != "" {
			p.CallingUserID = mcpttinfo.URI(by.String())
		}

		req := sip.NewRequest("MESSAGE", snap.ParticipatingPSI())
		req.Header.Set("From", sip.Address{URI: psi}.String())
		req.Header.Set("To", sip.Address{URI: a.ID}.String())

		for _, f := range identity.Features(false) {
			v, _ := sip.CallerPreference{Features: sip.FeatureSet{f}, Require: true, Explicit: true}.Value()
			req.Header.Add("Accept-Contact", v)
		}

		req.Header.Add("P-Asserted-Identity", sip.Address{URI: psi}.String())
		req.Header.Add("P-Asserted-Service", identity.ICSI)
		req.SetBodies(infoPart(p))

		msgs, _ := c.route(a.Nodes, req, c.cfg.Participating.Notify)

		for _, msg := range msgs {
			to := a.ID
			if err := c.cfg.Agent.Request(ctx, msg, func(res *sip.Response, err error) {
				if err != nil || res == nil || res.StatusCode >= 300 {
					code := 0
					if res != nil {
						code = res.StatusCode
					}

					c.cfg.Logger.DebugContext(ctx, "emergency notification not delivered", slog.String("group", gid.String()),
						slog.String("mcptt_id", to.String()), slog.Int("code", code), slog.Any("error", err))
				}
			}); err != nil {
				c.cfg.Logger.DebugContext(ctx, "emergency notification not sent", slog.String("group", gid.String()),
					slog.String("mcptt_id", to.String()), slog.Any("error", err))
			}
		}
	}
}

// TS 24.379 clause 6.3.3.1.18
func (s *session) sendInfo(ctx context.Context, m *member, p *mcpttinfo.Params) {
	sess := m.leg.Session()
	if sess == nil {
		return
	}

	c := ua.Change{Header: sip.Header{{Name: "Info-Package", Value: identity.InfoPackage}}, Bodies: []sip.BodyPart{infoPart(p)}}

	if err := sess.Send(ctx, "INFO", c, func(res *sip.Response, err error) {
		if err != nil || res == nil || res.StatusCode >= 300 {
			s.logMember(ctx, slog.LevelDebug, "priority INFO not accepted", m, slog.Any("error", err))
		}
	}); err != nil {
		s.logMember(ctx, slog.LevelDebug, "priority INFO not sent", m, slog.Any("error", err))
	}
}

// TS 24.379 clause 6.3.3.1.18
func infoAfter(in indicators) *mcpttinfo.Params {
	if !is(in.alert, true) {
		return nil
	}

	return &mcpttinfo.Params{EmergencyInd: mcpttinfo.Bool(true), AlertInd: mcpttinfo.Bool(false)}
}

func (c *Controlling) route(nodes []string, req *sip.Request, local func(*sip.Request) participating.Termination) ([]*sip.Request, []participating.Termination) {
	var (
		out      []*sip.Request
		failures []participating.Termination
	)

	peers := c.cfg.Peers
	here := peers == nil || len(nodes) == 0

	for _, n := range nodes {
		if peers == nil || n == "" || n == peers.Self() {
			here = true
			continue
		}

		route, ok := peers.Route(n)
		if _, found := participating.LocalFor(c.cfg.Locals, route); !ok || !found {
			failures = append(failures, participating.Termination{Code: 404})
			continue
		}

		o := req.Clone()
		o.Header.Set("Route", sip.Address{URI: route}.String())
		out = append(out, o)
	}

	if here {
		t := local(req)
		if len(t.Invites) == 0 {
			failures = append(failures, t)
		}

		out = append(t.Invites, out...)
	}

	return out, failures
}

// TS 24.379 annex G.2
func (c *Controlling) GroupPriority(ctx context.Context, gid sip.URI) (Priority, bool, error) {
	if c.cfg.Source.Current().Group(gid) == nil {
		return Priority{}, false, nil
	}

	grp := c.group(gid)

	type state struct {
		p      Priority
		on     bool
		active bool
	}

	got := make(chan state, 1)

	grp.st.Post(func() {
		e := &grp.em
		got <- state{p: Priority{By: slices.Clone(e.by), Started: e.started, Until: e.until}, on: e.on, active: grp.sess != nil}
	})

	select {
	case st := <-got:
		if st.active || c.cfg.Priorities == nil {
			return st.p, st.on, nil
		}

		p, ok, err := c.cfg.Priorities.Priority(ctx, gid)
		if err != nil || !ok || !c.now().Before(p.Until) {
			return Priority{}, false, err
		}

		return p, true, nil
	case <-ctx.Done():
		return Priority{}, false, ctx.Err()
	}
}

// TS 24.379 clause 6.3.3.1.16
func (c *Controlling) ExpireOrphanPriority(gid sip.URI, until time.Time) {
	p := c.cfg.Priorities
	if p == nil {
		return
	}

	grp := c.group(gid)

	grp.st.Post(func() {
		if grp.em.on {
			return
		}

		ctx, span := c.detached.Start(c.cfg.Agent.Layer().Lifetime(), "orphan group emergency time limit", trace.SpanContext{})
		defer span.End()

		lctx, cancel := context.WithTimeout(ctx, priorityTimeout)
		defer cancel()

		got, ok, err := p.Priority(lctx, gid)
		if err != nil || !ok || !got.Until.Equal(until) {
			return
		}

		c.clearEmergency(ctx, gid, grp, "time limit of a lost node", sip.URI{})
		c.notifyGroup(ctx, gid, false, sip.URI{}, func(sip.URI) bool { return false })
	})
}
