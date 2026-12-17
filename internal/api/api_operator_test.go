package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/ellanetworks/ims/internal/settings"
)

type memStore struct {
	err error
}

func (m *memStore) UpdateOperator(context.Context, settings.Operator) error { return m.err }

func (m *memStore) CreatePeer(context.Context, settings.Peer) error { return m.err }

func (m *memStore) UpdatePeer(context.Context, settings.Peer) error { return m.err }

func (m *memStore) DeletePeer(context.Context, string) error { return m.err }

func (m *memStore) UpdateRoute(context.Context, settings.Route) error { return m.err }

func (m *memStore) UpdatePolicy(context.Context, settings.Policy) error { return m.err }

func (m *memStore) UpdateCallRecords(context.Context, settings.CallRecords) error { return m.err }

func (m *memStore) UpdateSIPMessages(context.Context, settings.SIPMessages) error { return m.err }
func (m *memStore) UpdateIPSMGW(context.Context, settings.IPSMGW) error           { return m.err }

func (m *memStore) CreateTrunk(context.Context, settings.Trunk) error { return m.err }

func (m *memStore) UpdateTrunk(context.Context, settings.Trunk) error { return m.err }

func (m *memStore) DeleteTrunk(context.Context, string) error { return m.err }

func (m *memStore) CreateSIPRoute(context.Context, settings.SIPRoute) error { return m.err }

func (m *memStore) UpdateSIPRoute(context.Context, settings.SIPRoute) error { return m.err }

func (m *memStore) DeleteSIPRoute(context.Context, string) error { return m.err }

func (m *memStore) CreateSMSRoute(context.Context, settings.SMSRoute) error { return m.err }

func (m *memStore) UpdateSMSRoute(context.Context, settings.SMSRoute) error { return m.err }

func (m *memStore) DeleteSMSRoute(context.Context, string) error { return m.err }

func (m *memStore) UpdateEmergency(context.Context, settings.Emergency) error { return m.err }

func (m *memStore) CreateEmergencyRoute(context.Context, settings.EmergencyRoute) error { return m.err }

func (m *memStore) UpdateEmergencyRoute(context.Context, settings.EmergencyRoute) error { return m.err }

func (m *memStore) DeleteEmergencyRoute(context.Context, string) error { return m.err }

func (m *memStore) PutCellLocation(context.Context, settings.CellLocation) error { return m.err }

func (m *memStore) DeleteCellLocation(context.Context, string) error { return m.err }

func defaultSettings() settings.Settings {
	return settings.Settings{
		Operator: settings.Operator{
			MCC: "001", MNC: "01",
			Numbering: settings.Numbering{CountryCode: "1", NationalPrefix: "1", InternationalPrefix: "011", MinNationalDigits: 7},
		},
		Routes:      []settings.Route{{Application: settings.ApplicationCx}, {Application: settings.ApplicationRx}},
		Policy:      settings.Policy{Interface: settings.PolicyNone},
		CallRecords: settings.CallRecords{RetentionDays: 90, EmergencyRetentionDays: settings.DefaultEmergencyRetentionDays},
		SIPMessages: settings.DefaultSIPMessages(),
		Emergency:   settings.DefaultEmergency(),
	}
}

func newFakeSettings() *settings.Live {
	return settings.NewLive(&memStore{}, defaultSettings(), nil)
}

func operatorWithEcho(echo string) string {
	return `{"mcc": "208", "mnc": "10", "numbering": {"country_code": "33", "national_prefix": "0", "international_prefix": "00"}, "echo": ` + echo + `}`
}

var validOperator = operatorWithEcho(`{"enabled": false, "number": ""}`)

func serve(t *testing.T, cfg Config, method, path, body string) (int, []byte) {
	t.Helper()

	cfg.Logger = slog.New(slog.DiscardHandler)

	rec := httptest.NewRecorder()
	testHandler(t, cfg).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))

	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("%s %s: Content-Type = %q, want application/json", method, path, ct)
	}

	return rec.Code, rec.Body.Bytes()
}

func decodeResult[T any](t *testing.T, body []byte) T {
	t.Helper()

	var resp struct {
		Result T `json:"result"`
	}

	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&resp); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}

	return resp.Result
}

func decodeError(t *testing.T, body []byte) string {
	t.Helper()

	var resp ErrorResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}

	return resp.Error
}

func TestGetOperator(t *testing.T) {
	code, body := serve(t, Config{Settings: newFakeSettings()}, http.MethodGet, "/api/v1/operator", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}

	want := Operator{MCC: "001", MNC: "01", Numbering: Numbering{CountryCode: "1", NationalPrefix: "1", InternationalPrefix: "011", MinNationalDigits: 7}, Echo: &Echo{}}
	if got := decodeResult[Operator](t, body); !reflect.DeepEqual(got, want) {
		t.Fatalf("operator = %+v, want %+v", got, want)
	}
}

func TestUpdateOperator(t *testing.T) {
	s := newFakeSettings()

	code, body := serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator", validOperator)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}

	want := Operator{MCC: "208", MNC: "10", Numbering: Numbering{CountryCode: "33", NationalPrefix: "0", InternationalPrefix: "00", MinNationalDigits: 7}, Echo: &Echo{}}
	if got := decodeResult[Operator](t, body); !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %+v, want %+v", got, want)
	}

	if got := operatorResponse(s.Get().Operator); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored = %+v, want %+v", got, want)
	}
}

func TestUpdateOperatorMinNationalDigits(t *testing.T) {
	s := newFakeSettings()

	code, body := serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator",
		strings.Replace(validOperator, `"international_prefix": "00"`, `"international_prefix": "00", "min_national_digits": 0`, 1))
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}

	if got := decodeResult[Operator](t, body).Numbering.MinNationalDigits; got != 0 || s.Get().Operator.Numbering.MinNationalDigits != 0 {
		t.Fatalf("min_national_digits = %d, want 0 stored", got)
	}
}

func TestUpdateOperatorDomain(t *testing.T) {
	s := newFakeSettings()

	code, body := serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator",
		strings.Replace(validOperator, `"mnc": "10"`, `"mnc": "10", "domain": "IMS.Example.com."`, 1))
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}

	if got := decodeResult[Operator](t, body).Domain; got != "ims.example.com" || s.Get().Operator.Domain != "ims.example.com" {
		t.Fatalf("domain = %q, want ims.example.com stored", got)
	}

	code, body = serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator", validOperator)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}

	if got := s.Get().Operator.Domain; got != "" {
		t.Fatalf("domain = %q after a PUT without one, want it cleared", got)
	}
}

func TestUpdateOperatorWithoutPrefixes(t *testing.T) {
	code, body := serve(t, Config{Settings: newFakeSettings()}, http.MethodPut, "/api/v1/operator",
		`{"mcc": "208", "mnc": "10", "numbering": {"country_code": "33", "national_prefix": "", "international_prefix": ""}, "echo": {"enabled": false, "number": ""}}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}
}

func TestUpdateOperatorRejected(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"malformed", `{"mcc":`, "Invalid request data"},
		{"unknown field", `{"mcc": "001", "mnc": "01", "home_domain": "example.org", "numbering": {"country_code": "1"}}`, "Invalid request data"},
		{"short mcc", strings.Replace(validOperator, `"208"`, `"20"`, 1), "mcc must be 3 digits"},
		{"long mnc", strings.Replace(validOperator, `"10"`, `"1000"`, 1), "mnc must be 2 or 3 digits"},
		{"no numbering", `{"mcc": "208", "mnc": "10", "echo": {"enabled": false, "number": ""}}`, "numbering.country_code must be 1 to 3 digits, not starting with 0"},
		{"no echo", `{"mcc": "208", "mnc": "10", "numbering": {"country_code": "33"}}`, "echo is required"},
		{"long prefix", strings.Replace(validOperator, `"national_prefix": "0"`, `"national_prefix": "00000"`, 1), "numbering.national_prefix must be up to 4 digits"},
		{
			"min_national_digits too large",
			strings.Replace(validOperator, `"international_prefix": "00"`, `"international_prefix": "00", "min_national_digits": 16`, 1),
			"numbering.min_national_digits must be between 0 and 15",
		},
		{"same prefixes", strings.Replace(validOperator, `"national_prefix": "0"`, `"national_prefix": "00"`, 1), "numbering.national_prefix and numbering.international_prefix must differ"},
		{"one-label domain", strings.Replace(validOperator, `"mnc": "10"`, `"mnc": "10", "domain": "localhost"`, 1), "domain must have at least two labels"},
		{"IP address domain", strings.Replace(validOperator, `"mnc": "10"`, `"mnc": "10", "domain": "192.0.2.1"`, 1), "domain must be a domain name, not an IP address"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFakeSettings()
			before := s.Get()

			code, body := serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator", tt.body)
			if code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", code)
			}

			if got := decodeError(t, body); got != tt.want {
				t.Fatalf("error = %q, want %q", got, tt.want)
			}

			if s.Get().Operator != before.Operator {
				t.Fatalf("settings changed to %+v", s.Get())
			}
		})
	}
}

func TestUpdateOperatorStoreFailure(t *testing.T) {
	s := settings.NewLive(&memStore{err: errors.New("disk full")}, defaultSettings(), nil)

	code, body := serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator", validOperator)
	if code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", code)
	}

	if got := decodeError(t, body); got != "Failed to update operator" {
		t.Fatalf("error = %q", got)
	}
}

func TestUpdateOperatorEcho(t *testing.T) {
	s := newFakeSettings()

	code, body := serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator",
		operatorWithEcho(`{"enabled": true, "number": "+15550001234"}`))
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}

	want := Echo{Enabled: true, Number: "+15550001234"}
	if got := decodeResult[Operator](t, body).Echo; got == nil || *got != want {
		t.Fatalf("echo = %+v, want %+v", got, want)
	}

	if got := s.Get().Operator.Echo; got != (settings.Echo{Enabled: true, Number: "+15550001234"}) {
		t.Fatalf("stored echo = %+v", got)
	}

	without := `{"mcc": "208", "mnc": "10", "numbering": {"country_code": "33", "national_prefix": "0", "international_prefix": "00"}}`

	code, body = serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator", without)
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a PUT without echo: %s", code, body)
	}

	if got := decodeError(t, body); got != "echo is required" {
		t.Fatalf("error = %q", got)
	}

	if got := s.Get().Operator.Echo; got != (settings.Echo{Enabled: true, Number: "+15550001234"}) {
		t.Fatalf("echo = %+v after a rejected PUT, want it kept", got)
	}
}

func TestUpdateOperatorEchoRejected(t *testing.T) {
	tests := []struct {
		name, echo string
		code       int
		want       string
	}{
		{"no number", `{"enabled": true}`, http.StatusBadRequest, "echo.number is required when echo is enabled"},
		{"short number", `{"enabled": true, "number": "1"}`, http.StatusBadRequest, "echo.number must be 2 to 15 digits, optionally after a +"},
		{"emergency number", `{"enabled": true, "number": "112"}`, http.StatusConflict, "echo.number 112 is an emergency number"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFakeSettings()

			code, body := serve(t, Config{Settings: s}, http.MethodPut, "/api/v1/operator",
				operatorWithEcho(tt.echo))
			if code != tt.code {
				t.Fatalf("status = %d, want %d: %s", code, tt.code, body)
			}

			if got := decodeError(t, body); got != tt.want {
				t.Fatalf("error = %q, want %q", got, tt.want)
			}
		})
	}
}
