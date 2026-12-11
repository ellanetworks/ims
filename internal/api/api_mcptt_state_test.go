package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeMCPTTState struct {
	regs  []MCPTTRegistration
	affs  []MCPTTAffiliation
	calls []MCPTTCall
	prio  map[string]MCPTTGroupPriority
	err   error
}

func (f fakeMCPTTState) GroupPriority(_ context.Context, group string) (MCPTTGroupPriority, error) {
	return f.prio[group], f.err
}

func (f fakeMCPTTState) Registrations() ([]MCPTTRegistration, error) { return f.regs, f.err }

func (f fakeMCPTTState) Affiliations() ([]MCPTTAffiliation, error) { return f.affs, f.err }

func (f fakeMCPTTState) Calls(context.Context) ([]MCPTTCall, error) { return f.calls, f.err }

func (f fakeMCPTTState) Call(_ context.Context, id string) (MCPTTCall, bool, error) {
	i := slices.IndexFunc(f.calls, func(c MCPTTCall) bool { return c.ID == id })
	if f.err != nil || i < 0 {
		return MCPTTCall{}, false, f.err
	}

	return f.calls[i], true, nil
}

func (e *mcpttEnv) withState(state MCPTTState) *mcpttEnv {
	e.h = testHandler(e.t, Config{MCPTT: e.live, MCPTTState: state, Logger: slog.New(slog.DiscardHandler)})
	return e
}

var t0 = time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)

func liveState() fakeMCPTTState {
	return fakeMCPTTState{
		regs: []MCPTTRegistration{
			{MCPTTID: "sip:bob@mcptt.example.com", ClientID: "b1", IMPU: "sip:bob@ims.example.com", Since: t0, Expires: t0.Add(time.Hour)},
			{MCPTTID: "sip:alice@mcptt.example.com", ClientID: "a2", IMPU: "sip:alice@ims.example.com", Since: t0, Expires: t0.Add(time.Hour)},
			{MCPTTID: "sip:alice@mcptt.example.com", ClientID: "a1", IMPU: "sip:alice@ims.example.com", Since: t0, Expires: t0.Add(time.Hour)},
		},
		affs: []MCPTTAffiliation{
			{MCPTTID: "sip:bob@mcptt.example.com", ClientID: "b1", GroupID: "sip:fire@mcptt.example.com", Status: "affiliating"},
			{MCPTTID: "sip:alice@mcptt.example.com", ClientID: "a1", GroupID: "sip:fire@mcptt.example.com", Status: "affiliated", Implicit: true},
		},
		calls: []MCPTTCall{
			{
				ID: "late", GroupID: "sip:fire@mcptt.example.com", Originator: "sip:bob@mcptt.example.com", Created: t0.Add(time.Minute),
				Participants: []MCPTTParticipant{{MCPTTID: "sip:bob@mcptt.example.com", Joined: true}},
			},
			{
				ID: "early", SessionID: "sip:mcptt-controlling@mcptt.example.com;gr=early", GroupID: "sip:police@mcptt.example.com",
				Originator: "sip:alice@mcptt.example.com", Created: t0, Started: t0.Add(time.Second), Ends: t0.Add(10 * time.Minute),
				Talker: "sip:alice@mcptt.example.com", TalkingSince: t0.Add(2 * time.Second),
				Participants: []MCPTTParticipant{
					{MCPTTID: "sip:alice@mcptt.example.com", Joined: true},
					{MCPTTID: "sip:carol@mcptt.example.com", Required: true, ReceiveOnly: true},
				},
			},
		},
	}
}

func TestMCPTTRegistrations(t *testing.T) {
	e := newMCPTTEnv(t).withState(liveState())

	var page mcpttPage[MCPTTRegistrationResponse]

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/registrations?mcptt_id=sip:alice@MCPTT.example.com&per_page=1&page=2", "", &page)

	want := MCPTTRegistrationResponse{
		MCPTTID: "sip:alice@mcptt.example.com", ClientID: "a2", IMPU: "sip:alice@ims.example.com", IMPUs: []string{},
		Since: "2026-10-25T12:00:00.000Z", ExpiresAt: "2026-10-25T13:00:00.000Z", Contacts: []string{},
	}
	if page.TotalCount != 2 || len(page.Items) != 1 || !reflect.DeepEqual(page.Items[0], want) {
		t.Errorf("page %+v", page)
	}
}

func TestMCPTTAffiliations(t *testing.T) {
	e := newMCPTTEnv(t).withState(liveState())
	e.provision()

	var page mcpttPage[MCPTTAffiliationResponse]

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/affiliations?group_id=sip:fire@mcptt.example.com", "", &page)

	want := []MCPTTAffiliationResponse{
		{MCPTTID: "sip:alice@mcptt.example.com", ClientID: "a1", GroupID: "sip:fire@mcptt.example.com", Status: "affiliated", Implicit: true},
		{MCPTTID: "sip:bob@mcptt.example.com", ClientID: "b1", GroupID: "sip:fire@mcptt.example.com", Status: "affiliating"},
	}
	if !reflect.DeepEqual(page.Items, want) {
		t.Errorf("affiliations %+v", page.Items)
	}

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/affiliations?group_id=sip:police@mcptt.example.com", "", &page)

	if page.TotalCount != 0 || page.Items == nil {
		t.Errorf("affiliations to police %+v", page)
	}
}

func TestMCPTTCalls(t *testing.T) {
	e := newMCPTTEnv(t).withState(liveState())

	var page mcpttPage[MCPTTCallResponse]

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/calls", "", &page)

	if len(page.Items) != 2 || page.Items[0].ID != "early" || page.Items[1].StartedAt != nil || page.Items[1].Talker != nil {
		t.Errorf("calls %+v", page.Items)
	}

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/calls?mcptt_id=sip:carol@mcptt.example.com", "", &page)

	if len(page.Items) != 1 || page.Items[0].ID != "early" {
		t.Errorf("calls of carol %+v", page.Items)
	}

	var c MCPTTCallResponse

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/calls/early", "", &c)

	started, ends := "2026-10-25T12:00:01.000Z", "2026-10-25T12:10:00.000Z"

	want := MCPTTCallResponse{
		ID: "early", SessionID: "sip:mcptt-controlling@mcptt.example.com;gr=early", GroupID: "sip:police@mcptt.example.com",
		Originator: "sip:alice@mcptt.example.com", CreatedAt: "2026-10-25T12:00:00.000Z", StartedAt: &started, EndsAt: &ends,
		Talker: &MCPTTTalkerResponse{MCPTTID: "sip:alice@mcptt.example.com", Since: "2026-10-25T12:00:02.000Z"},
		Participants: []MCPTTParticipantResponse{
			{MCPTTID: "sip:alice@mcptt.example.com", State: "joined"},
			{MCPTTID: "sip:carol@mcptt.example.com", State: "invited", Required: true, RecvOnly: true},
		},
		EmergencyBy: []string{},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("call\n%+v\nwant\n%+v", c, want)
	}

	e.fails(http.StatusNotFound, "GET", "/api/v1/mcptt/calls/gone", "", "call not found")
}

func TestMCPTTStateUnavailable(t *testing.T) {
	e := newMCPTTEnv(t).withState(fakeMCPTTState{err: errors.New("MCPTT is restarting")})
	e.provision()

	for _, path := range []string{
		"/api/v1/mcptt/registrations", "/api/v1/mcptt/affiliations", "/api/v1/mcptt/calls", "/api/v1/mcptt/calls/x",
		"/api/v1/mcptt/groups", "/api/v1/mcptt/groups/sip:fire@mcptt.example.com",
	} {
		e.fails(http.StatusServiceUnavailable, "GET", path, "", "MCPTT is unavailable")
	}
}

func TestMCPTTGroupEmergency(t *testing.T) {
	st := liveState()
	st.prio = map[string]MCPTTGroupPriority{"sip:fire@mcptt.example.com": {
		Emergency: true, EmergencyBy: []string{"sip:alice@mcptt.example.com"}, Until: t0.Add(time.Hour),
	}}

	e := newMCPTTEnv(t).withState(st)
	e.provision()
	e.ok(http.StatusCreated, "POST", "/api/v1/mcptt/groups", `{"group_id": "sip:police@mcptt.example.com", "maximum_duration_ms": 600000}`, nil)

	var g MCPTTGroup

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/groups/sip:fire@mcptt.example.com", "", &g)

	if until := "2026-10-25T13:00:00.000Z"; !g.Emergency || !slices.Equal(g.EmergencyBy, []string{"sip:alice@mcptt.example.com"}) ||
		g.EmergencyUntil == nil || *g.EmergencyUntil != until {
		t.Errorf("group %+v", g)
	}

	var gs MCPTTGroups

	e.ok(http.StatusOK, "GET", "/api/v1/mcptt/groups", "", &gs)

	for _, g := range gs.Items {
		if on := g.GroupID == "sip:fire@mcptt.example.com"; g.Emergency != on || (len(g.EmergencyBy) > 0) != on || (g.EmergencyUntil != nil) != on {
			t.Errorf("listed group %+v", g)
		}
	}

	code, res := e.do("GET", "/api/v1/mcptt/groups/sip:police@mcptt.example.com", "")
	if code != http.StatusOK || !strings.Contains(string(res), `"emergency":false`) || strings.Contains(string(res), "emergency_by") ||
		strings.Contains(string(res), "emergency_until") {
		t.Errorf("group not in emergency: %d %s", code, res)
	}
}
