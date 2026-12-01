package api

import (
	"net/http"
	"testing"
	"time"
)

const cellLocationJSON = `{"cell": {"rat": "eutra", "mcc": "310", "mnc": "410", "cell_identity": "019c501"},
	"latitude": 45.5019, "longitude": -73.5674, "radius_m": 40,
	"civic_address": {"country": "CA", "A1": "QC", "A3": "Montreal", "RD": "Rue Sainte-Catherine", "HNO": "1000",
	"FLR": "3"}, "civic_validated_at": "2026-11-02T10:00:00-05:00"}`

func TestCellLocations(t *testing.T) {
	cfg := Config{Settings: newFakeSettings()}

	code, body := serve(t, cfg, http.MethodPost, "/api/v1/cell-locations", cellLocationJSON)
	if code != http.StatusCreated {
		t.Fatalf("POST = %d %s", code, body)
	}

	created := decodeResult[CellLocation](t, body)
	if created.Cell.CellIdentity != "019C501" || created.UpdatedAt.IsZero() ||
		!created.CivicValidatedAt.Equal(time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)) {
		t.Fatalf("POST = %s, want the location as sent, from the API", body)
	}

	if code, body = serve(t, cfg, http.MethodPost, "/api/v1/cell-locations", cellLocationJSON); code != http.StatusConflict {
		t.Fatalf("POST of the same cell = %d %s, want 409", code, body)
	}

	code, body = serve(t, cfg, http.MethodPut, "/api/v1/cell-locations/"+created.ID, `{"cell": {"rat": "nr",
		"mcc": "310", "mnc": "410", "cell_identity": "00000001a"}, "latitude": 45.5, "longitude": -73.6, "radius_m": 250}`)
	if got := decodeResult[CellLocation](t, body); code != http.StatusOK || got.Cell.CellIdentity != "00000001A" ||
		got.CivicAddress != nil || got.CivicValidatedAt != nil {
		t.Fatalf("PUT = %d %s, want the NR cell with no civic address", code, body)
	}

	if code, body = serve(t, cfg, http.MethodPost, "/api/v1/cell-locations", `{"latitude": 1, "longitude": 2,
		"radius_m": 3}`); code != http.StatusBadRequest || decodeError(t, body) != "cell.mcc must be 3 digits" {
		t.Fatalf("POST without a cell = %d %s, want 400", code, body)
	}

	code, body = serve(t, cfg, http.MethodGet, "/api/v1/cell-locations?per_page=1&page=2", "")
	if got := decodeResult[CellLocationList](t, body); code != http.StatusOK || got.TotalCount != 1 || len(got.Items) != 0 {
		t.Fatalf("GET page 2 = %d %s, want an empty page of 1", code, body)
	}

	if code, body = serve(t, cfg, http.MethodDelete, "/api/v1/cell-locations/"+created.ID, ""); code != http.StatusOK {
		t.Fatalf("DELETE = %d %s", code, body)
	}

	if code, body = serve(t, cfg, http.MethodGet, "/api/v1/cell-locations/"+created.ID, ""); code != http.StatusNotFound {
		t.Fatalf("GET of a deleted location = %d %s, want 404", code, body)
	}
}
