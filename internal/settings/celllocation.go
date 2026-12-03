package settings

import (
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"
)

const (
	MaxCellLocations   = 50000
	maxCivicElement    = 256
	maxCellRadius      = 100000
	maxLatitude        = 90
	maxLongitude       = 180
	countryCodeLetters = 2
)

// RFC 5139 section 3.1
// RFC 5139 section 4
type CivicAddress struct {
	Country string
	A1      string
	A3      string
	RD      string
	HNO     string
	PC      string
	BLD     string
	FLR     string
	UNIT    string
	ROOM    string
}

// RFC 4119 section 6.1
// RFC 5491 section 5.2.3
// RFC 7459 section 4.1
type CellLocation struct {
	ID               string
	Cell             Cell
	Latitude         float64
	Longitude        float64
	Radius           float64
	Civic            CivicAddress
	CivicValidatedAt *time.Time
	UpdatedAt        time.Time
}

func (c CivicAddress) Empty() bool {
	return c == CivicAddress{}
}

func (c CivicAddress) elements() map[string]string {
	return map[string]string{
		"country": c.Country, "A1": c.A1, "A3": c.A3, "RD": c.RD, "HNO": c.HNO, "PC": c.PC, "BLD": c.BLD,
		"FLR": c.FLR, "UNIT": c.UNIT, "ROOM": c.ROOM,
	}
}

// RFC 5139 section 3.1
func (c CivicAddress) Validate() error {
	if c.Empty() {
		return nil
	}

	if len(c.Country) != countryCodeLetters || !isUpperLetters(c.Country) {
		return invalidf("civic_address.country must be the two-letter ISO 3166 country code in capitals")
	}

	for name, v := range c.elements() {
		if v != "" && !validText(v, maxCivicElement) {
			return invalidf("civic_address.%s must be at most %d printable characters", name, maxCivicElement)
		}
	}

	return nil
}

func isUpperLetters(s string) bool {
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}

	return true
}

func (l CellLocation) Validate() error {
	switch {
	case !finite(l.Latitude) || math.Abs(l.Latitude) > maxLatitude:
		return invalidf("latitude must be between -%d and %d", maxLatitude, maxLatitude)
	case !finite(l.Longitude) || math.Abs(l.Longitude) > maxLongitude:
		return invalidf("longitude must be between -%d and %d", maxLongitude, maxLongitude)
	case !finite(l.Radius) || l.Radius <= 0 || l.Radius > maxCellRadius:
		return invalidf("radius_m must be more than 0 and at most %d", maxCellRadius)
	case l.CivicValidatedAt != nil && l.Civic.Empty():
		return invalidf("civic_validated_at needs a civic address")
	}

	if err := l.Cell.Validate("cell"); err != nil {
		return err
	}

	return l.Civic.Validate()
}

func finite(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func (s Settings) CellLocation(id string) (CellLocation, bool) {
	i, ok := s.cellLocation(id)
	if !ok {
		return CellLocation{}, false
	}

	return s.CellLocations[i], true
}

func (s Settings) cellLocation(id string) (int, bool) {
	i := slices.IndexFunc(s.CellLocations, func(l CellLocation) bool { return l.ID == id })
	return i, i >= 0
}

func (s Settings) validateCellLocations() error {
	if len(s.CellLocations) > MaxCellLocations {
		return conflictf("At most %d cell locations can be stored", MaxCellLocations)
	}

	cells := make(map[Cell]struct{}, len(s.CellLocations))

	for _, l := range s.CellLocations {
		if err := l.Validate(); err != nil {
			return err
		}

		if _, ok := cells[l.Cell]; ok {
			return conflictf("A cell location already exists for cell %s", l.Cell)
		}

		cells[l.Cell] = struct{}{}
	}

	return nil
}

func (l *Live) CreateCellLocation(ctx context.Context, c CellLocation) (CellLocation, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return CellLocation{}, fmt.Errorf("cell location ID: %w", err)
	}

	c.ID, c.UpdatedAt = id.String(), time.Now().UTC()

	err = l.change(ctx, func(next *Settings) error {
		next.CellLocations = append(slices.Clone(next.CellLocations), c)
		return nil
	}, func() error { return l.store.PutCellLocation(ctx, c) })

	return c, err
}

func (l *Live) UpdateCellLocation(ctx context.Context, c CellLocation) (CellLocation, error) {
	c.UpdatedAt = time.Now().UTC()

	err := l.change(ctx, func(next *Settings) error {
		i, ok := next.cellLocation(c.ID)
		if !ok {
			return kindError{ErrNotFound, "Cell location not found"}
		}

		next.CellLocations = slices.Clone(next.CellLocations)
		next.CellLocations[i] = c

		return nil
	}, func() error { return l.store.PutCellLocation(ctx, c) })

	return c, err
}

func (l *Live) DeleteCellLocation(ctx context.Context, id string) error {
	return l.change(ctx, func(next *Settings) error {
		i, ok := next.cellLocation(id)
		if !ok {
			return kindError{ErrNotFound, "Cell location not found"}
		}

		next.CellLocations = slices.Delete(slices.Clone(next.CellLocations), i, i+1)

		return nil
	}, func() error { return l.store.DeleteCellLocation(ctx, id) })
}
