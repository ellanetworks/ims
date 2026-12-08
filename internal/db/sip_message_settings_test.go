package db

import (
	"errors"
	"testing"

	"github.com/ellanetworks/ims/internal/settings"
)

func TestSIPMessageSettings(t *testing.T) {
	d := openTestDB(t)

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if got.SIPMessages != settings.DefaultSIPMessages() {
		t.Fatalf("SIP messages = %+v, want the defaults %+v", got.SIPMessages, settings.DefaultSIPMessages())
	}

	want := settings.SIPMessages{Enabled: false, RetentionDays: 7, MaxSizeGB: 50}
	if err := d.UpdateSIPMessages(t.Context(), want); err != nil {
		t.Fatal(err)
	}

	if got, err = d.GetSettings(t.Context()); err != nil || got.SIPMessages != want {
		t.Fatalf("SIP messages = %+v, %v, want %+v", got.SIPMessages, err, want)
	}
}

func TestSIPMessageSettingsBeforeMigration(t *testing.T) {
	d := openBaselineDB(t)
	migrateTo(t, d, sipMessagesSchema-1)

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if got.SIPMessages != settings.DefaultSIPMessages() {
		t.Fatalf("SIP messages = %+v, want the defaults", got.SIPMessages)
	}

	m := settings.SIPMessages{Enabled: false, RetentionDays: 2, MaxSizeGB: 10}
	if err := d.UpdateSIPMessages(t.Context(), m); !errors.Is(err, ErrUpgradePending) {
		t.Fatalf("UpdateSIPMessages at schema %d = %v, want ErrUpgradePending", d.Schema(), err)
	}

	migrateAll(t, d)

	if err := d.UpdateSIPMessages(t.Context(), m); err != nil {
		t.Fatalf("UpdateSIPMessages after the migration: %v", err)
	}
}
