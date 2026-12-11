//go:build linux && (amd64 || arm64)

package integration

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ellanetworks/core/diameter/cx"
	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/ims/internal/api/apitest"
	"github.com/ellanetworks/ims/internal/config"
	mcpttsettings "github.com/ellanetworks/ims/internal/mcptt/settings"
	"github.com/ellanetworks/ims/internal/n5"
	"github.com/ellanetworks/ims/internal/pcftest"
	"github.com/ellanetworks/ims/internal/pcrftest"
	"github.com/ellanetworks/ims/internal/server"
	"github.com/ellanetworks/ims/mcptt/client"
	"github.com/ellanetworks/ims/mcptt/floor"
	"github.com/ellanetworks/ims/mcptt/identity"
	"github.com/ellanetworks/ims/mcptt/media"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/ua"
	"github.com/ellanetworks/ims/testue"
	"github.com/ellanetworks/ims/ue"
)

const (
	mcClientService = "mcptt-client"
	mcDomain        = "mcptt.example.com"
	mcGroup         = "sip:police@" + mcDomain
)

var (
	mcEmergencyRP = mcpttsettings.EmergencyResourcePriority
	mcNormalRP    = mcpttsettings.NormalResourcePriority
)

// TS 24.229 clause 5.4.1.7
// TS 24.379 clause 10.1.1.2.1.1
func (s *scene) mcpttIFCs(i int) {
	as := "sip:" + identity.Host(domain)

	reg := ifc(0, as, cx.DefaultHandlingSessionContinued, methodIs("REGISTER"))
	reg.ApplicationServer.IncludeRegisterRequest = true
	reg.ApplicationServer.IncludeRegisterResponse = true

	s.setIFCs(i, reg, ifc(1, as, cx.DefaultHandlingSessionTerminated, caseIs(cx.SessionCaseOriginatingRegistered),
		headerIs("P-Asserted-Service", `^urn:urn-7:3gpp-service\.ims\.icsi\.mcptt$`)))
}

func newMCPTTPolicyScene(t *testing.T, iface string) *scene {
	t.Helper()

	s := newPolicySceneOf(t, iface, n5.Features(n5.FeatureIMSSBI, n5.FeaturePatchCorrection, n5.FeatureMCPTT),
		func(srv *server.Server) {
			srv.Config.MCPTT = &config.MCPTT{
				Mode: config.MCPTTModeIMS, Port: 5090,
				Media: config.MCPTTMedia{Address: imsAddrs[0].Addr(), MinPort: 20000, MaxPort: 20999, ControlPort: 21000},
			}
		})

	if s.pcrf != nil {
		s.pcrf.AnswerWith(func(rx.AARequest) rx.AAAnswer { return rx.AAAnswer{Features: rx.FeatureRel8 | rx.FeatureMCPTT} })
	}

	limit := int64(10 * time.Minute / time.Millisecond)
	s.put("/api/v1/mcptt/service-configuration", map[string]any{"domain": mcDomain, "emergency_group_time_limit_ms": limit})

	var members []map[string]any

	for i, name := range []string{"alice", "bob", "carol"} {
		sub := subscriberAt(i)
		s.post("/api/v1/mcptt/users", map[string]any{
			"mcptt_id": mcID(name), "alias": name, "impus": []string{sub.msisdn, sub.tel},
			"allow_emergency_group_call": true, "allow_cancel_group_emergency": true,
		}, nil)

		members = append(members, map[string]any{"mcptt_id": mcID(name), "implicit_affiliation": true})

		s.mcpttIFCs(i)
	}

	s.post("/api/v1/mcptt/groups", map[string]any{
		"group_id": mcGroup, "display_name": "Police", "maximum_duration_ms": limit, "allow_emergency_call": true,
		"release_on_initiator_leave": true, "members": members,
	}, nil)

	return s
}

func mcID(name string) string { return "sip:" + name + "@" + mcDomain }

type nsMedia struct{ do func(func()) }

func (n nsMedia) Listen(addr netip.AddrPort, h func(b []byte, from netip.AddrPort)) (media.Conn, error) {
	var (
		c   media.Conn
		err error
	)

	n.do(func() { c, err = media.UDP{}.Listen(addr, h) })

	return c, err
}

// TS 24.379 clause 7.2.1
// TS 24.379 clause 10.1.1.2.1.1
func mcpttClientService(c *atomic.Pointer[client.Client]) ue.Service {
	var features sip.FeatureSet

	icsiRef := sip.NewFeature(identity.ICSITag).Tag

	for _, f := range client.Features() {
		if f.Tag != icsiRef {
			features = append(features, f)
		}
	}

	var accept sip.Header
	for _, v := range client.AcceptContact() {
		accept.Add("Accept-Contact", v)
	}

	prefs, _ := accept.AcceptContact()

	return ue.Service{
		Name:          mcClientService,
		ICSI:          identity.ICSI,
		Features:      features,
		AcceptContact: prefs,
		Allow:         []string{"INVITE", "UPDATE", "PRACK", "INFO", "MESSAGE"},
		RegisterBodies: func() []sip.BodyPart {
			if cl := c.Load(); cl != nil {
				return cl.RegisterBodies()
			}

			return nil
		},
		Disabled: true,
		OnInvite: func(r *ua.Request) ua.Handler {
			if cl := c.Load(); cl != nil {
				return cl.OnInvite(r)
			}

			_ = r.Reject(480)

			return ua.Handler{}
		},
		OnRequest: func(r *ua.Request) {
			if cl := c.Load(); cl != nil {
				cl.OnRequest(r)
				return
			}

			_ = r.Reject(480)
		},
	}
}

type mcUser struct {
	*client.Client

	name   string
	id     string
	ue     *testue.UE
	events chan client.Event
}

func (s *scene) mcpttUser(name string, i int) *mcUser {
	s.t.Helper()

	var c atomic.Pointer[client.Client]

	u := &mcUser{name: name, id: mcID(name), events: make(chan client.Event, 1024)}
	u.ue = s.newUEAt(i, false, testue.Config{
		Transport: sip.UDP, NoMMTel: true, NoSMS: true, Services: []ue.Service{mcpttClientService(&c)},
	})
	s.register(u.ue)

	impu, err := sip.ParseURI(u.ue.State().DefaultIMPU)
	if err != nil {
		s.t.Fatalf("%s: default IMPU: %v", name, err)
	}

	cl, err := client.New(client.Config{
		Agent:     u.ue.Agent(),
		Originate: func(req *sip.Request) error { return u.ue.Originate(req, mcClientService) },
		IMPU:      impu,
		MCPTTID:   mustParseURI(s.t, u.id),
		ClientID:  fmt.Sprintf("urn:uuid:00000000-0000-1000-8000-%012d", i+1),
		Contact: func() sip.Address {
			a, _ := u.ue.Contact(mcClientService)
			return a
		},
		ParticipatingPSI: mustParseURI(s.t, identity.ParticipatingPSI(domain)),
		Media:            nsMedia{do: s.host(i).ns.Do},
		Addr:             ueAddr(i, false),
		MinPort:          30000,
		MaxPort:          30099,
		Floor:            floor.ParticipantTimers{T100: time.Second, T101: time.Second},
		OnEvent: func(e client.Event) {
			select {
			case u.events <- e:
			default:
			}
		},
	})
	if err != nil {
		s.t.Fatal(err)
	}

	u.Client = cl
	c.Store(cl)

	if err := u.ue.Enable(s.ctx(), mcClientService); err != nil {
		s.t.Fatalf("%s: MCPTT log on: %v", name, err)
	}

	eventually(s.t, name+"'s implicit affiliation to "+mcGroup, func() bool {
		var p struct {
			Items []struct {
				GroupID string `json:"group_id"`
				Status  string `json:"status"`
			} `json:"items"`
		}

		s.getJSON("/api/v1/mcptt/affiliations?mcptt_id="+url.QueryEscape(u.id), &p)

		for _, a := range p.Items {
			if a.GroupID == mcGroup && a.Status == "affiliated" {
				return true
			}
		}

		return false
	})

	return u
}

func mustParseURI(t *testing.T, s string) sip.URI {
	t.Helper()

	u, err := sip.ParseURI(s)
	if err != nil {
		t.Fatal(err)
	}

	return u
}

func (s *scene) getJSON(path string, out any) {
	s.t.Helper()

	req, err := http.NewRequestWithContext(s.ctx(), http.MethodGet, "http://"+s.srv.APIAddr().String()+path, nil)
	if err != nil {
		s.t.Fatal(err)
	}

	res, err := apitest.Client(s.srv.APIAddr().String()).Do(req)
	if err != nil {
		s.t.Fatal(err)
	}

	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		s.t.Fatalf("GET %s: %d", path, res.StatusCode)
	}

	body := struct {
		Result any `json:"result"`
	}{Result: out}

	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		s.t.Fatal(err)
	}
}

func (u *mcUser) expect(t *testing.T, kinds ...client.EventKind) []client.Event {
	t.Helper()

	var got []client.Event

	deadline := time.After(policyWait)

	for i := 0; i < len(kinds); {
		select {
		case e := <-u.events:
			got = append(got, e)

			if e.Kind == client.EventFailed {
				t.Fatalf("%s: call failed: %v %v", u.name, e.Response, e.Err)
			}

			if e.Kind == kinds[i] {
				i++
			}
		case <-deadline:
			t.Fatalf("%s: events %v, want %v", u.name, got, kinds)
		}
	}

	return got
}

func (u *mcUser) setEmergency(t *testing.T, call *client.Call, on bool) {
	t.Helper()

	done := make(chan *sip.Response, 1)

	call.SetEmergency(context.Background(), on, func(r *sip.Response, err error) {
		if err != nil {
			t.Errorf("%s: re-INVITE: %v", u.name, err)
		}

		done <- r
	})

	res := recv(t, done, u.name+"'s re-INVITE answered")
	if res == nil || res.StatusCode != 200 {
		t.Fatalf("%s: re-INVITE emergency %v answered %v", u.name, on, res)
	}

	rp := mcNormalRP
	if on {
		rp = mcEmergencyRP
	}

	if got := res.Header.Get("Resource-Priority"); got != rp.String() {
		t.Errorf("%s: 200 Resource-Priority %q, want %q", u.name, got, rp)
	}
}

// TS 24.379 clause 10.1.1.2.1.6
func (u *mcUser) reinvited(t *testing.T, emergency bool) {
	t.Helper()

	for _, e := range u.expect(t, client.EventInfo) {
		if e.Kind != client.EventInfo {
			continue
		}

		if e.Method != "INVITE" || e.Info == nil || e.Info.EmergencyInd == nil {
			t.Fatalf("%s: %s %+v, want a re-INVITE with the emergency indicator", u.name, e.Method, e.Info)
		}

		if on, ok := e.Info.EmergencyInd.Bool(); !ok || on != emergency {
			t.Errorf("%s: re-INVITE emergency-ind %v, want %v", u.name, on, emergency)
		}
	}
}

type priorityWatch struct {
	s        *scene
	iface    string
	sessions map[string]netip.Addr
}

func (w *priorityWatch) await(ues []netip.Addr, namespace string, level uint8) {
	w.s.t.Helper()

	pending := map[netip.Addr]bool{}
	for _, a := range ues {
		pending[a] = true
	}

	deadline := time.After(policyWait)

	for len(pending) > 0 {
		r, ok := w.next(deadline)
		if !ok {
			w.s.t.Fatalf("%s: no policy update to %s.%d for %v", w.iface, namespace, level, pending)
		}

		if ue, raised := w.raised(r, namespace, level); raised {
			delete(pending, ue)
		}
	}
}

func (w *priorityWatch) next(deadline <-chan time.Time) (any, bool) {
	if w.s.pcrf != nil {
		select {
		case r := <-w.s.pcrf.Requests():
			return r, true
		case <-deadline:
			return nil, false
		}
	}

	select {
	case r := <-w.s.pcf.Requests():
		return r, true
	case <-deadline:
		return nil, false
	}
}

// TS 29.214 clause A.13.2
// TS 29.514 clause B.10.2
func (w *priorityWatch) raised(r any, namespace string, level uint8) (netip.Addr, bool) {
	switch r := r.(type) {
	case pcrftest.Request:
		if r.AAR == nil || pcrftest.Signalling(*r.AAR) {
			return netip.Addr{}, false
		}

		if a := cmp.Or(r.AAR.FramedIPAddress, r.AAR.FramedIPv6Address); a.IsValid() {
			w.sessions[r.SessionID] = a
		}

		ue, known := w.sessions[r.SessionID]
		raised := r.AAR.RequestType != nil && *r.AAR.RequestType == rx.RequestUpdate && r.AAR.MCPTTIdentifier == namespace &&
			r.AAR.ReservationPriority != nil && *r.AAR.ReservationPriority == rx.ReservationPriority(level)

		return ue, known && raised
	case pcftest.Request:
		switch {
		case r.Op == n5.OpCreate && r.Problem == nil && !pcftest.Signalling(r.Context):
			w.sessions[r.URI] = ueOf(r.Context)
		case r.Op == n5.OpModify && r.Problem == nil:
			var p n5.AppSessionContextUpdateDataPatch
			if err := json.Unmarshal(r.Patch, &p); err != nil || p.AscReqData == nil {
				return netip.Addr{}, false
			}

			ue, known := w.sessions[r.URI]

			return ue, known && p.AscReqData.McpttID == namespace && p.AscReqData.ResPrio == n5.Prio(int(level)+1)
		}
	}

	return netip.Addr{}, false
}

// TS 24.379 clause 10.1.1.4.7
// TS 24.379 clause 6.3.3.1.6
// TS 24.379 clause 6.3.3.1.10
// TS 24.229 clause 5.2.9.1
// TS 29.214 clause A.13.1
// TS 29.514 clause B.10.1
func TestMCPTTEmergencyUpgradeRaisesThePolicyPriority(t *testing.T) {
	forEachPolicy(t, func(t *testing.T, iface string) {
		s := newMCPTTPolicyScene(t, iface)
		users := []*mcUser{s.mcpttUser("alice", 0), s.mcpttUser("bob", 1), s.mcpttUser("carol", 2)}
		alice := users[0]
		w := &priorityWatch{s: s, iface: iface, sessions: map[string]netip.Addr{}}

		call, err := alice.Call(context.Background(), mustParseURI(t, mcGroup))
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { call.Leave(context.Background()) })

		alice.expect(t, client.EventEstablished)

		for _, u := range users[1:] {
			u.expect(t, client.EventIncoming, client.EventEstablished)
		}

		ues := []netip.Addr{ueAddr(0, false), ueAddr(1, false), ueAddr(2, false)}

		alice.setEmergency(t, call, true)
		w.await(ues, sip.ResourcePriorityMCPTTP, 15)

		for _, u := range users[1:] {
			u.reinvited(t, true)
		}

		alice.setEmergency(t, call, false)
		w.await(ues, sip.ResourcePriorityMCPTTQ, 0)

		for _, u := range users[1:] {
			u.reinvited(t, false)
		}

		call.Leave(context.Background())

		for _, u := range users {
			u.expect(t, client.EventEnded)
		}
	})
}
