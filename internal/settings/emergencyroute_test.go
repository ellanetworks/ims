package settings

import (
	"errors"
	"testing"
)

const psapTrunkID = "0192a000-0000-7000-8000-000000000091"

func psapTrunk() Trunk {
	return Trunk{
		ID: psapTrunkID, Name: "PSAP", Domain: "psap.example.org", Trusted: true, Enabled: true, Emergency: true,
		Addresses: []TrunkAddress{{Host: "psap.example.org", Transport: SIPTransportTCP}},
	}
}

func defaultEmergencyRoute() EmergencyRoute {
	return EmergencyRoute{
		ID: "0192a000-0000-7000-8000-000000000092", Name: "Default", Trunks: []string{psapTrunkID},
	}
}

func readySettings() Settings {
	s := validSettings()
	s.Trunks = []Trunk{psapTrunk()}
	s.EmergencyRoutes = []EmergencyRoute{defaultEmergencyRoute()}
	s.Emergency.Provider = validProvider()

	return s
}

func testPLMN() PLMN {
	return PLMN{MCC: "001", MNC: "01"}
}

func TestEmergencyRouteValidate(t *testing.T) {
	tests := map[string]func(*EmergencyRoute){
		"no name":        func(r *EmergencyRoute) { r.Name = "" },
		"padded name":    func(r *EmergencyRoute) { r.Name = " Default" },
		"no trunk":       func(r *EmergencyRoute) { r.Trunks = nil },
		"trunk twice":    func(r *EmergencyRoute) { r.Trunks = append(r.Trunks, psapTrunkID) },
		"short ECI":      func(r *EmergencyRoute) { r.Cell = &Cell{RAT: RATEUTRA, PLMN: testPLMN(), Identity: "000001"} },
		"NCI as ECI":     func(r *EmergencyRoute) { r.Cell = &Cell{RAT: RATEUTRA, PLMN: testPLMN(), Identity: "000000001"} },
		"lowercase cell": func(r *EmergencyRoute) { r.Cell = &Cell{RAT: RATNR, PLMN: testPLMN(), Identity: "00000000a"} },
		"no RAT":         func(r *EmergencyRoute) { r.Cell = &Cell{PLMN: testPLMN(), Identity: "0000001"} },
		"cell short MNC": func(r *EmergencyRoute) {
			r.Cell = &Cell{RAT: RATEUTRA, PLMN: PLMN{MCC: "001", MNC: "1"}, Identity: "0000001"}
		},
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r := defaultEmergencyRoute()
			mutate(&r)

			if err := r.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestEmergencyRouteValidateAccepts(t *testing.T) {
	tests := map[string]func(*EmergencyRoute){
		"default":      func(*EmergencyRoute) {},
		"E-UTRAN cell": func(r *EmergencyRoute) { r.Cell = &Cell{RAT: RATEUTRA, PLMN: testPLMN(), Identity: "FFFFFFF"} },
		"NR cell": func(r *EmergencyRoute) {
			r.Cell = &Cell{RAT: RATNR, PLMN: PLMN{MCC: "310", MNC: "410"}, Identity: "FFFFFFFFF"}
		},
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r := defaultEmergencyRoute()
			mutate(&r)

			if err := r.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestEmergencyRoutesInSettings(t *testing.T) {
	sbc := Trunk{
		ID: "0192a000-0000-7000-8000-000000000093", Name: "SBC", Domain: "sbc.example.org",
		Addresses: []TrunkAddress{{Host: "sbc.example.org"}},
	}
	fire := EmergencyRoute{
		ID: "0192a000-0000-7000-8000-000000000094", Name: "Fire", Trunks: []string{psapTrunkID},
		Cell: &Cell{RAT: RATEUTRA, PLMN: testPLMN(), Identity: "0000002"},
	}

	tests := map[string]struct {
		mutate func(*Settings)
		want   error
	}{
		"same name": {func(s *Settings) {
			r := fire
			r.Name = "default"
			s.EmergencyRoutes = append(s.EmergencyRoutes, r)
		}, ErrConflict},
		"same coverage": {func(s *Settings) {
			r := fire
			r.Cell = nil
			s.EmergencyRoutes = append(s.EmergencyRoutes, r)
		}, ErrConflict},
		"unknown trunk": {func(s *Settings) { s.EmergencyRoutes[0].Trunks = []string{sbc.ID} }, ErrInvalid},
		"non-emergency trunk": {func(s *Settings) {
			s.Trunks = append(s.Trunks, sbc)
			s.EmergencyRoutes[0].Trunks = []string{sbc.ID}
		}, ErrConflict},
		"untrusted emergency trunk": {func(s *Settings) { s.Trunks[0].Trusted = false }, ErrInvalid},
		"enabled without a default route": {func(s *Settings) {
			s.Emergency.Enabled = true
			s.EmergencyRoutes[0].Cell = &Cell{RAT: RATEUTRA, PLMN: testPLMN(), Identity: "0000001"}
		}, ErrConflict},
		"enabled with a disabled trunk": {func(s *Settings) {
			s.Emergency.Enabled = true
			s.Trunks[0].Enabled = false
		}, ErrConflict},
		"enabled without a provider": {func(s *Settings) {
			s.Emergency.Enabled = true
			s.Emergency.Provider = ProviderInfo{}
		}, ErrConflict},
		"enabled and ready": {func(s *Settings) {
			s.Emergency.Enabled = true
			s.Trunks = append(s.Trunks, sbc)
			s.EmergencyRoutes = append(s.EmergencyRoutes, fire)
		}, nil},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			s := readySettings()
			tc.mutate(&s)

			if err := s.Validate(); tc.want == nil && err != nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("Validate = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestLiveEmergencyRoutes(t *testing.T) {
	store := &fakeStore{}
	s := readySettings()
	s.Emergency.Enabled = true
	l := NewLive(store, s, nil)

	r, err := l.CreateEmergencyRoute(t.Context(), EmergencyRoute{
		Name: "Cell", Cell: &Cell{RAT: RATEUTRA, PLMN: testPLMN(), Identity: "0000001"}, Trunks: []string{psapTrunkID},
	})
	if err != nil || r.ID == "" {
		t.Fatalf("CreateEmergencyRoute = %+v, %v", r, err)
	}

	r.Name = "Office"
	if err := l.UpdateEmergencyRoute(t.Context(), r); err != nil {
		t.Fatalf("UpdateEmergencyRoute: %v", err)
	}

	if got, _ := l.Get().EmergencyRoute(r.ID); got.Name != "Office" {
		t.Fatalf("route = %+v, want the update", got)
	}

	if err := l.DeleteEmergencyRoute(t.Context(), defaultEmergencyRoute().ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteEmergencyRoute of the default route while enabled = %v, want ErrConflict", err)
	}

	if err := l.DeleteTrunk(t.Context(), psapTrunkID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteTrunk of a trunk in use = %v, want ErrConflict", err)
	}

	notEmergency := psapTrunk()
	notEmergency.Emergency = false

	if err := l.UpdateTrunk(t.Context(), notEmergency); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateTrunk clearing emergency = %v, want ErrConflict", err)
	}

	if err := l.DeleteEmergencyRoute(t.Context(), r.ID); err != nil {
		t.Fatalf("DeleteEmergencyRoute: %v", err)
	}

	if err := l.UpdateEmergencyRoute(t.Context(), r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateEmergencyRoute of a deleted route = %v, want ErrNotFound", err)
	}

	if len(store.saved) != 3 {
		t.Fatalf("saved %d changes, want 3", len(store.saved))
	}
}
