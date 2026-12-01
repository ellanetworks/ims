package api

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/ellanetworks/ims/internal/settings"
)

func TestEmergencyRoutes(t *testing.T) {
	cfg := Config{Settings: settings.NewLive(&memStore{}, readyForEmergency(), nil)}

	code, body := serve(t, cfg, http.MethodPost, "/api/v1/emergency-routes", `{"name": "Office", "cell": {"rat": "nr", "mcc": "001", "mnc": "01", "cell_identity": "00000001a"},
		"trunks": ["`+psapTrunkID+`"], "request_uri": "urn"}`)
	if code != http.StatusCreated {
		t.Fatalf("POST = %d %s", code, body)
	}

	created := decodeResult[EmergencyRoute](t, body)
	if created.Cell.CellIdentity != "00000001A" {
		t.Fatalf("POST = %s, want the cell identity in capitals", body)
	}

	got, _ := cfg.Settings.Get().EmergencyRoute(created.ID)
	want := settings.EmergencyRoute{
		ID: created.ID, Name: "Office",
		Cell:   &settings.Cell{RAT: settings.RATNR, PLMN: settings.PLMN{MCC: "001", MNC: "01"}, Identity: "00000001A"},
		Trunks: []string{psapTrunkID}, RequestURI: settings.EmergencyRequestURN,
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("route = %+v, want %+v", got, want)
	}

	code, body = serve(t, cfg, http.MethodPut, "/api/v1/emergency-routes/"+created.ID, `{"name": "Office",
		"cell": {"rat": "eutra", "mcc": "001", "mnc": "01", "cell_identity": "00000ab"}, "trunks": ["`+psapTrunkID+`"],
		"request_uri": "urn"}`)
	if got := decodeResult[EmergencyRoute](t, body); code != http.StatusOK || got.Cell.CellIdentity != "00000AB" {
		t.Fatalf("PUT = %d %s, want the E-UTRAN cell", code, body)
	}

	code, body = serve(t, cfg, http.MethodGet, "/api/v1/emergency-routes", "")
	if got := decodeResult[EmergencyRouteList](t, body); code != http.StatusOK || len(got.Items) != 2 {
		t.Fatalf("GET = %d %s, want 2 routes", code, body)
	}

	if code, body = serve(t, cfg, http.MethodDelete, "/api/v1/emergency-routes/"+created.ID, ""); code != http.StatusOK {
		t.Fatalf("DELETE = %d %s", code, body)
	}

	if code, body = serve(t, cfg, http.MethodGet, "/api/v1/emergency-routes/"+created.ID, ""); code != http.StatusNotFound {
		t.Fatalf("GET of a deleted route = %d %s, want 404", code, body)
	}
}

func TestEmergencyRoutesInvalid(t *testing.T) {
	cfg := Config{Settings: settings.NewLive(&memStore{}, readyForEmergency(), nil)}

	for body, want := range map[string]struct {
		code int
		msg  string
	}{
		`{"name": "Default", "trunks": ["` + psapTrunkID + `"], "request_uri": "number", "number": "1"}`: {
			http.StatusConflict, "An emergency route already has name Default",
		},
		`{"name": "B", "trunks": ["` + psapTrunkID + `"], "request_uri": "number", "number": "1"}`: {
			http.StatusConflict, "Emergency route Default already covers the default route",
		},
		`{"name": "C", "trunks": ["` + psapTrunkID + `"], "request_uri": "number"}`: {
			http.StatusBadRequest, "number must be 1 to 15 digits, optionally after +, when request_uri is number",
		},
		`{"name": "D", "cell": {"rat": "nr", "mcc": "001", "mnc": "01", "cell_identity": "1"}, "trunks": ["` + psapTrunkID +
			`"], "request_uri": "urn"}`: {http.StatusBadRequest, "cell.cell_identity must be the 36-bit NR cell identity in 9 hexadecimal digits"},
		`{"name": "E", "cell": {"rat": "nr", "mcc": "001", "mnc": "01", "cell_identity": "000000001"}, "trunks": ["0192a000-0000-7000-8000-000000000099"],
			"request_uri": "urn"}`: {http.StatusBadRequest, "trunks lists 0192a000-0000-7000-8000-000000000099, which is not a SIP trunk"},
	} {
		if code, resp := serve(t, cfg, http.MethodPost, "/api/v1/emergency-routes", body); code != want.code ||
			decodeError(t, resp) != want.msg {
			t.Errorf("POST %s = %d %s, want %d %q", body, code, resp, want.code, want.msg)
		}
	}
}

func TestEmergencyTrunk(t *testing.T) {
	cfg := Config{Settings: newFakeSettings()}

	code, body := serve(t, cfg, http.MethodPost, "/api/v1/sip-trunks", `{"name": "PSAP", "addresses": [{"host":
		"psap.example.org", "transport": "tcp"}], "emergency": true}`)
	if code != http.StatusBadRequest || decodeError(t, body) != "emergency needs trusted" {
		t.Fatalf("POST untrusted = %d %s, want 400", code, body)
	}

	code, body = serve(t, cfg, http.MethodPost, "/api/v1/sip-trunks", `{"name": "PSAP", "addresses": [{"host":
		"psap.example.org", "transport": "tcp"}], "trusted": true, "emergency": true}`)
	if got := decodeResult[SIPTrunk](t, body); code != http.StatusCreated || !got.Emergency {
		t.Fatalf("POST = %d %s, want an emergency trunk", code, body)
	}
}
