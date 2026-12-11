package db

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/mcptt/settings"
)

// TS 24.379 annex G.2
func TestMCPTTGroupPriority(t *testing.T) {
	d := openTestDB(t)
	ctx := t.Context()
	fire := mustURI(t, "sip:fire@mcptt.example.com")
	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	if _, err := d.MCPTTGroupPriority(ctx, fire); !errors.Is(err, ErrNotFound) {
		t.Fatalf("priority before any = %v", err)
	}

	want := MCPTTGroupPriority{
		Group: "sip:fire@mcptt.example.com", NodeID: nodeA, EmergencyBy: []string{"sip:alice@mcptt.example.com"},
		StartedAt: start, ExpiresAt: start.Add(10 * time.Minute),
	}

	if err := d.PutMCPTTGroupPriority(ctx, want); err != nil {
		t.Fatal(err)
	}

	got, err := d.MCPTTGroupPriority(ctx, mustURI(t, "sip:fire@MCPTT.example.com"))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("priority %+v, %v; want %+v", got, err, want)
	}

	want.EmergencyBy = append(want.EmergencyBy, "sip:bob@mcptt.example.com")
	want.NodeID = nodeB

	if err := d.PutMCPTTGroupPriority(ctx, want); err != nil {
		t.Fatal(err)
	}

	all, err := d.MCPTTGroupPriorities(ctx)
	if err != nil || len(all) != 1 || !reflect.DeepEqual(all[0], want) {
		t.Fatalf("priorities %+v, %v", all, err)
	}

	if err := d.DeleteMCPTTGroupPriority(ctx, fire); err != nil {
		t.Fatal(err)
	}

	if _, err := d.MCPTTGroupPriority(ctx, fire); !errors.Is(err, ErrNotFound) {
		t.Fatalf("priority after the delete = %v", err)
	}

	if err := d.PutMCPTTGroupPriority(ctx, MCPTTGroupPriority{Group: "fire"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("priority of a bad group = %v", err)
	}
}

func TestMCPTTEmergencySettings(t *testing.T) {
	d := openTestDB(t)

	want := mcpttExample()
	on := &want.ServiceConfiguration.OnNetwork
	on.EmergencyCall.GroupTimeLimit = ptr(10 * time.Minute)
	want.Users[0].AllowEmergencyGroupCall = true
	want.Users[1].AllowCancelGroupEmergency = true
	want.Groups[0].AllowEmergencyCall = true

	storeMCPTT(t, d, want)

	if got := getMCPTT(t, d); !reflect.DeepEqual(got, want) {
		t.Errorf("settings\n%+v\nwant\n%+v", got, want)
	}
}

func TestMCPTTEmergencyUpgradePending(t *testing.T) {
	d := openBaselineDB(t)
	migrateTo(t, d, mcpttEmergencySchema-1)
	ctx := t.Context()

	if _, err := d.MCPTTGroupPriority(ctx, mustURI(t, "sip:fire@mcptt.example.com")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("priority at schema %d = %v", d.Schema(), err)
	}

	if err := d.PutMCPTTGroupPriority(ctx, MCPTTGroupPriority{Group: "sip:fire@mcptt.example.com"}); !errors.Is(err, ErrUpgradePending) {
		t.Fatalf("put priority at schema %d = %v", d.Schema(), err)
	}

	c := settings.ServiceConfiguration{Domain: "example.com"}
	c.OnNetwork.EmergencyCall.GroupTimeLimit = ptr(time.Minute)

	if err := d.UpdateMCPTTServiceConfiguration(ctx, c); !errors.Is(err, ErrUpgradePending) {
		t.Fatalf("emergency service configuration at schema %d = %v", d.Schema(), err)
	}

	c.OnNetwork.EmergencyCall.GroupTimeLimit = ptr(settings.DefaultEmergencyGroupTimeLimit)

	if err := d.UpdateMCPTTServiceConfiguration(ctx, c); err != nil {
		t.Fatalf("default service configuration at schema %d = %v", d.Schema(), err)
	}

	if err := d.CreateMCPTTUser(ctx, settings.User{
		MCPTTUserID: "sip:a@example.com", IMPUs: []string{"sip:a@ims.example.com"}, AllowEmergencyGroupCall: true,
	}); !errors.Is(err, ErrUpgradePending) {
		t.Fatalf("emergency user at schema %d = %v", d.Schema(), err)
	}

	migrateAll(t, d)

	if got := getMCPTT(t, d).ServiceConfiguration.OnNetwork; got.EmergencyCall.GroupTimeLimit != nil {
		t.Errorf("migrated service configuration %+v", got)
	}
}
