package emergency

import (
	"testing"

	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
)

const home = "ims.mnc001.mcc001.3gppnetwork.org"

func mustURI(t *testing.T, s string) sip.URI {
	t.Helper()

	u, err := sip.ParseURI(s)
	if err != nil {
		t.Fatalf("ParseURI(%q): %v", s, err)
	}

	return u
}

func TestIsURN(t *testing.T) {
	for uri, want := range map[string]bool{
		"urn:service:sos":                 true,
		"urn:service:sos.police":          true,
		"urn:service:sos.ecall.automatic": true,
		"URN:Service:SOS.Fire":            true,
		"urn:service:sos2":                false,
		"urn:service:counseling":          false,
		"urn:nena:service:sos":            false,
		"urn:urn-7:3gpp-service.ims.icsi": false,
		"tel:112":                         false,
		"sip:sos@" + home:                 false,
	} {
		if got := IsURN(mustURI(t, uri)); got != want {
			t.Errorf("IsURN(%s) = %t, want %t", uri, got, want)
		}
	}
}

func TestMatch(t *testing.T) {
	e := settings.DefaultEmergency()
	e.ServiceURNs = append(e.ServiceURNs, settings.SOSURN+".ecall", settings.SOSURN+".ecall.manual")
	e.Numbers = append(e.Numbers,
		settings.EmergencyNumber{Number: "999", ServiceURN: settings.SOSURN + ".police", Action: settings.EmergencyAccept},
		settings.EmergencyNumber{Number: "101", ServiceURN: settings.SOSURN + ".police", Action: settings.EmergencyAlternativeService},
	)

	l := NewList(e, homedomain.New(home))

	tests := map[string]Match{
		"urn:service:sos":                        {URN: "urn:service:sos", Action: settings.EmergencyAccept},
		"URN:SERVICE:SOS.POLICE":                 {URN: "urn:service:sos.police", Action: settings.EmergencyAccept},
		"urn:service:sos.ecall.manual":           {URN: "urn:service:sos.ecall.manual", Action: settings.EmergencyAccept},
		"urn:service:sos.ecall.automatic":        {URN: "urn:service:sos.ecall", Action: settings.EmergencyAccept},
		"urn:service:sos.coast-guard.north":      {URN: "urn:service:sos", Action: settings.EmergencyAccept},
		"tel:911":                                {URN: "urn:service:sos", Number: "911", Action: settings.EmergencyAccept},
		"tel:9-1-1":                              {URN: "urn:service:sos", Number: "911", Action: settings.EmergencyAccept},
		"tel:(999);phone-context=+44":            {URN: "urn:service:sos.police", Number: "999", Action: settings.EmergencyAccept},
		"tel:101":                                {URN: "urn:service:sos.police", Number: "101", Action: settings.EmergencyAlternativeService},
		"sip:112@" + home + ";user=phone":        {URN: "urn:service:sos", Number: "112", Action: settings.EmergencyAccept},
		"sip:112%3Bphone-context=x@h;user=phone": {URN: "urn:service:sos", Number: "112", Action: settings.EmergencyAccept},
		"sip:112@" + home:                        {URN: "urn:service:sos", Number: "112", Action: settings.EmergencyAccept},
		"sips:999@" + home:                       {URN: "urn:service:sos.police", Number: "999", Action: settings.EmergencyAccept},
	}

	for uri, want := range tests {
		if got, ok := l.Match(mustURI(t, uri)); !ok || got != want {
			t.Errorf("Match(%s) = %+v, %t; want %+v", uri, got, ok, want)
		}
	}

	for _, uri := range []string{
		"tel:+911", "tel:+44999", "tel:9110", "tel:91", "tel:*911", "sip:911@example.com", "sip:911@sub." + home,
		"sip:police@" + home, "sip:" + home, "urn:service:counseling", "urn:service:sos2", "mailto:sos@example.com",
	} {
		if got, ok := l.Match(mustURI(t, uri)); ok {
			t.Errorf("Match(%s) = %+v, want no match", uri, got)
		}
	}
}

func TestMatchWithoutNumbers(t *testing.T) {
	e := settings.DefaultEmergency()
	e.Numbers = nil

	l := NewList(e, homedomain.New(home))

	if _, ok := l.Match(mustURI(t, "tel:911")); ok {
		t.Fatal("tel:911 matched with no emergency numbers")
	}

	if m, ok := l.Match(mustURI(t, "urn:service:sos.fire")); !ok || m.URN != "urn:service:sos.fire" {
		t.Fatalf("Match(urn:service:sos.fire) = %+v, %t; want the URN", m, ok)
	}
}

func TestMatchURI(t *testing.T) {
	m := Match{URN: "urn:service:sos.police"}

	if got := m.URI().String(); got != "urn:service:sos.police" {
		t.Fatalf("URI = %s, want urn:service:sos.police", got)
	}
}

func TestListSettings(t *testing.T) {
	e := settings.DefaultEmergency()
	e.Enabled, e.Reason = true, "Dial 999"

	if l := NewList(e, nil); !l.Enabled() || l.Reason() != "Dial 999" {
		t.Fatalf("Enabled, Reason = %t, %q; want true, Dial 999", l.Enabled(), l.Reason())
	}

	if l := NewList(settings.Emergency{}, nil); l.Enabled() || l.Reason() != settings.DefaultEmergencyReason {
		t.Fatalf("zero list Enabled, Reason = %t, %q; want false and the default reason", l.Enabled(), l.Reason())
	}
}

func TestNumber(t *testing.T) {
	e := settings.DefaultEmergency()
	e.Numbers = append(e.Numbers, settings.EmergencyNumber{Number: "118", ServiceURN: settings.SOSURN + ".fire"})
	l := NewList(e, homedomain.New(home))

	for urn, want := range map[string]string{
		"urn:service:sos":           "112",
		"urn:service:sos.fire":      "118",
		"urn:service:sos.fire.wild": "118",
		"urn:service:sos.police":    "112",
	} {
		if got, ok := l.Number(urn); !ok || got != want {
			t.Errorf("Number(%s) = %q, %t, want %s", urn, got, ok, want)
		}
	}

	if got, ok := NewList(settings.Emergency{}, homedomain.New(home)).Number(settings.SOSURN); ok {
		t.Errorf("Number without numbers = %q, want none", got)
	}
}
