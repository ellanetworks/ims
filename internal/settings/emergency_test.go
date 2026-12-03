package settings

import (
	"errors"
	"strings"
	"testing"
)

func TestDefaultEmergencyIsValid(t *testing.T) {
	if err := DefaultEmergency().Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestEmergencyValidate(t *testing.T) {
	tests := map[string]func(*Emergency){
		"no reason":                func(e *Emergency) { e.Reason = "" },
		"long reason":              func(e *Emergency) { e.Reason = strings.Repeat("a", 201) },
		"control in reason":        func(e *Emergency) { e.Reason = "a\nb" },
		"invalid UTF-8 reason":     func(e *Emergency) { e.Reason = "\xff" },
		"no sos":                   func(e *Emergency) { e.ServiceURNs = e.ServiceURNs[1:] },
		"other service":            func(e *Emergency) { e.ServiceURNs = append(e.ServiceURNs, "urn:service:counseling") },
		"uppercase URN":            func(e *Emergency) { e.ServiceURNs = append(e.ServiceURNs, "urn:service:sos.Fire2") },
		"duplicate URN":            func(e *Emergency) { e.ServiceURNs = append(e.ServiceURNs, SOSURN) },
		"too many URNs":            func(e *Emergency) { e.ServiceURNs = append(e.ServiceURNs, manyURNs(55)...) },
		"short number":             func(e *Emergency) { e.Numbers[0].Number = "1" },
		"long number":              func(e *Emergency) { e.Numbers[0].Number = "1234567890123456" },
		"non-digit number":         func(e *Emergency) { e.Numbers[0].Number = "*112" },
		"duplicate number":         func(e *Emergency) { e.Numbers[1].Number = "112" },
		"number to unlisted URN":   func(e *Emergency) { e.Numbers[0].ServiceURN = SOSURN + ".coast" },
		"number with no action":    func(e *Emergency) { e.Numbers[0].Action = "" },
		"number with bad action":   func(e *Emergency) { e.Numbers[0].Action = "reject" },
		"number to a removed URN":  func(e *Emergency) { e.ServiceURNs = []string{SOSURN}; e.Numbers[0].ServiceURN = SOSURN + ".fire" },
		"provider without name":    func(e *Emergency) { e.Provider = validProvider(); e.Provider.Name = "" },
		"provider without contact": func(e *Emergency) { e.Provider = validProvider(); e.Provider.Contact = "" },
		"provider http contact": func(e *Emergency) {
			e.Provider = validProvider()
			e.Provider.Contact = "https://example.org"
		},
		"provider without language": func(e *Emergency) { e.Provider = validProvider(); e.Provider.Languages = nil },
		"provider bad language": func(e *Emergency) {
			e.Provider = validProvider()
			e.Provider.Languages = []string{"en_US"}
		},
		"provider ID without series": func(e *Emergency) { e.Provider = validProvider(); e.Provider.IDSeries = "" },
		"provider NENA ID not a URN": func(e *Emergency) { e.Provider = validProvider(); e.Provider.ID = "EXMPL" },
		"provider unknown series": func(e *Emergency) {
			e.Provider = validProvider()
			e.Provider.IDSeries = "ITU"
		},
		"provider domain ID not a domain": func(e *Emergency) {
			e.Provider = validProvider()
			e.Provider.ID, e.Provider.IDSeries = "192.0.2.1", ProviderIDSeriesDomain
		},
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			e := DefaultEmergency()
			mutate(&e)

			if err := e.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestEmergencyValidateAccepts(t *testing.T) {
	tests := map[string]func(*Emergency){
		"no numbers":          func(e *Emergency) { e.Numbers = nil },
		"only sos":            func(e *Emergency) { e.ServiceURNs, e.Numbers = []string{SOSURN}, e.Numbers[:1] },
		"enabled":             func(e *Emergency) { e.Enabled = true },
		"alternative service": func(e *Emergency) { e.Numbers[0].Action = EmergencyAlternativeService },
		"999 to police": func(e *Emergency) {
			e.Numbers = append(e.Numbers, EmergencyNumber{Number: "999", ServiceURN: SOSURN + ".police", Action: EmergencyAccept})
		},
		"nested sub-service": func(e *Emergency) { e.ServiceURNs = append(e.ServiceURNs, SOSURN+".ecall.manual") },
		"unicode reason":     func(e *Emergency) { e.Reason = strings.Repeat("é", 200) },
		"provider":           func(e *Emergency) { e.Provider = validProvider() },
		"provider without ID": func(e *Emergency) {
			e.Provider = validProvider()
			e.Provider.ID, e.Provider.IDSeries = "", ""
		},
		"provider domain ID": func(e *Emergency) {
			e.Provider = validProvider()
			e.Provider.ID, e.Provider.IDSeries = "example.org", ProviderIDSeriesDomain
		},
		"provider sip contact": func(e *Emergency) {
			e.Provider = validProvider()
			e.Provider.Contact = "sip:noc@example.org"
		},
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			e := DefaultEmergency()
			mutate(&e)

			if err := e.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestValidSOSURN(t *testing.T) {
	for u, want := range map[string]bool{
		"urn:service:sos":                true,
		"urn:service:sos.fire":           true,
		"urn:service:sos.animal-control": true,
		"urn:service:sos.ecall.manual":   true,
		"urn:service:sos.a1":             true,
		"urn:service:sos.":               false,
		"urn:service:sos..fire":          false,
		"urn:service:sos.-fire":          false,
		"urn:service:sos.fire-":          false,
		"urn:service:sos.fire_1":         false,
		"urn:service:SOS":                false,
		"URN:service:sos":                false,
		"urn:service:sosfire":            false,
		"urn:service:counseling":         false,
		"tel:911":                        false,
		"":                               false,
	} {
		if got := ValidSOSURN(u); got != want {
			t.Errorf("ValidSOSURN(%q) = %t, want %t", u, got, want)
		}
	}
}

func validProvider() ProviderInfo {
	return ProviderInfo{
		Name: "Example Mobile", ID: "urn:nena:companyid:EXMPL", IDSeries: ProviderIDSeriesNENA, Contact: "tel:+15550100",
		Languages: []string{"en", "es-MX"},
	}
}

func TestProviderInfoEffective(t *testing.T) {
	got := ProviderInfo{Name: "Example"}.Effective("ims.example.org")
	if got.ID != "ims.example.org" || got.IDSeries != ProviderIDSeriesDomain {
		t.Fatalf("Effective = %+v, want the home domain as a domain ID", got)
	}

	if got := validProvider().Effective("ims.example.org"); got.ID != validProvider().ID {
		t.Fatalf("Effective = %+v, want the configured ID", got)
	}
}

func TestUpdateEmergency(t *testing.T) {
	store := &fakeStore{}
	l := NewLive(store, readySettings(), nil)

	e := DefaultEmergency()
	e.Enabled, e.Provider = true, validProvider()
	e.Numbers = append(e.Numbers, EmergencyNumber{Number: "999", ServiceURN: SOSURN, Action: EmergencyAlternativeService})

	if err := l.UpdateEmergency(t.Context(), e); err != nil {
		t.Fatalf("UpdateEmergency: %v", err)
	}

	if got := l.Get().Emergency; !got.Enabled || len(got.Numbers) != 3 || len(store.saved) != 1 {
		t.Fatalf("emergency = %+v, saved %d, want the update", got, len(store.saved))
	}

	bad := DefaultEmergency()
	bad.Reason = ""

	if err := l.UpdateEmergency(t.Context(), bad); !errors.Is(err, ErrInvalid) || l.Get().Emergency.Reason == "" ||
		len(store.saved) != 1 {
		t.Fatalf("UpdateEmergency without reason = %v, want ErrInvalid and nothing saved", err)
	}
}

func manyURNs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = SOSURN + ".s" + strings.Repeat("x", i+1)
	}

	return out
}
