package db

import (
	"errors"
	"reflect"
	"testing"

	"github.com/ellanetworks/ims/internal/settings"
)

func TestEmergencyDefaultsMatchTheMigration(t *testing.T) {
	d := openTestDB(t)

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if want := settings.DefaultEmergency(); !reflect.DeepEqual(got.Emergency, want) {
		t.Fatalf("emergency = %+v, want the defaults %+v", got.Emergency, want)
	}
}

func TestEmergencyBeforeMigration(t *testing.T) {
	d := openBaselineDB(t)
	migrateTo(t, d, emergencySchema-1)

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if want := settings.DefaultEmergency(); !reflect.DeepEqual(got.Emergency, want) {
		t.Fatalf("emergency = %+v, want the defaults %+v", got.Emergency, want)
	}

	e := settings.DefaultEmergency()
	e.Enabled = true
	e.Provider = settings.ProviderInfo{Name: "Example Mobile", Contact: "tel:+15550100", Languages: []string{"en"}}

	if err := d.UpdateEmergency(t.Context(), e); !errors.Is(err, ErrUpgradePending) {
		t.Fatalf("UpdateEmergency at schema %d = %v, want ErrUpgradePending", d.Schema(), err)
	}

	psap := testPSAPTrunk()
	if err := d.CreateTrunk(t.Context(), psap); !errors.Is(err, ErrUpgradePending) {
		t.Fatalf("CreateTrunk of an emergency trunk at schema %d = %v, want ErrUpgradePending", d.Schema(), err)
	}

	migrateAll(t, d)
	readyForEmergency(t, d)

	if err := d.UpdateEmergency(t.Context(), e); err != nil {
		t.Fatalf("UpdateEmergency after the migration: %v", err)
	}
}

func testPSAPTrunk() settings.Trunk {
	return settings.Trunk{
		ID: "0192a000-0000-7000-8000-000000000091", Name: "PSAP",
		Addresses: []settings.TrunkAddress{{Host: "psap.example.org", Transport: settings.SIPTransportTCP}},
		Domain:    "psap.example.org", Trusted: true, Enabled: true, Emergency: true,
	}
}

func readyForEmergency(t *testing.T, d *DB) {
	t.Helper()

	if err := d.CreateTrunk(t.Context(), testPSAPTrunk()); err != nil {
		t.Fatalf("CreateTrunk: %v", err)
	}

	r := settings.EmergencyRoute{
		ID: "0192a000-0000-7000-8000-000000000092", Name: "Default", Trunks: []string{testPSAPTrunk().ID},
	}

	if err := d.CreateEmergencyRoute(t.Context(), r); err != nil {
		t.Fatalf("CreateEmergencyRoute: %v", err)
	}
}

func TestUpdateEmergency(t *testing.T) {
	d := openTestDB(t)
	readyForEmergency(t, d)

	e := settings.Emergency{
		Enabled: true,
		Provider: settings.ProviderInfo{
			Name: "Example Mobile", ID: "urn:nena:companyid:EXMPL", IDSeries: settings.ProviderIDSeriesNENA,
			Contact: "tel:+15550100", Languages: []string{"en", "es"},
		},
		Reason:      "Call 999 from a mobile network",
		ServiceURNs: []string{settings.SOSURN + ".police", settings.SOSURN, settings.SOSURN + ".fire"},
		Numbers: []settings.EmergencyNumber{
			{Number: "999", ServiceURN: settings.SOSURN, Action: settings.EmergencyAccept},
			{Number: "112", ServiceURN: settings.SOSURN, Action: settings.EmergencyAccept},
			{Number: "101", ServiceURN: settings.SOSURN + ".police", Action: settings.EmergencyAlternativeService},
		},
	}

	if err := d.UpdateEmergency(t.Context(), e); err != nil {
		t.Fatalf("UpdateEmergency: %v", err)
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if !reflect.DeepEqual(got.Emergency, e) {
		t.Fatalf("emergency = %+v, want %+v", got.Emergency, e)
	}

	e.Numbers, e.ServiceURNs = nil, []string{settings.SOSURN}

	if err := d.UpdateEmergency(t.Context(), e); err != nil {
		t.Fatalf("UpdateEmergency without numbers: %v", err)
	}

	if got, err = d.GetSettings(t.Context()); err != nil || len(got.Emergency.Numbers) != 0 ||
		!reflect.DeepEqual(got.Emergency.ServiceURNs, e.ServiceURNs) {
		t.Fatalf("emergency = %+v, %v, want no numbers and only %s", got.Emergency, err, settings.SOSURN)
	}
}

func TestUpdateEmergencyRejectsInvalid(t *testing.T) {
	d := openTestDB(t)

	unlisted := settings.DefaultEmergency()
	unlisted.Numbers[0].ServiceURN = settings.SOSURN + ".coast"

	if err := d.UpdateEmergency(t.Context(), unlisted); !errors.Is(err, ErrConstraintForeignKey) {
		t.Fatalf("UpdateEmergency to an unlisted URN = %v, want ErrConstraintForeignKey", err)
	}

	noSOS := settings.DefaultEmergency()
	noSOS.ServiceURNs, noSOS.Numbers = noSOS.ServiceURNs[1:], nil

	if err := d.UpdateEmergency(t.Context(), noSOS); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("UpdateEmergency without %s = %v, want ErrInvalid", settings.SOSURN, err)
	}

	badAction := settings.DefaultEmergency()
	badAction.Numbers[0].Action = "reject"

	if err := d.UpdateEmergency(t.Context(), badAction); !errors.Is(err, ErrConstraintCheck) {
		t.Fatalf("UpdateEmergency with a bad action = %v, want ErrConstraintCheck", err)
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if want := settings.DefaultEmergency(); !reflect.DeepEqual(got.Emergency, want) {
		t.Fatalf("emergency = %+v, want it unchanged", got.Emergency)
	}
}
