package settings

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
)

type EmergencyRequestURI string

const (
	EmergencyRequestURN    EmergencyRequestURI = "urn"
	EmergencyRequestNumber EmergencyRequestURI = "number"
)

const (
	maxEmergencyRouteName = 64
	maxPSAPNumberDigits   = 15
)

// TS 23.167 clause 4.3.1
// TS 24.229 clause 5.11.2
type EmergencyRoute struct {
	ID         string
	Name       string
	Cell       *Cell
	Trunks     []string
	RequestURI EmergencyRequestURI
	Number     string
}

func (r EmergencyRoute) Default() bool {
	return r.Cell == nil
}

func (r EmergencyRoute) Uses(trunkID string) bool {
	return slices.Contains(r.Trunks, trunkID)
}

func (r EmergencyRoute) Validate() error {
	switch {
	case !validText(r.Name, maxEmergencyRouteName):
		return invalidf("name must be 1 to %d printable characters, without leading or trailing spaces",
			maxEmergencyRouteName)
	case len(r.Trunks) == 0:
		return invalidf("trunks must list at least one SIP trunk")
	}

	if r.Cell != nil {
		if err := r.Cell.Validate("cell"); err != nil {
			return err
		}
	}

	switch r.RequestURI {
	case EmergencyRequestURN:
		if r.Number != "" {
			return invalidf("number must be empty when request_uri is %s", EmergencyRequestURN)
		}
	case EmergencyRequestNumber:
		if digits := strings.TrimPrefix(r.Number, "+"); !isDigits(digits) || len(digits) > maxPSAPNumberDigits {
			return invalidf("number must be 1 to %d digits, optionally after +, when request_uri is %s",
				maxPSAPNumberDigits, EmergencyRequestNumber)
		}
	default:
		return invalidf("request_uri must be %s or %s", EmergencyRequestURN, EmergencyRequestNumber)
	}

	for i, id := range r.Trunks {
		if slices.Contains(r.Trunks[:i], id) {
			return invalidf("trunks lists %s twice", id)
		}
	}

	return nil
}

func (r EmergencyRoute) sameCoverage(q EmergencyRoute) bool {
	return equalPtr(r.Cell, q.Cell)
}

func (r EmergencyRoute) coverage() string {
	if r.Cell != nil {
		return "cell " + r.Cell.String()
	}

	return "the default route"
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}

	return *a == *b
}

func (s Settings) EmergencyRoute(id string) (EmergencyRoute, bool) {
	i, ok := s.emergencyRoute(id)
	if !ok {
		return EmergencyRoute{}, false
	}

	return s.EmergencyRoutes[i], true
}

func (s Settings) emergencyRoute(id string) (int, bool) {
	i := slices.IndexFunc(s.EmergencyRoutes, func(r EmergencyRoute) bool { return r.ID == id })
	return i, i >= 0
}

func (s Settings) validateEmergencyRoutes() error {
	for i, r := range s.EmergencyRoutes {
		if err := r.Validate(); err != nil {
			return err
		}

		for _, q := range s.EmergencyRoutes[:i] {
			switch {
			case strings.EqualFold(q.Name, r.Name):
				return conflictf("An emergency route already has name %s", r.Name)
			case q.sameCoverage(r):
				return conflictf("Emergency route %s already covers %s", q.Name, r.coverage())
			}
		}

		for _, id := range r.Trunks {
			t, ok := s.Trunk(id)

			switch {
			case !ok:
				return invalidf("trunks lists %s, which is not a SIP trunk", id)
			case !t.Emergency:
				return conflictf("Emergency route %s uses SIP trunk %s, which is not an emergency trunk", r.Name, t.Name)
			}
		}
	}

	return s.emergencyReady()
}

// TS 23.167 clause 4.3.1
// RFC 7852 section 4.1
func (s Settings) emergencyReady() error {
	if !s.Emergency.Enabled {
		return nil
	}

	i := slices.IndexFunc(s.EmergencyRoutes, EmergencyRoute.Default)
	if i < 0 {
		return conflictf("Emergency calls need a default emergency route")
	}

	if !slices.ContainsFunc(s.EmergencyRoutes[i].Trunks, func(id string) bool {
		t, _ := s.Trunk(id)
		return t.Enabled
	}) {
		return conflictf("Emergency calls need an enabled SIP trunk in the default emergency route %s",
			s.EmergencyRoutes[i].Name)
	}

	if !s.Emergency.Provider.Configured() && slices.ContainsFunc(s.EmergencyRoutes, func(r EmergencyRoute) bool {
		return r.RequestURI == EmergencyRequestURN
	}) {
		return conflictf("Emergency routes with request_uri %s need emergency.provider", EmergencyRequestURN)
	}

	return nil
}

func (l *Live) CreateEmergencyRoute(ctx context.Context, r EmergencyRoute) (EmergencyRoute, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return EmergencyRoute{}, fmt.Errorf("emergency route ID: %w", err)
	}

	r.ID = id.String()

	err = l.change(ctx, func(next *Settings) error {
		next.EmergencyRoutes = append(slices.Clone(next.EmergencyRoutes), r)
		return nil
	}, func() error { return l.store.CreateEmergencyRoute(ctx, r) })

	return r, err
}

func (l *Live) UpdateEmergencyRoute(ctx context.Context, r EmergencyRoute) error {
	return l.change(ctx, func(next *Settings) error {
		i, ok := next.emergencyRoute(r.ID)
		if !ok {
			return kindError{ErrNotFound, "Emergency route not found"}
		}

		next.EmergencyRoutes = slices.Clone(next.EmergencyRoutes)
		next.EmergencyRoutes[i] = r

		return nil
	}, func() error { return l.store.UpdateEmergencyRoute(ctx, r) })
}

func (l *Live) DeleteEmergencyRoute(ctx context.Context, id string) error {
	return l.change(ctx, func(next *Settings) error {
		i, ok := next.emergencyRoute(id)
		if !ok {
			return kindError{ErrNotFound, "Emergency route not found"}
		}

		next.EmergencyRoutes = slices.Delete(slices.Clone(next.EmergencyRoutes), i, i+1)

		return nil
	}, func() error { return l.store.DeleteEmergencyRoute(ctx, id) })
}
