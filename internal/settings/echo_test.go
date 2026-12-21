package settings

import (
	"errors"
	"testing"
)

func TestEchoValidate(t *testing.T) {
	valid := []Echo{
		{},
		{Number: "1234"},
		{Enabled: true, Number: "12"},
		{Enabled: true, Number: "+15550001234"},
		{Enabled: true, Number: "123456789012345"},
	}

	for _, e := range valid {
		if err := e.Validate(); err != nil {
			t.Errorf("Validate(%+v): %v", e, err)
		}
	}

	invalid := []Echo{
		{Enabled: true},
		{Enabled: true, Number: "1"},
		{Enabled: true, Number: "+"},
		{Enabled: true, Number: "1234567890123456"},
		{Enabled: true, Number: "12a4"},
		{Enabled: true, Number: "++1234"},
		{Enabled: true, Number: "1 234"},
		{Number: "#1234"},
	}

	for _, e := range invalid {
		if err := e.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("Validate(%+v) = %v, want ErrInvalid", e, err)
		}
	}
}

func TestEchoConflicts(t *testing.T) {
	tests := map[string]struct {
		echo Echo
		edit func(*Settings)
		ok   bool
	}{
		"emergency number": {echo: Echo{Enabled: true, Number: "911"}, edit: func(s *Settings) {}},
		"E.164 number":     {echo: Echo{Enabled: true, Number: "+911"}, edit: func(s *Settings) {}, ok: true},
		"IP-SM-GW number": {
			echo: Echo{Enabled: true, Number: "+15550000100"},
			edit: func(s *Settings) { s.IPSMGW.Number = "15550000100" },
		},
		"disabled emergency number": {echo: Echo{Number: "911"}, edit: func(s *Settings) {}, ok: true},
		"another number": {
			echo: Echo{Enabled: true, Number: "1234"},
			edit: func(s *Settings) { s.IPSMGW.Number = "15550000100" },
			ok:   true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := validSettings()
			s.Emergency.Numbers = []EmergencyNumber{{Number: "911", ServiceURN: SOSURN, Action: EmergencyAccept}}
			s.Operator.Echo = tt.echo
			tt.edit(&s)

			err := s.Validate()

			switch {
			case tt.ok && err != nil:
				t.Fatalf("Validate: %v", err)
			case !tt.ok && !errors.Is(err, ErrConflict):
				t.Fatalf("Validate = %v, want ErrConflict", err)
			}
		})
	}
}
