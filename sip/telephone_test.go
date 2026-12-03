package sip

import (
	"reflect"
	"testing"
)

func TestTelephoneNumber(t *testing.T) {
	tests := map[string]struct {
		want TelephoneNumber
		ok   bool
	}{
		"tel:+1-555-0100":                      {TelephoneNumber{Number: "+1-555-0100"}, true},
		"tel:911;phone-context=+1;ext=2":       {TelephoneNumber{Number: "911", Context: "+1", Params: Params{{Name: "ext", Value: "2"}}}, true},
		"sip:+15550100@example.com;user=phone": {TelephoneNumber{Number: "+15550100", Context: "example.com"}, true},
		"sip:112;phone-context=+44@h.example;user=phone": {
			TelephoneNumber{Number: "112", Context: "+44"}, true,
		},
		"sip:112%3Bisub=1@h.example;user=PHONE": {
			TelephoneNumber{Number: "112", Context: "h.example", Params: Params{{Name: "isub", Value: "1"}}}, true,
		},
		"sip:112@h.example": {TelephoneNumber{}, false},
		"urn:service:sos":   {TelephoneNumber{}, false},
	}

	for s, tt := range tests {
		u, err := ParseURI(s)
		if err != nil {
			t.Fatalf("ParseURI(%q): %v", s, err)
		}

		if got, ok := u.TelephoneNumber(); ok != tt.ok || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("TelephoneNumber(%s) = %+v, %t; want %+v, %t", s, got, ok, tt.want, tt.ok)
		}
	}
}

func TestWithoutVisualSeparators(t *testing.T) {
	for in, want := range map[string]string{
		"+1-(555).010-0": "+15550100",
		"911":            "911",
		"*31#":           "*31#",
		"":               "",
	} {
		if got := WithoutVisualSeparators(in); got != want {
			t.Errorf("WithoutVisualSeparators(%q) = %q, want %q", in, got, want)
		}
	}
}
