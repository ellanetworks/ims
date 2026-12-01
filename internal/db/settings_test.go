package db

import (
	"errors"
	"reflect"
	"testing"

	"github.com/ellanetworks/ims/internal/settings"
)

func TestDefaultSettings(t *testing.T) {
	d := openTestDB(t)

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	want := settings.Operator{
		MCC: "001", MNC: "01",
		Numbering: settings.Numbering{CountryCode: "1", NationalPrefix: "1", InternationalPrefix: "011", MinNationalDigits: 7},
	}
	if got.Operator != want {
		t.Fatalf("operator = %+v, want %+v", got.Operator, want)
	}

	if len(got.Peers) != 0 || got.Policy != (settings.Policy{Interface: settings.PolicyRx}) {
		t.Fatalf("peers and policy = %+v, %+v; want no peers and rx", got.Peers, got.Policy)
	}

	if got.CallRecords != (settings.CallRecords{RetentionDays: 90, EmergencyRetentionDays: settings.DefaultEmergencyRetentionDays}) {
		t.Fatalf("call records = %+v, want a retention of 90 days", got.CallRecords)
	}

	if err := got.Validate(); err != nil {
		t.Fatalf("the default settings are invalid: %v", err)
	}
}

func TestUpdateOperator(t *testing.T) {
	d := openTestDB(t)

	o := settings.Operator{
		MCC: "208", MNC: "10", Domain: "ims.example.com",
		Numbering: settings.Numbering{CountryCode: "33", NationalPrefix: "0", InternationalPrefix: "00", MinNationalDigits: 9},
	}

	if err := d.UpdateOperator(t.Context(), o); err != nil {
		t.Fatalf("UpdateOperator: %v", err)
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if got.Operator != o {
		t.Fatalf("operator = %+v, want %+v", got.Operator, o)
	}
}

func TestPeers(t *testing.T) {
	d := openTestDB(t)

	hss := settings.Peer{
		ID: "0192a000-0000-7000-8000-000000000001", Host: "hss.example.org",
		Address: "2001:db8::10", Port: 3868, Transport: settings.TransportTCP,
		Applications: []settings.Application{settings.ApplicationCx}, Priority: 10,
	}
	pcrf := settings.Peer{
		ID: "0192a000-0000-7000-8000-000000000002", Host: "pcrf.example.org",
		Address: "10.0.0.11", Port: 3869, Transport: settings.TransportSCTP,
		Applications: []settings.Application{settings.ApplicationCx, settings.ApplicationRx}, Priority: 0,
	}
	smsc := settings.Peer{
		ID: "0192a000-0000-7000-8000-000000000003", Host: "smsc.example.org",
		Address: "10.0.0.12", Port: 3868, Transport: settings.TransportSCTP,
		Applications: []settings.Application{settings.ApplicationSGd}, Priority: 10,
	}

	for _, p := range []settings.Peer{pcrf, hss, smsc} {
		if err := d.CreatePeer(t.Context(), p); err != nil {
			t.Fatalf("CreatePeer: %v", err)
		}
	}

	pcrf.Applications = []settings.Application{settings.ApplicationRx}
	pcrf.Priority = 65535

	if err := d.UpdatePeer(t.Context(), pcrf); err != nil {
		t.Fatalf("UpdatePeer: %v", err)
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if want := []settings.Peer{hss, pcrf, smsc}; !reflect.DeepEqual(got.Peers, want) {
		t.Fatalf("peers = %+v, want %+v in the order of their IDs", got.Peers, want)
	}

	if err := d.DeletePeer(t.Context(), hss.ID); err != nil {
		t.Fatalf("DeletePeer: %v", err)
	}

	if err := d.DeletePeer(t.Context(), hss.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeletePeer = %v, want %v", err, ErrNotFound)
	}

	if err := d.UpdatePeer(t.Context(), hss); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdatePeer of a deleted peer = %v, want %v", err, ErrNotFound)
	}
}

func TestPeersWithoutHost(t *testing.T) {
	d := openTestDB(t)

	peer := func(id, host string) settings.Peer {
		return settings.Peer{
			ID: id, Host: host, Address: "10.0.0.1" + id[len(id)-1:], Port: 3868, Transport: settings.TransportTCP,
			Applications: []settings.Application{settings.ApplicationCx}, Priority: 10,
		}
	}

	for _, p := range []settings.Peer{
		peer("0192a000-0000-7000-8000-000000000001", ""),
		peer("0192a000-0000-7000-8000-000000000002", ""),
		peer("0192a000-0000-7000-8000-000000000003", "hss.example.org"),
	} {
		if err := d.CreatePeer(t.Context(), p); err != nil {
			t.Fatalf("CreatePeer(%q): %v", p.Host, err)
		}
	}

	if err := d.CreatePeer(t.Context(), peer("0192a000-0000-7000-8000-000000000004", "HSS.example.org")); err == nil {
		t.Fatal("a second peer with the same host was stored")
	}
}

func TestRoutes(t *testing.T) {
	d := openTestDB(t)

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	want := []settings.Route{
		{Application: settings.ApplicationCx},
		{Application: settings.ApplicationRx},
		{Application: settings.ApplicationSh},
		{Application: settings.ApplicationS6c},
	}
	if !reflect.DeepEqual(got.Routes, want) {
		t.Fatalf("routes = %+v, want %+v: the default realms", got.Routes, want)
	}

	rx := settings.Route{Application: settings.ApplicationRx, Realm: "epc.example.org"}
	if err := d.UpdateRoute(t.Context(), rx); err != nil {
		t.Fatalf("UpdateRoute: %v", err)
	}

	if got, _ = d.GetSettings(t.Context()); !reflect.DeepEqual(got.Routes, []settings.Route{want[0], rx, want[2], want[3]}) {
		t.Fatalf("routes = %+v after the update", got.Routes)
	}

	if err := d.UpdateRoute(t.Context(), settings.Route{Application: "gx"}); err == nil {
		t.Fatal("UpdateRoute of an unknown application succeeded")
	}
}

func TestUpdatePolicy(t *testing.T) {
	d := openTestDB(t)

	p := settings.Policy{Interface: settings.PolicyN5, PCFURI: "https://pcf.example.org:7777"}
	if err := d.UpdatePolicy(t.Context(), p); err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if got.Policy != p {
		t.Fatalf("policy = %+v, want %+v", got.Policy, p)
	}
}

func TestUpdateCallRecords(t *testing.T) {
	d := openTestDB(t)

	c := settings.CallRecords{RetentionDays: 30, EmergencyRetentionDays: 730}
	if err := d.UpdateCallRecords(t.Context(), c); err != nil {
		t.Fatalf("UpdateCallRecords: %v", err)
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if got.CallRecords != c {
		t.Fatalf("call records = %+v, want %+v", got.CallRecords, c)
	}
}

func TestPeerCannotTakeAMemberHost(t *testing.T) {
	d := openTestDB(t)
	ctx := t.Context()

	if err := d.RegisterMember(ctx, Member{
		NodeID: "0192a000-0000-7000-8000-0000000000aa", Address: "10.0.0.1:7000", Version: "test", SchemaVersion: 1,
		DiameterLabel: "ims-a",
	}); err != nil {
		t.Fatal(err)
	}

	s, err := d.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}

	p := settings.Peer{
		ID: "0192a000-0000-7000-8000-000000000001", Host: s.Operator.DiameterHost("ims-a"), Address: "10.0.0.10",
		Port: 3868, Transport: settings.TransportTCP, Applications: []settings.Application{settings.ApplicationCx},
		Priority: 10,
	}

	if err := d.CreatePeer(ctx, p); !errors.Is(err, settings.ErrConflict) {
		t.Fatalf("CreatePeer with a member's host = %v, want a conflict", err)
	}
}
