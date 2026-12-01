package api

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/settings"
)

const emergencyUK = `{"enabled": true, "reason": "Use a mobile network",
	"service_urns": ["urn:service:sos", "urn:service:sos.police"],
	"numbers": [{"number": "999", "service_urn": "urn:service:sos", "action": "accept"},
		{"number": "112", "service_urn": "urn:service:sos", "action": "accept"},
		{"number": "101", "service_urn": "urn:service:sos.police", "action": "alternative_service"}],
	"provider": {"name": "Example Mobile", "id": "", "id_series": "", "contact": "tel:+15550100", "languages": ["en"]}}`

func readyForEmergency() settings.Settings {
	s := defaultSettings()
	s.Trunks = []settings.Trunk{{
		ID: psapTrunkID, Name: "PSAP", Domain: "psap.example.org", Trusted: true, Enabled: true, Emergency: true,
		Addresses: []settings.TrunkAddress{{Host: "psap.example.org", Transport: settings.SIPTransportTCP}},
	}}
	s.EmergencyRoutes = []settings.EmergencyRoute{{
		ID: "0192a000-0000-7000-8000-000000000092", Name: "Default", Trunks: []string{psapTrunkID},
	}}
	s.Emergency.Provider = settings.ProviderInfo{Name: "Example Mobile", Contact: "tel:+15550100", Languages: []string{"en"}}

	return s
}

const psapTrunkID = "0192a000-0000-7000-8000-000000000091"

func TestEmergency(t *testing.T) {
	cfg := Config{Settings: settings.NewLive(&memStore{}, readyForEmergency(), nil)}

	code, body := serve(t, cfg, http.MethodGet, "/api/v1/emergency", "")
	if got := decodeResult[Emergency](t, body); code != http.StatusOK ||
		!reflect.DeepEqual(got, emergencyResponse(readyForEmergency().Emergency)) || got.Enabled {
		t.Fatalf("GET = %d %s, want the defaults", code, body)
	}

	code, body = serve(t, cfg, http.MethodPut, "/api/v1/emergency", emergencyUK)
	want := settings.Emergency{
		Enabled: true, Reason: "Use a mobile network",
		ServiceURNs: []string{settings.SOSURN, settings.SOSURN + ".police"},
		Numbers: []settings.EmergencyNumber{
			{Number: "999", ServiceURN: settings.SOSURN, Action: settings.EmergencyAccept},
			{Number: "112", ServiceURN: settings.SOSURN, Action: settings.EmergencyAccept},
			{Number: "101", ServiceURN: settings.SOSURN + ".police", Action: settings.EmergencyAlternativeService},
		},
		Provider: readyForEmergency().Emergency.Provider,
	}

	if got := decodeResult[Emergency](t, body); code != http.StatusOK || !reflect.DeepEqual(got, emergencyResponse(want)) ||
		!reflect.DeepEqual(cfg.Settings.Get().Emergency, want) {
		t.Fatalf("PUT = %d %s, want %+v", code, body, want)
	}

	code, body = serve(t, cfg, http.MethodPut, "/api/v1/emergency", `{"enabled": false, "reason": "No",
		"service_urns": ["urn:service:sos"], "numbers": [],
		"provider": {"name": "Example Mobile", "id": "", "id_series": "", "contact": "tel:+15550100", "languages": ["en"]}}`)
	if got := decodeResult[Emergency](t, body); code != http.StatusOK || got.Numbers == nil || len(got.Numbers) != 0 ||
		got.Provider == nil || got.Provider.Name != "Example Mobile" {
		t.Fatalf("PUT without numbers = %d %s, want an empty list and the provider", code, body)
	}
}

func TestEmergencyEnableNeedsADefaultRoute(t *testing.T) {
	cfg := Config{Settings: newFakeSettings()}

	if code, resp := serve(t, cfg, http.MethodPut, "/api/v1/emergency", emergencyUK); code != http.StatusConflict ||
		decodeError(t, resp) != "Emergency calls need a default emergency route" {
		t.Fatalf("PUT = %d %s, want 409", code, resp)
	}
}

func TestEmergencyInvalid(t *testing.T) {
	cfg := Config{Settings: newFakeSettings()}

	for body, want := range map[string]string{
		`{"reason": "", "service_urns": ["urn:service:sos"]}`: "emergency.reason must be 1 to 200 characters",
		`{"reason": "x", "service_urns": []}`:                 "emergency.service_urns must list urn:service:sos",
		`{"reason": "x", "service_urns": ["urn:service:sos"],
			"numbers": [{"number": "999", "service_urn": "urn:service:sos.fire", "action": "accept"}]}`: `emergency number 999 maps to "urn:service:sos.fire", which emergency.service_urns does not list`,
		`{"reason": "x", "service_urns": ["urn:service:sos"],
			"numbers": [{"number": "999", "service_urn": "urn:service:sos", "action": "reject"}]}`: "emergency number 999 must have the action accept or alternative_service",
		`{"reason": "x", "service_urns": ["urn:service:sos"], "presets": "uk"}`: "Invalid request data",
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
	cfg := Config{Settings: settings.NewLive(&memStore{err: db.ErrUpgradePending}, readyForEmergency(), nil)}

	if code, resp := serve(t, cfg, http.MethodPut, "/api/v1/emergency", emergencyUK); code != http.StatusServiceUnavailable ||
		decodeError(t, resp) != "The cluster has not been upgraded to support this yet" {
		t.Fatalf("PUT = %d %s, want 503", code, resp)
	}
}
