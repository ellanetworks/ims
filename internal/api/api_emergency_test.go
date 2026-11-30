package api

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/settings"
)

const emergencyUK = `{"enabled": true, "reason": "Use a mobile network", "registration_expires": 7200,
	"service_urns": ["urn:service:sos", "urn:service:sos.police"],
	"numbers": [{"number": "999", "service_urn": "urn:service:sos", "action": "accept"},
		{"number": "112", "service_urn": "urn:service:sos", "action": "accept"},
		{"number": "101", "service_urn": "urn:service:sos.police", "action": "alternative_service"}]}`

func TestEmergency(t *testing.T) {
	cfg := Config{Settings: newFakeSettings()}

	code, body := serve(t, cfg, http.MethodGet, "/api/v1/emergency", "")
	if got := decodeResult[Emergency](t, body); code != http.StatusOK ||
		!reflect.DeepEqual(got, emergencyResponse(settings.DefaultEmergency())) || got.Enabled {
		t.Fatalf("GET = %d %s, want the defaults", code, body)
	}

	code, body = serve(t, cfg, http.MethodPut, "/api/v1/emergency", emergencyUK)
	want := settings.Emergency{
		Enabled: true, Reason: "Use a mobile network", RegistrationExpires: 7200,
		ServiceURNs: []string{settings.SOSURN, settings.SOSURN + ".police"},
		Numbers: []settings.EmergencyNumber{
			{Number: "999", ServiceURN: settings.SOSURN, Action: settings.EmergencyAccept},
			{Number: "112", ServiceURN: settings.SOSURN, Action: settings.EmergencyAccept},
			{Number: "101", ServiceURN: settings.SOSURN + ".police", Action: settings.EmergencyAlternativeService},
		},
	}

	if got := decodeResult[Emergency](t, body); code != http.StatusOK || !reflect.DeepEqual(got, emergencyResponse(want)) ||
		!reflect.DeepEqual(cfg.Settings.Get().Emergency, want) {
		t.Fatalf("PUT = %d %s, want %+v", code, body, want)
	}

	code, body = serve(t, cfg, http.MethodPut, "/api/v1/emergency", `{"enabled": false, "reason": "No", "registration_expires": 300,
		"service_urns": ["urn:service:sos"], "numbers": []}`)
	if got := decodeResult[Emergency](t, body); code != http.StatusOK || got.Numbers == nil || len(got.Numbers) != 0 {
		t.Fatalf("PUT without numbers = %d %s, want an empty list", code, body)
	}
}

func TestEmergencyInvalid(t *testing.T) {
	cfg := Config{Settings: newFakeSettings()}

	for body, want := range map[string]string{
		`{"reason": "", "registration_expires": 3600, "service_urns": ["urn:service:sos"]}`: "emergency.reason must be 1 to 200 characters",
		`{"reason": "x", "registration_expires": 60, "service_urns": ["urn:service:sos"]}`:  "emergency.registration_expires must be 300 to 86400 seconds",
		`{"reason": "x", "registration_expires": 3600, "service_urns": []}`:                 "emergency.service_urns must list urn:service:sos",
		`{"reason": "x", "registration_expires": 3600, "service_urns": ["urn:service:sos"],
			"numbers": [{"number": "999", "service_urn": "urn:service:sos.fire", "action": "accept"}]}`: `emergency number 999 maps to "urn:service:sos.fire", which emergency.service_urns does not list`,
		`{"reason": "x", "registration_expires": 3600, "service_urns": ["urn:service:sos"],
			"numbers": [{"number": "999", "service_urn": "urn:service:sos", "action": "reject"}]}`: "emergency number 999 must have the action accept or alternative_service",
		`{"reason": "x", "registration_expires": 3600, "service_urns": ["urn:service:sos"], "presets": "uk"}`: "Invalid request data",
	} {
		if code, resp := serve(t, cfg, http.MethodPut, "/api/v1/emergency", body); code != http.StatusBadRequest ||
			decodeError(t, resp) != want {
			t.Errorf("PUT %s = %d %s, want 400 %q", body, code, resp, want)
		}
	}

	if got := cfg.Settings.Get().Emergency; !reflect.DeepEqual(got, settings.DefaultEmergency()) {
		t.Fatalf("emergency = %+v, want it unchanged", got)
	}
}

func TestEmergencyUpgradePending(t *testing.T) {
	cfg := Config{Settings: settings.NewLive(&memStore{err: db.ErrUpgradePending}, defaultSettings(), nil)}

	if code, resp := serve(t, cfg, http.MethodPut, "/api/v1/emergency", emergencyUK); code != http.StatusServiceUnavailable ||
		decodeError(t, resp) != "The cluster has not been upgraded to support this yet" {
		t.Fatalf("PUT = %d %s, want 503", code, resp)
	}
}
