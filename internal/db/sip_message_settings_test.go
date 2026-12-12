package db

import (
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

	want := settings.SIPMessages{Enabled: false, RetentionDays: 7}
	if err := d.UpdateSIPMessages(t.Context(), want); err != nil {
		t.Fatal(err)
	}

	if got, err = d.GetSettings(t.Context()); err != nil || got.SIPMessages != want {
		t.Fatalf("SIP messages = %+v, %v, want %+v", got.SIPMessages, err, want)
	}
}
