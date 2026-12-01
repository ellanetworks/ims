package db

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/settings"
)

func TestEmergencyRoutes(t *testing.T) {
	d := openTestDB(t)
	readyForEmergency(t, d)

	psap := testPSAPTrunk().ID
	plmn := settings.PLMN{MCC: "001", MNC: "01"}

	cell := settings.EmergencyRoute{
		ID: "0192a000-0000-7000-8000-0000000000a1", Name: "Cell",
		Cell:   &settings.Cell{RAT: settings.RATNR, PLMN: plmn, Identity: "00000001A"},
		Trunks: []string{psap}, RequestURI: settings.EmergencyRequestURN,
	}
	lte := settings.EmergencyRoute{
		ID: "0192a000-0000-7000-8000-0000000000a2", Name: "LTE",
		Cell:   &settings.Cell{RAT: settings.RATEUTRA, PLMN: plmn, Identity: "0000001"},
		Trunks: []string{psap}, RequestURI: settings.EmergencyRequestNumber, Number: "+15550101",
	}

	for _, r := range []settings.EmergencyRoute{cell, lte} {
		if err := d.CreateEmergencyRoute(t.Context(), r); err != nil {
			t.Fatalf("CreateEmergencyRoute %s: %v", r.Name, err)
		}
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if len(got.EmergencyRoutes) != 3 || !reflect.DeepEqual(got.EmergencyRoutes[1:], []settings.EmergencyRoute{cell, lte}) {
		t.Fatalf("emergency routes = %+v, want the default, %+v and %+v", got.EmergencyRoutes, cell, lte)
	}

	cell.Cell, cell.Number, cell.RequestURI = &settings.Cell{RAT: settings.RATNR, PLMN: plmn, Identity: "00000002B"}, "911",
		settings.EmergencyRequestNumber
	if err := d.UpdateEmergencyRoute(t.Context(), cell); err != nil {
		t.Fatalf("UpdateEmergencyRoute: %v", err)
	}

	if err := d.DeleteEmergencyRoute(t.Context(), lte.ID); err != nil {
		t.Fatalf("DeleteEmergencyRoute: %v", err)
	}

	if got, err = d.GetSettings(t.Context()); err != nil || len(got.EmergencyRoutes) != 2 ||
		!reflect.DeepEqual(got.EmergencyRoutes[1], cell) {
		t.Fatalf("emergency routes = %+v, %v, want the default and %+v", got.EmergencyRoutes, err, cell)
	}

	if err := d.DeleteTrunk(t.Context(), psap); !errors.Is(err, ErrConstraintForeignKey) {
		t.Fatalf("DeleteTrunk of a trunk in use = %v, want ErrConstraintForeignKey", err)
	}
}

func TestEmergencyRouteNeedsAnEmergencyTrunk(t *testing.T) {
	d := openTestDB(t)

	_, sbc := testTrunks(t)
	if err := d.CreateTrunk(t.Context(), sbc); err != nil {
		t.Fatalf("CreateTrunk: %v", err)
	}

	r := settings.EmergencyRoute{
		ID: "0192a000-0000-7000-8000-0000000000a3", Name: "Default", Trunks: []string{sbc.ID},
		RequestURI: settings.EmergencyRequestNumber, Number: "5550100",
	}

	if err := d.CreateEmergencyRoute(t.Context(), r); !errors.Is(err, settings.ErrConflict) {
		t.Fatalf("CreateEmergencyRoute on a non-emergency trunk = %v, want ErrConflict", err)
	}
}

func TestCellLocations(t *testing.T) {
	d := openTestDB(t)

	validated := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	updated := time.Date(2026, 12, 1, 9, 30, 0, 123, time.UTC)
	plmn := settings.PLMN{MCC: "310", MNC: "410"}

	office := settings.CellLocation{
		ID:       "0192a000-0000-7000-8000-0000000000b1",
		Cell:     settings.Cell{RAT: settings.RATEUTRA, PLMN: plmn, Identity: "019C501"},
		Latitude: 45.5019, Longitude: -73.5674, Radius: 40,
		Civic: settings.CivicAddress{
			Country: "CA", A1: "QC", A3: "Montreal", RD: "Rue Sainte-Catherine", HNO: "1000", PC: "H3B 1A1", FLR: "3",
		},
		CivicValidatedAt: &validated, UpdatedAt: updated,
	}
	warehouse := settings.CellLocation{
		ID:       "0192a000-0000-7000-8000-0000000000b2",
		Cell:     settings.Cell{RAT: settings.RATNR, PLMN: plmn, Identity: "00000001A"},
		Latitude: 45.5, Longitude: -73.6, Radius: 250, UpdatedAt: updated,
	}

	for _, l := range []settings.CellLocation{office, warehouse} {
		if err := d.PutCellLocation(t.Context(), l); err != nil {
			t.Fatalf("PutCellLocation: %v", err)
		}
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if want := []settings.CellLocation{office, warehouse}; !reflect.DeepEqual(got.CellLocations, want) {
		t.Fatalf("cell locations = %+v, want %+v", got.CellLocations, want)
	}

	office.CivicValidatedAt, office.Radius = nil, 60
	if err := d.PutCellLocation(t.Context(), office); err != nil {
		t.Fatalf("PutCellLocation of an update: %v", err)
	}

	if err := d.DeleteCellLocation(t.Context(), warehouse.ID); err != nil {
		t.Fatalf("DeleteCellLocation: %v", err)
	}

	if got, err = d.GetSettings(t.Context()); err != nil ||
		!reflect.DeepEqual(got.CellLocations, []settings.CellLocation{office}) {
		t.Fatalf("cell locations = %+v, %v, want %+v", got.CellLocations, err, office)
	}

	twin := office
	twin.ID = "0192a000-0000-7000-8000-0000000000b3"

	if err := d.PutCellLocation(t.Context(), twin); err == nil {
		t.Fatal("PutCellLocation of a second location for the same cell succeeded")
	}
}
