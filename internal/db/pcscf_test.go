package db

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"testing"
	"time"
)

func testPCSCFRegistration() PCSCFRegistration {
	return PCSCFRegistration{
		IMPI:           testIMPI,
		FlowToken:      "f1",
		Transport:      "UDP",
		Protected:      true,
		UEAddress:      netip.MustParseAddrPort("[2001:db8::1]:5100"),
		PCSCFAddress:   netip.MustParseAddr("2001:db8::10"),
		Contacts:       []string{"sip:ue@[2001:db8::1]:5100"},
		AssociatedURIs: []string{"sip:+15551230001@" + testDomain, "tel:+15551230001"},
		Sets: map[string][]string{
			"sip:+15551230001@" + testDomain: {"sip:+15551230001@" + testDomain, "tel:+15551230001"},
		},
		ServiceRoute: []string{"<sip:orig-1@scscf." + testDomain + ";lr>"},
		ExpiresAt:    testNow.Add(time.Hour),
	}
}

func TestPCSCFRegistrationLifecycle(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	want, err := d.SavePCSCFRegistration(ctx, testPCSCFRegistration())
	if err != nil {
		t.Fatalf("SavePCSCFRegistration: %v", err)
	}

	update := testPCSCFRegistration()
	update.ExpiresAt = testNow.Add(2 * time.Hour)
	update.AssociatedURIs = update.AssociatedURIs[:1]
	update.Policy = PolicySession{Endpoint: "pcrf", ID: "pcscf.ims;1;2", Ref: `["cGNyZi1zdGF0ZQ==","/wA="]`}
	update.SignallingLost = true

	got, err := d.SavePCSCFRegistration(ctx, update)
	if err != nil || got.ID != want.ID || got.Policy != update.Policy || !got.SignallingLost {
		t.Fatalf("SavePCSCFRegistration again = %+v, %v; want the same row with the policy session", got, err)
	}

	regs, err := d.ListPCSCFRegistrations(ctx)
	if err != nil || len(regs) != 1 || !reflect.DeepEqual(regs[0], got) {
		t.Fatalf("ListPCSCFRegistrations = %+v, %v; want %+v", regs, err, got)
	}

	update.Policy, update.SignallingLost = PolicySession{}, false

	if got, err = d.SavePCSCFRegistration(ctx, update); err != nil || got.Policy != (PolicySession{}) || got.SignallingLost {
		t.Fatalf("SavePCSCFRegistration cleared = %+v, %v; want no policy session", got, err)
	}

	if err := d.DeletePCSCFRegistration(ctx, got.ID); err != nil {
		t.Fatalf("DeletePCSCFRegistration: %v", err)
	}

	if err := d.DeletePCSCFRegistration(ctx, got.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeletePCSCFRegistration again err = %v, want ErrNotFound", err)
	}
}

func TestListPCSCFRegistrationsSkipsAndDeletesBadRows(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	good, err := d.SavePCSCFRegistration(ctx, testPCSCFRegistration())
	if err != nil {
		t.Fatalf("SavePCSCFRegistration: %v", err)
	}

	for i, row := range []struct{ ue, pcscf, contacts string }{
		{"invalid IP", "2001:db8::10", "[]"},
		{"2001:db8::3", "bogus", "[]"},
		{"2001:db8::4", "2001:db8::10", "{not json"},
	} {
		if _, err := d.local.ExecContext(ctx, `INSERT INTO pcscf_registrations (impi, flow_token, transport, protected,
			ue_address, ue_port, pcscf_address, contacts, associated_uris, sets, service_route, expires_at, signalling_lost)
			VALUES (?, ?, 'UDP', 0, ?, 5060, ?, ?, '[]', '{}', '[]', 0, 0)`,
			testIMPI, "bad"+string(rune('0'+i)), row.ue, row.pcscf, []byte(row.contacts)); err != nil {
			t.Fatalf("insert bad row %d: %v", i, err)
		}
	}

	regs, err := d.ListPCSCFRegistrations(ctx)
	if err != nil || len(regs) != 1 || !reflect.DeepEqual(regs[0], good) {
		t.Fatalf("ListPCSCFRegistrations = %+v, %v; want only %+v", regs, err, good)
	}

	var n int
	if err := d.local.QueryRowContext(ctx, `SELECT COUNT(*) FROM pcscf_registrations`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows left = %d, %v; want the bad rows deleted", n, err)
	}
}

func TestPCSCFSubscriptionLifecycle(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	s := PCSCFSubscription{
		IMPI: testIMPI, IMPU: "sip:+15551230001@" + testDomain, CallID: "c1", LocalTag: "t1",
		Version: -1, ExpiresAt: testNow.Add(time.Hour),
	}

	first, err := d.SavePCSCFSubscription(ctx, s)
	if err != nil {
		t.Fatalf("SavePCSCFSubscription: %v", err)
	}

	s.Dialog = []byte(`{}`)
	s.Version = 2

	second, err := d.SavePCSCFSubscription(ctx, s)
	if err != nil || second.ID != first.ID || second.Version != 2 || string(second.Dialog) != "{}" {
		t.Fatalf("SavePCSCFSubscription again = %+v, %v", second, err)
	}

	subs, err := d.ListPCSCFSubscriptions(ctx)
	if err != nil || len(subs) != 1 || !reflect.DeepEqual(subs[0], second) {
		t.Fatalf("ListPCSCFSubscriptions = %+v, %v", subs, err)
	}

	if err := d.DeletePCSCFSubscription(ctx, testIMPI); err != nil {
		t.Fatalf("DeletePCSCFSubscription: %v", err)
	}

	if err := d.DeletePCSCFSubscription(ctx, testIMPI); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeletePCSCFSubscription again err = %v, want ErrNotFound", err)
	}
}

func TestPCSCFRegistrationFlows(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	save := func(regID int64, token string) PCSCFRegistration {
		r := testPCSCFRegistration()
		r.FlowToken = token

		if regID != 0 {
			r.Instance, r.RegID = testInstance, regID
		}

		saved, err := d.SavePCSCFRegistration(ctx, r)
		if err != nil {
			t.Fatalf("SavePCSCFRegistration: %v", err)
		}

		return saved
	}

	plain, one, two := save(0, "f0"), save(1, "f1"), save(2, "f2")
	again := save(1, "f1b")

	if again.ID != one.ID || again.FlowToken != "f1b" {
		t.Fatalf("flow 1 saved again as %+v, want registration %d updated", again, one.ID)
	}

	regs, err := d.ListPCSCFRegistrations(ctx)
	if err != nil {
		t.Fatal(err)
	}

	got := map[int64]int64{}
	for _, r := range regs {
		got[r.ID] = r.RegID
	}

	if want := map[int64]int64{plain.ID: 0, one.ID: 1, two.ID: 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("registrations %v, want %v", got, want)
	}
}

func TestSecurityAssociationFlow(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	sa := SecurityAssociation{
		IMPI: testIMPI, State: SecurityAssociationEstablished, PCSCFAddress: netip.MustParseAddr("2001:db8::10"),
		UEAddress: netip.MustParseAddr("2001:db8::1"), Instance: testInstance, RegID: 3, ExpiresAt: testNow,
	}

	if _, err := d.SaveSecurityAssociation(ctx, sa); err != nil {
		t.Fatal(err)
	}

	got, err := d.ListSecurityAssociations(ctx)
	if err != nil || len(got) != 1 || got[0].Instance != testInstance || got[0].RegID != 3 {
		t.Fatalf("security associations %+v, %v", got, err)
	}
}

func TestPCSCFDialogLifecycle(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	dl := PCSCFDialog{
		IMPI: testIMPI, FlowToken: "f1", CallID: "c1", UETag: "ue", RemoteTag: "as",
		Route: []string{"sip:mo@scscf." + testDomain + ";lr"}, RemoteTarget: "sip:as." + testDomain, ICID: "icid",
		Usages:    map[string]time.Time{"reg": testNow.Add(time.Hour), "refer;id=2": testNow.Add(time.Minute)},
		ExpiresAt: testNow.Add(time.Hour),
	}

	first, err := d.SavePCSCFDialog(ctx, dl)
	if err != nil {
		t.Fatalf("SavePCSCFDialog: %v", err)
	}

	dl.ExpiresAt = testNow.Add(2 * time.Hour)
	dl.RemoteTarget = "sip:as2." + testDomain

	second, err := d.SavePCSCFDialog(ctx, dl)
	if err != nil || second.ID != first.ID || !second.ExpiresAt.Equal(dl.ExpiresAt) || second.RemoteTarget != dl.RemoteTarget {
		t.Fatalf("SavePCSCFDialog again = %+v, %v; want the same row with the new expiry", second, err)
	}

	other := dl
	other.RemoteTag, other.Route = "fork", nil

	forked, err := d.SavePCSCFDialog(ctx, other)
	if err != nil || forked.ID == first.ID || forked.Route == nil || len(forked.Route) != 0 {
		t.Fatalf("SavePCSCFDialog for a forked dialog = %+v, %v; want a new row with no route", forked, err)
	}

	dialogs, err := d.ListPCSCFDialogs(ctx)
	if err != nil || len(dialogs) != 2 || !reflect.DeepEqual(dialogs[0], second) || !reflect.DeepEqual(dialogs[1], forked) {
		t.Fatalf("ListPCSCFDialogs = %+v, %v", dialogs, err)
	}

	if err := d.DeletePCSCFDialog(ctx, first.ID); err != nil {
		t.Fatalf("DeletePCSCFDialog: %v", err)
	}

	if err := d.DeletePCSCFDialog(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeletePCSCFDialog again err = %v, want ErrNotFound", err)
	}

	if _, err := d.local.ExecContext(ctx, `UPDATE pcscf_dialogs SET route = 'not json' WHERE id = ?`, forked.ID); err != nil {
		t.Fatal(err)
	}

	if dialogs, err := d.ListPCSCFDialogs(ctx); err != nil || len(dialogs) != 0 {
		t.Fatalf("ListPCSCFDialogs with a bad row = %+v, %v; want it dropped", dialogs, err)
	}

	var n int
	if err := d.local.QueryRowContext(ctx, `SELECT COUNT(*) FROM pcscf_dialogs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows left = %d, %v; want the bad row deleted", n, err)
	}
}
