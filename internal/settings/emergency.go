package settings

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type EmergencyAction string

const (
	EmergencyAccept             EmergencyAction = "accept"
	EmergencyAlternativeService EmergencyAction = "alternative_service"
)

const (
	SOSURN = "urn:service:sos"

	DefaultEmergencyReason              = "Emergency calls are not supported on this network"
	DefaultEmergencyRegistrationExpires = 3600

	MinEmergencyRegistrationExpires = 300
	MaxEmergencyRegistrationExpires = 86400

	maxEmergencyReasonLength = 200
	minEmergencyNumberDigits = 2
	maxEmergencyNumbers      = 64
	maxEmergencyServiceURNs  = 64
)

// TS 24.229 clause 5.2.10.1
// TS 24.229 clause 5.2.10.5
// TS 24.229 clause 5.4.8.2
type Emergency struct {
	Enabled             bool
	Reason              string
	RegistrationExpires int
	ServiceURNs         []string
	Numbers             []EmergencyNumber
}

// TS 24.229 clause 5.2.10.1
type EmergencyNumber struct {
	Number     string
	ServiceURN string
	Action     EmergencyAction
}

// RFC 5031 section 4.2
func DefaultEmergency() Emergency {
	return Emergency{
		Reason:              DefaultEmergencyReason,
		RegistrationExpires: DefaultEmergencyRegistrationExpires,
		ServiceURNs: []string{
			SOSURN,
			SOSURN + ".ambulance",
			SOSURN + ".animal-control",
			SOSURN + ".fire",
			SOSURN + ".gas",
			SOSURN + ".marine",
			SOSURN + ".mountain",
			SOSURN + ".physician",
			SOSURN + ".poison",
			SOSURN + ".police",
		},
		Numbers: []EmergencyNumber{
			{Number: "112", ServiceURN: SOSURN, Action: EmergencyAccept},
			{Number: "911", ServiceURN: SOSURN, Action: EmergencyAccept},
		},
	}
}

func (e Emergency) Validate() error {
	if err := validEmergencyReason(e.Reason); err != nil {
		return err
	}

	if e.RegistrationExpires < MinEmergencyRegistrationExpires || e.RegistrationExpires > MaxEmergencyRegistrationExpires {
		return invalidf("emergency.registration_expires must be %d to %d seconds", MinEmergencyRegistrationExpires,
			MaxEmergencyRegistrationExpires)
	}

	if err := e.validateServiceURNs(); err != nil {
		return err
	}

	return e.validateNumbers()
}

func validEmergencyReason(reason string) error {
	switch {
	case reason == "" || utf8.RuneCountInString(reason) > maxEmergencyReasonLength:
		return invalidf("emergency.reason must be 1 to %d characters", maxEmergencyReasonLength)
	case !utf8.ValidString(reason) || strings.ContainsFunc(reason, unicode.IsControl):
		return invalidf("emergency.reason must be printable text")
	}

	return nil
}

func (e Emergency) validateServiceURNs() error {
	if len(e.ServiceURNs) > maxEmergencyServiceURNs {
		return invalidf("emergency.service_urns must list at most %d URNs", maxEmergencyServiceURNs)
	}

	if !slices.Contains(e.ServiceURNs, SOSURN) {
		return invalidf("emergency.service_urns must list %s", SOSURN)
	}

	for i, u := range e.ServiceURNs {
		if !ValidSOSURN(u) {
			return invalidf("emergency.service_urns lists %q, which is not a lowercase %s service URN", u, SOSURN)
		}

		if slices.Contains(e.ServiceURNs[:i], u) {
			return invalidf("emergency.service_urns lists %s twice", u)
		}
	}

	return nil
}

func (e Emergency) validateNumbers() error {
	if len(e.Numbers) > maxEmergencyNumbers {
		return invalidf("emergency.numbers must list at most %d numbers", maxEmergencyNumbers)
	}

	for i, n := range e.Numbers {
		switch {
		case !isDigits(n.Number) || len(n.Number) < minEmergencyNumberDigits || len(n.Number) > maxE164Digits:
			return invalidf("emergency number %q must be %d to %d digits", n.Number, minEmergencyNumberDigits, maxE164Digits)
		case slices.ContainsFunc(e.Numbers[:i], func(m EmergencyNumber) bool { return m.Number == n.Number }):
			return invalidf("emergency.numbers lists %s twice", n.Number)
		case !slices.Contains(e.ServiceURNs, n.ServiceURN):
			return invalidf("emergency number %s maps to %q, which emergency.service_urns does not list", n.Number,
				n.ServiceURN)
		case n.Action != EmergencyAccept && n.Action != EmergencyAlternativeService:
			return invalidf("emergency number %s must have the action %s or %s", n.Number, EmergencyAccept,
				EmergencyAlternativeService)
		}
	}

	return nil
}

// RFC 5031 section 3
// RFC 5031 section 4.2
func ValidSOSURN(u string) bool {
	service, ok := strings.CutPrefix(u, "urn:service:")
	if !ok {
		return false
	}

	labels := strings.Split(service, ".")
	if labels[0] != "sos" {
		return false
	}

	return !slices.ContainsFunc(labels, func(l string) bool { return !validServiceLabel(l) })
}

// RFC 5031 section 3
func validServiceLabel(l string) bool {
	if l == "" || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}

	for _, c := range l {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}

	return true
}
