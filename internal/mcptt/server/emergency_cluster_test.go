package server_test

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/mcptt"
	"github.com/ellanetworks/ims/mcptt/client"
)

func emergencyNodes(t *testing.T) (*twoNodeWorld, *db.DB) {
	t.Helper()

	const (
		nodeA = "0192a000-0000-7000-8000-0000000000aa"
		nodeB = "0192a000-0000-7000-8000-0000000000bb"
	)

	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "ims.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = d.Close() })

	for v := d.Schema() + 1; v <= db.SchemaVersion(); v++ {
		if err := d.Migrate(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}

	for i, id := range []string{nodeA, nodeB} {
		if err := d.RegisterMember(t.Context(), db.Member{
			NodeID: id, Address: []string{"10.0.0.1:7000", "10.0.0.2:7000"}[i], Version: "test", SchemaVersion: 1,
			DiameterLabel: []string{"ims-a", "ims-b"}[i],
		}); err != nil {
			t.Fatal(err)
		}
	}

	sh := &shared{addrs: map[string]netip.AddrPort{}}
	sa, sb := &mcptt.Shared{DB: d, Node: nodeA}, &mcptt.Shared{DB: d, Node: nodeB}

	return newTwoNodeWorldOf(t, sh, &dbNode{Shared: sa, addrs: sh}, &dbNode{Shared: sb, addrs: sh}), d
}

func leaveAll(w *twoNodeWorld, users ...*imsUser) {
	for _, u := range users {
		for _, e := range u.take() {
			if e.Kind == client.EventIncoming || e.Kind == client.EventEstablished {
				e.Call.Leave(context.Background())
			}
		}
	}

	w.n.Quiesce()
}

// TS 24.379 annex G.2
// TS 24.379 clause 10.1.1.4.2
func TestEmergencyAcrossNodesThroughTheDatabase(t *testing.T) {
	w, d := emergencyNodes(t)
	alice, bob, carol := w.a.users["alice"], w.b.users["bob"], w.b.users["carol"]
	fire := mustURI(t, fire)

	if _, err := bob.Call(context.Background(), fire, client.Emergency(), client.ResourcePriority(emergencyRP)); err != nil {
		t.Fatal(err)
	}

	w.n.Quiesce()

	if res := event(bob.expect(t, "established"), client.EventEstablished).Response; res.StatusCode != 200 {
		t.Fatalf("bob's emergency call %d", res.StatusCode)
	}

	p, err := d.MCPTTGroupPriority(t.Context(), fire)
	if err != nil || len(p.EmergencyBy) != 1 || p.EmergencyBy[0] != bob.id {
		t.Fatalf("stored emergency %+v, %v", p, err)
	}

	bob.mu.Lock()
	bob.events = nil
	bob.mu.Unlock()
	leaveAll(w, alice, carol)

	invites := carol.recordInvites()

	if _, err := alice.Call(context.Background(), fire); err != nil {
		t.Fatal(err)
	}

	w.n.Quiesce()

	if res := event(alice.expect(t, "established"), client.EventEstablished).Response; priorityOf(res) != emergencyRP.String() {
		t.Errorf("alice's 200 Resource-Priority %q", priorityOf(res))
	}

	if len(*invites) != 1 || priorityOf((*invites)[0]) != emergencyRP.String() {
		t.Errorf("carol's INVITEs %d", len(*invites))
	}

	got, on, err := w.a.s.Calls().GroupPriority(context.Background(), fire)
	if err != nil || !on || len(got.By) != 1 || got.By[0].String() != bob.id || !got.Until.Equal(p.ExpiresAt) {
		t.Errorf("emergency on node A %+v, %v, %v", got, on, err)
	}

	leaveAll(w, alice, bob, carol)
}

// TS 24.379 clause 6.3.3.1.16
func TestEmergencyOfALostNodeExpires(t *testing.T) {
	w, d := emergencyNodes(t)
	alice, bob, carol := w.a.users["alice"], w.b.users["bob"], w.b.users["carol"]
	police := mustURI(t, police)
	until := w.n.Clock().Now().Add(-time.Minute)

	if err := d.PutMCPTTGroupPriority(t.Context(), db.MCPTTGroupPriority{
		Group: police.String(), NodeID: "lost", EmergencyBy: []string{bob.id}, StartedAt: until.Add(-time.Hour), ExpiresAt: until,
	}); err != nil {
		t.Fatal(err)
	}

	stored, err := d.MCPTTGroupPriority(t.Context(), police)
	if err != nil {
		t.Fatal(err)
	}

	w.b.s.Calls().ExpireOrphanPriority(police, stored.ExpiresAt.Add(time.Second))
	w.n.Quiesce()

	if _, err := d.MCPTTGroupPriority(t.Context(), police); err != nil {
		t.Fatalf("emergency cleared for a different time limit: %v", err)
	}

	w.b.s.Calls().ExpireOrphanPriority(police, stored.ExpiresAt)
	w.n.Quiesce()

	if _, err := d.MCPTTGroupPriority(t.Context(), police); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("emergency after the expiry: %v", err)
	}

	for _, u := range []*imsUser{alice, bob, carol} {
		ps := infos(u.take(), "MESSAGE")
		if len(ps) != 1 || flag(ps[0].EmergencyInd) != "false" {
			t.Errorf("%s: MESSAGEs %v", u.name, ps)
			continue
		}

		if g, _ := ps[0].CallingGroupID.URI(); g != police.String() {
			t.Errorf("%s: MESSAGE about %s", u.name, g)
		}
	}
}
