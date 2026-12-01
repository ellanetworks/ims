package settings

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func testCellLocation() CellLocation {
	return CellLocation{
		Cell:     Cell{RAT: RATEUTRA, PLMN: testPLMN(), Identity: "019C501"},
		Latitude: 45.5019, Longitude: -73.5674, Radius: 40,
		Civic: CivicAddress{Country: "CA", A1: "QC", A3: "Montreal", RD: "Rue Sainte-Catherine", HNO: "1000", FLR: "3"},
	}
}

func TestCellLocationValidate(t *testing.T) {
	validated := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	nan := math.NaN()

	tests := map[string]func(*CellLocation){
		"bad cell":           func(l *CellLocation) { l.Cell.Identity = "1" },
		"latitude":           func(l *CellLocation) { l.Latitude = 90.1 },
		"longitude":          func(l *CellLocation) { l.Longitude = -180.1 },
		"NaN latitude":       func(l *CellLocation) { l.Latitude = nan },
		"no radius":          func(l *CellLocation) { l.Radius = 0 },
		"huge radius":        func(l *CellLocation) { l.Radius = 100001 },
		"civic no country":   func(l *CellLocation) { l.Civic.Country = "" },
		"civic lowercase":    func(l *CellLocation) { l.Civic.Country = "ca" },
		"civic long":         func(l *CellLocation) { l.Civic.RD = strings.Repeat("a", 257) },
		"civic control":      func(l *CellLocation) { l.Civic.ROOM = "1\n2" },
		"validated no civic": func(l *CellLocation) { l.Civic, l.CivicValidatedAt = CivicAddress{}, &validated },
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			l := testCellLocation()
			mutate(&l)

			if err := l.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestCellLocationValidateAccepts(t *testing.T) {
	validated := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)

	tests := map[string]func(*CellLocation){
		"cell":         func(*CellLocation) {},
		"no civic":     func(l *CellLocation) { l.Civic = CivicAddress{} },
		"only country": func(l *CellLocation) { l.Civic = CivicAddress{Country: "US"} },
		"validated":    func(l *CellLocation) { l.CivicValidatedAt = &validated },
		"poles":        func(l *CellLocation) { l.Latitude, l.Longitude = -90, 180 },
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			l := testCellLocation()
			mutate(&l)

			if err := l.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestLiveCellLocations(t *testing.T) {
	store := &fakeStore{}
	l := NewLive(store, validSettings(), nil)

	c, err := l.CreateCellLocation(t.Context(), testCellLocation())
	if err != nil || c.ID == "" || c.UpdatedAt.IsZero() {
		t.Fatalf("CreateCellLocation = %+v, %v", c, err)
	}

	if _, err := l.CreateCellLocation(t.Context(), testCellLocation()); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateCellLocation of the same cell = %v, want ErrConflict", err)
	}

	update := testCellLocation()
	update.ID, update.Radius = c.ID, 80

	if _, err := l.UpdateCellLocation(t.Context(), update); err != nil {
		t.Fatalf("UpdateCellLocation: %v", err)
	}

	if got, _ := l.Get().CellLocation(c.ID); got.Radius != 80 {
		t.Fatalf("cell location = %+v, want the update", got)
	}

	if err := l.DeleteCellLocation(t.Context(), c.ID); err != nil {
		t.Fatalf("DeleteCellLocation: %v", err)
	}

	if err := l.DeleteCellLocation(t.Context(), c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteCellLocation twice = %v, want ErrNotFound", err)
	}
}
