package db

import (
	"errors"
	"reflect"
	"testing"

	"github.com/ellanetworks/ims/internal/mcptt/settings"
)

func TestMCPTTSignIn(t *testing.T) {
	d := openTestDB(t)

	if got := getMCPTT(t, d).SignIn; !reflect.DeepEqual(got, settings.SignIn{}) {
		t.Fatalf("seed sign-in = %+v, want disabled and empty", got)
	}

	want := settings.SignIn{
		Enabled: true, Issuer: "https://idp.example.com/realms/mcx", ClientIDs: []string{"ella-mcptt", "dispatcher"},
		Audience: "ella-ims", CACertificate: "-----BEGIN CERTIFICATE-----",
	}
	if err := d.UpdateMCPTTSignIn(t.Context(), want); err != nil {
		t.Fatal(err)
	}

	if got := getMCPTT(t, d).SignIn; !reflect.DeepEqual(got, want) {
		t.Fatalf("sign-in = %+v, want %+v", got, want)
	}

	if err := d.UpdateMCPTTSignIn(t.Context(), settings.SignIn{}); err != nil {
		t.Fatal(err)
	}

	if got := getMCPTT(t, d).SignIn; !reflect.DeepEqual(got, settings.SignIn{}) {
		t.Fatalf("sign-in = %+v, want cleared", got)
	}
}

func TestMCPTTSignInBeforeMigration(t *testing.T) {
	d := openBaselineDB(t)
	migrateTo(t, d, mcpttSignInSchema-1)

	if got := getMCPTT(t, d).SignIn; !reflect.DeepEqual(got, settings.SignIn{}) {
		t.Fatalf("sign-in = %+v, want disabled", got)
	}

	s := settings.SignIn{Enabled: true, Issuer: "https://idp.example.com", ClientIDs: []string{"c"}, Audience: "a"}
	if err := d.UpdateMCPTTSignIn(t.Context(), s); !errors.Is(err, ErrUpgradePending) {
		t.Fatalf("UpdateMCPTTSignIn at schema %d = %v, want ErrUpgradePending", d.Schema(), err)
	}

	migrateAll(t, d)

	if err := d.UpdateMCPTTSignIn(t.Context(), s); err != nil {
		t.Fatalf("UpdateMCPTTSignIn after the migration: %v", err)
	}
}
