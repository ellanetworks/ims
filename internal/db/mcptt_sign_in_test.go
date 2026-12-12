package db

import (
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
