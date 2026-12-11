package server_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/mcptt/client"
	"github.com/ellanetworks/ims/mcptt/identity"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/ua"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

var (
	emergencyRP = settings.EmergencyResourcePriority
	normalRP    = settings.NormalResourcePriority
)

func paramsOf(t *testing.T, m sip.Message) *mcpttinfo.Params {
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

func flag(c *mcpttinfo.Content) string {
	if c == nil {
		return "absent"
	}

	if v, ok := c.Bool(); ok && v {
		return "true"
	}

	return "false"
}

func priorityOf(m sip.Message) string {
	rs, err := m.Env().Header.ResourcePriorities()
	if err != nil || len(rs) != 1 {
		return ""
	}

	return rs[0].String()
}

func (u *user) recordInvites() *[]*sip.Request {
	var got []*sip.Request

	u.onInvite = func(r *ua.Request) ua.Handler {
		got = append(got, r.Message())
		return u.OnInvite(r)
	}

	return &got
}

func infos(es []client.Event, method string) []*mcpttinfo.Params {
	var out []*mcpttinfo.Params

	for _, e := range es {
		if e.Kind == client.EventInfo && e.Method == method {
			out = append(out, e.Info)
		}
	}

	return out
}

func (w *world) emergencyCall(name, group string) (*client.Call, *sip.Response) {
	w.t.Helper()

	u := w.users[name]

	call, err := u.Call(context.Background(), mustURI(w.t, group), client.Emergency(), client.ResourcePriority(emergencyRP))
	if err != nil {
		w.t.Fatal(err)
	}

	w.n.Quiesce()

	es := u.take()
	w.last = es

	for _, k := range []client.EventKind{client.EventEstablished, client.EventFailed} {
		if e := event(es, k); e != nil {
			return call, e.Response
		}
	}

	w.t.Fatalf("%s: no final response, events %v", name, kinds(es))

	return nil, nil
}

func (w *world) setEmergency(call *client.Call, on bool) *sip.Response {
	w.t.Helper()

	var (
		res  *sip.Response
		done bool
	)

	call.SetEmergency(context.Background(), on, func(r *sip.Response, err error) {
		if err != nil {
			w.t.Errorf("re-INVITE: %v", err)
		}

		res, done = r, true
	})
	w.n.Quiesce()

	if !done || res == nil {
		w.t.Fatal("no response to the re-INVITE")
	}

	return res
}

func (w *world) emergencyOf(t *testing.T) (bool, []string) {
	t.Helper()

	calls, err := w.s.Calls().Calls(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range calls {
		if c.Group.String() == fire {
			var by []string
			for _, u := range c.EmergencyBy {
				by = append(by, u.String())
			}

			return c.Emergency, by
		}
	}

	t.Fatal("no call on fire")

	return false, nil
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.379 clause 10.1.1.4.1.1
// TS 24.379 clause 6.3.3.1.19
func TestEmergencyCall(t *testing.T) {
	w := newWorld(t, nil)
	bob, carol := w.users["bob"], w.users["carol"]
	invites := map[string]*[]*sip.Request{"bob": bob.recordInvites(), "carol": carol.recordInvites()}

	ca, res := w.emergencyCall("alice", fire)
	if res.StatusCode != 200 || priorityOf(res) != emergencyRP.String() {
		t.Fatalf("alice's response %d, Resource-Priority %q", res.StatusCode, priorityOf(res))
	}

	for name, got := range invites {
		if len(*got) != 1 {
			t.Fatalf("%s: %d INVITEs", name, len(*got))
		}

		req := (*got)[0]
		p := paramsOf(t, req)

		if priorityOf(req) != emergencyRP.String() || flag(p.EmergencyInd) != "true" || flag(p.AlertInd) != "false" {
			t.Errorf("%s: Resource-Priority %q, emergency-ind %s, alert-ind %s", name, priorityOf(req), flag(p.EmergencyInd), flag(p.AlertInd))
		}
	}

	if on, by := w.emergencyOf(t); !on || len(by) != 1 || by[0] != w.users["alice"].id {
		t.Errorf("call emergency %v by %v", on, by)
	}

	ca.Leave(context.Background())
	w.n.Quiesce()

	p, on, err := w.s.Calls().GroupPriority(context.Background(), mustURI(t, fire))
	if err != nil || !on || len(p.By) != 1 {
		t.Fatalf("group priority after the call %+v, %v, %v", p, on, err)
	}

	if d := p.Until.Sub(p.Started); d != 30*time.Minute {
		t.Errorf("TNG2 %s", d)
	}
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.379 clause 6.3.3.1.14
func TestEmergencyCallUnauthorised(t *testing.T) {
	w := newWorld(t, nil)

	for _, c := range []struct{ name, user, group string }{
		{"user not allowed", "carol", fire},
		{"group not allowed", "alice", police},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, res := w.emergencyCall(c.user, c.group)
			if res == nil || res.StatusCode != 403 {
				t.Fatalf("response %v", res)
			}

			p := paramsOf(t, res)
			if flag(p.EmergencyInd) != "false" || flag(p.AlertInd) != "false" {
				t.Errorf("emergency-ind %s, alert-ind %s", flag(p.EmergencyInd), flag(p.AlertInd))
			}
		})
	}

	if _, on, _ := w.s.Calls().GroupPriority(context.Background(), mustURI(t, fire)); on {
		t.Error("fire in emergency")
	}
}

// TS 24.379 clause 10.1.1.4.2
func TestEmergencyResourcePriorityAlone(t *testing.T) {
	w := newWorld(t, func(name string, c *client.Config) {
		if name == "bob" {
			c.Originate = func(req *sip.Request) error {
				req.Header.Set("Resource-Priority", emergencyRP.String())
				req.Header.Add("From", sip.Address{URI: mustURI(t, "sip:bob@ims.example.com")}.String())

				return nil
			}
		}
	})
	bob := w.users["bob"]

	if _, err := bob.Call(context.Background(), mustURI(t, fire)); err != nil {
		t.Fatal(err)
	}

	w.n.Quiesce()

	if res := event(bob.expect(t, "failed"), client.EventFailed).Response; res == nil || res.StatusCode != 403 {
		t.Fatalf("bob's response %v", res)
	}
}

// TS 24.379 clause 10.1.1.4.7
// TS 24.379 clause 6.3.3.1.10
func TestEmergencyUpgradeAndCancel(t *testing.T) {
	w := newWorld(t, nil)
	alice, bob, carol := w.users["alice"], w.users["bob"], w.users["carol"]

	ca, cb, _ := w.call(fire)
	w.n.Quiesce()

	for _, u := range []*user{alice, bob, carol} {
		u.take()
	}

	res := w.setEmergency(ca, true)
	if res.StatusCode != 200 || priorityOf(res) != emergencyRP.String() {
		t.Fatalf("upgrade %d, Resource-Priority %q", res.StatusCode, priorityOf(res))
	}

	if warned(res, identity.WarnInfoPending) {
		t.Error("upgrade with warning 149")
	}

	if ps := infos(alice.take(), "INFO"); len(ps) != 0 {
		t.Errorf("alice: INFOs %v", ps)
	}

	for _, u := range []*user{bob, carol} {
		ps := infos(u.take(), "INVITE")
		if len(ps) != 1 || flag(ps[0].EmergencyInd) != "true" {
			t.Fatalf("%s: re-INVITEs %v", u.name, ps)
		}
	}

	if on, by := w.emergencyOf(t); !on || len(by) != 1 || by[0] != alice.id {
		t.Fatalf("call emergency %v by %v", on, by)
	}

	res = w.setEmergency(cb, false)
	if res.StatusCode != 403 || flag(paramsOf(t, res).EmergencyInd) != "true" {
		t.Fatalf("bob's cancel %d", res.StatusCode)
	}

	res = w.setEmergency(ca, false)
	if res.StatusCode != 200 || priorityOf(res) != normalRP.String() {
		t.Fatalf("alice's cancel %d, Resource-Priority %q", res.StatusCode, priorityOf(res))
	}

	for _, u := range []*user{bob, carol} {
		ps := infos(u.take(), "INVITE")
		if len(ps) != 1 || flag(ps[0].EmergencyInd) != "false" {
			t.Fatalf("%s: re-INVITEs %v", u.name, ps)
		}
	}

	if on, _ := w.emergencyOf(t); on {
		t.Fatal("call still in emergency")
	}

	if _, on, _ := w.s.Calls().GroupPriority(context.Background(), mustURI(t, fire)); on {
		t.Error("group still in emergency")
	}

	w.changes(t, 1, 1, 0)
}

func TestEmergencyCancelledBeforeTheUpgradeReachesEveryone(t *testing.T) {
	w := newWorld(t, nil)
	bob, carol := w.users["bob"], w.users["carol"]

	ca, _, _ := w.call(fire)
	w.n.Quiesce()

	var codes []int

	for _, on := range []bool{true, false} {
		ca.SetEmergency(context.Background(), on, func(r *sip.Response, err error) {
			if err != nil {
				t.Errorf("re-INVITE: %v", err)
				return
			}

			codes = append(codes, r.StatusCode)
		})
	}

	w.n.Quiesce()

	if len(codes) != 2 || codes[0] != 200 || codes[1] != 200 {
		t.Fatalf("answers %v", codes)
	}

	for _, u := range []*user{bob, carol} {
		ps := infos(u.take(), "INVITE")
		if len(ps) == 0 || flag(ps[len(ps)-1].EmergencyInd) != "false" {
			t.Errorf("%s: re-INVITEs %v", u.name, ps)
		}
	}
}

func (w *world) changes(t *testing.T, started, cancelled, expired float64) {
	t.Helper()

	c := w.metrics.Collectors()[0].(*prometheus.CounterVec)

	for change, want := range map[string]float64{"started": started, "cancelled": cancelled, "expired": expired} {
		if got := testutil.ToFloat64(c.WithLabelValues(change)); got != want {
			t.Errorf("%s emergencies %v, want %v", change, got, want)
		}
	}
}

// TS 24.379 clause 6.3.3.1.11
// TS 24.379 clause 6.3.2.2.11
func TestEmergencyNotifiesAffiliated(t *testing.T) {
	w := newWorld(t, nil)
	alice, carol := w.users["alice"], w.users["carol"]
	carol.onInvite = func(r *ua.Request) ua.Handler {
		_ = r.Reject(486)
		return ua.Handler{}
	}

	ca, err := alice.Call(context.Background(), mustURI(t, fire))
	if err != nil {
		t.Fatal(err)
	}

	w.n.Quiesce()
	alice.expect(t, "established")
	carol.take()

	if res := w.setEmergency(ca, true); res.StatusCode != 200 {
		t.Fatalf("upgrade %d", res.StatusCode)
	}

	ps := infos(carol.take(), "MESSAGE")
	if len(ps) != 1 {
		t.Fatalf("carol: %d MESSAGEs", len(ps))
	}

	if g, _ := ps[0].CallingGroupID.URI(); g != fire || flag(ps[0].EmergencyInd) != "true" {
		t.Errorf("carol's MESSAGE group %s, emergency-ind %s", g, flag(ps[0].EmergencyInd))
	}

	if u, _ := ps[0].CallingUserID.URI(); u != alice.id {
		t.Errorf("carol's MESSAGE user %s", u)
	}
}

// TS 24.379 clause 6.3.3.1.16
func TestEmergencyTNG2(t *testing.T) {
	w := newWorld(t, nil)
	bob := w.users["bob"]

	cfg := callConfiguration()
	cfg.ServiceConfiguration.OnNetwork.EmergencyCall.GroupTimeLimit = new(20 * time.Second)

	snap, err := settings.New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	w.src.p.Store(snap)

	ca, res := w.emergencyCall("alice", fire)
	if res.StatusCode != 200 {
		t.Fatalf("emergency call %d", res.StatusCode)
	}

	w.n.Quiesce()
	bob.take()

	w.n.Advance(21 * time.Second)
	w.n.Quiesce()

	if on, _ := w.emergencyOf(t); on {
		t.Fatal("call in emergency past TNG2")
	}

	ps := infos(bob.take(), "INVITE")
	if len(ps) != 1 || flag(ps[0].EmergencyInd) != "false" {
		t.Fatalf("bob: re-INVITEs %v", ps)
	}

	w.changes(t, 1, 0, 1)

	ca.Leave(context.Background())
	w.n.Quiesce()
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.379 clause 9.2.2.3.6
func TestEmergencyImplicitAffiliation(t *testing.T) {
	w := newWorld(t, nil)
	dave := w.users["dave"]

	_, res := w.emergencyCall("dave", fire)
	if res.StatusCode != 200 {
		t.Fatalf("dave's emergency call %d", res.StatusCode)
	}

	_, err := dave.Call(context.Background(), mustURI(t, police))
	if err != nil {
		t.Fatal(err)
	}

	w.n.Quiesce()

	if res := event(dave.expect(t, "failed"), client.EventFailed).Response; res == nil || !warned(res, identity.WarnNotAffiliated) {
		t.Fatalf("dave's normal call on police %v", res)
	}
}

func withAlert(t *testing.T, from string) func(*sip.Request) error {
	return rewriting(t, from, func(p *mcpttinfo.Params) { p.AlertInd = mcpttinfo.Bool(true) })
}

func rewriting(t *testing.T, from string, change func(*mcpttinfo.Params)) func(*sip.Request) error {
	return func(req *sip.Request) error {
		parts, err := req.Content().Parts()
		if err != nil {
			return err
		}

		for i, part := range parts {
			if part.MediaType() != mcpttinfo.ContentType {
				continue
			}

			info, err := mcpttinfo.Decode(part.Body)
			if err != nil {
				return err
			}

			change(info.Params)

			b, err := mcpttinfo.Encode(info)
			if err != nil {
				return err
			}

			parts[i] = sip.NewBodyPart(mcpttinfo.ContentType, b)
		}

		req.SetBodies(parts...)
		req.Header.Add("From", sip.Address{URI: mustURI(t, from)}.String())

		return nil
	}
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.379 clause 6.3.3.1.18
func TestEmergencyAlertRefusedByInfo(t *testing.T) {
	w := newWorld(t, func(name string, c *client.Config) {
		if name == "alice" {
			c.Originate = withAlert(t, "sip:alice@ims.example.com")
		}
	})
	bob := w.users["bob"]
	invites := bob.recordInvites()

	ca, res := w.emergencyCall("alice", fire)
	if res.StatusCode != 200 || !warned(res, identity.WarnInfoPending) {
		t.Fatalf("alice's response %d, warnings %v", res.StatusCode, res.Header.Values("Warning"))
	}

	ps := infos(w.last, "INFO")
	if len(ps) != 1 || flag(ps[0].EmergencyInd) != "true" || flag(ps[0].AlertInd) != "false" {
		t.Fatalf("alice: INFOs %v", ps)
	}

	if len(*invites) != 1 || flag(paramsOf(t, (*invites)[0]).AlertInd) != "false" {
		t.Errorf("bob's INVITE alert-ind %s", flag(paramsOf(t, (*invites)[0]).AlertInd))
	}

	ca.Leave(context.Background())
	w.n.Quiesce()
}

// TS 24.379 annex G.2
// TS 24.379 clause 10.1.1.4.1.1
func TestEmergencyOutlivesCall(t *testing.T) {
	w := newWorld(t, nil)
	alice, bob, carol := w.users["alice"], w.users["bob"], w.users["carol"]

	ca, res := w.emergencyCall("alice", fire)
	if res.StatusCode != 200 {
		t.Fatalf("emergency call %d", res.StatusCode)
	}

	w.n.Quiesce()
	ca.Leave(context.Background())

	for _, u := range []*user{bob, carol} {
		if e := event(u.take(), client.EventIncoming); e != nil {
			e.Call.Leave(context.Background())
		}
	}

	w.n.Quiesce()
	alice.take()

	invites := carol.recordInvites()

	cb, err := bob.Call(context.Background(), mustURI(t, fire))
	if err != nil {
		t.Fatal(err)
	}

	w.n.Quiesce()

	e := event(bob.expect(t, "established"), client.EventEstablished)
	if priorityOf(e.Response) != emergencyRP.String() {
		t.Errorf("bob's 200 Resource-Priority %q", priorityOf(e.Response))
	}

	if len(*invites) != 1 {
		t.Fatalf("carol: %d INVITEs", len(*invites))
	}

	req := (*invites)[0]
	if p := paramsOf(t, req); priorityOf(req) != emergencyRP.String() || flag(p.EmergencyInd) == "true" {
		t.Errorf("carol's INVITE Resource-Priority %q, emergency-ind %s", priorityOf(req), flag(p.EmergencyInd))
	}

	if on, by := w.emergencyOf(t); !on || len(by) != 1 || by[0] != alice.id {
		t.Errorf("call emergency %v by %v", on, by)
	}

	cb.Leave(context.Background())
	w.n.Quiesce()
}

// TS 24.379 clause 10.1.1.4.2
func TestImminentPerilRefused(t *testing.T) {
	w := newWorld(t, func(name string, c *client.Config) {
		if name == "alice" {
			c.Originate = rewriting(t, "sip:alice@ims.example.com", func(p *mcpttinfo.Params) {
				p.ImminentPerilInd = mcpttinfo.Bool(true)
			})
		}
	})
	alice := w.users["alice"]

	if _, err := alice.Call(context.Background(), mustURI(t, fire)); err != nil {
		t.Fatal(err)
	}

	w.n.Quiesce()

	res := event(alice.expect(t, "failed"), client.EventFailed).Response
	if res == nil || res.StatusCode != 403 || flag(paramsOf(t, res).ImminentPerilInd) != "false" {
		t.Fatalf("alice's response %v", res)
	}

	w.users["bob"].expectNot(t, "incoming")
}

// TS 24.379 clause 10.1.1.4.2
// TS 24.380 clause 6.3.4.4.12
func TestEmergencyJoinPreempts(t *testing.T) {
	w := newWorld(t, func(name string, c *client.Config) { c.ImplicitRequest = name == "dave" })
	bob, dave := w.users["bob"], w.users["dave"]

	_, cb, _ := w.call(fire)
	w.n.Quiesce()
	w.talk(cb, time.Second)
	bob.expect(t, "floor:granted")

	if _, res := w.emergencyCall("dave", fire); res.StatusCode != 200 {
		t.Fatalf("dave's emergency join %d", res.StatusCode)
	}

	w.n.Advance(2 * time.Second)

	bob.expect(t, "floor:revoked")

	if got := kinds(append(w.last, dave.take()...)); !subsequence(got, []string{"established", "floor:granted"}) || slices.Contains(got, "floor:taken") {
		t.Errorf("dave: events %v", got)
	}
}

// TS 24.379 clause 10.1.1.4.7
func TestEmergencyCancelWithEmergencyPriority(t *testing.T) {
	w := newWorld(t, nil)
	ca, _, _ := w.call(fire)
	w.n.Quiesce()

	var res *sip.Response

	ca.SetEmergency(context.Background(), false, func(r *sip.Response, _ error) { res = r }, client.ResourcePriority(emergencyRP))
	w.n.Quiesce()

	if res == nil || res.StatusCode != 200 {
		t.Fatalf("cancel with the emergency Resource-Priority %v", res)
	}
}
