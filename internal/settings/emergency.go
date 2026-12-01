package settings

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ellanetworks/ims/sip"
)

type EmergencyAction string

const (
	EmergencyAccept             EmergencyAction = "accept"
	EmergencyAlternativeService EmergencyAction = "alternative_service"
)

const (
	SOSURN = "urn:service:sos"

	DefaultEmergencyReason = "Emergency calls are not supported on this network"

	maxEmergencyReasonLength = 200
	minEmergencyNumberDigits = 2
	maxEmergencyNumbers      = 64
	maxEmergencyServiceURNs  = 64
	maxProviderText          = 200
	maxProviderLanguages     = 8
)

// TS 24.229 clause 5.2.10.1
// TS 24.229 clause 5.2.10.5
type Emergency struct {
	Enabled     bool
	Reason      string
	ServiceURNs []string
	Numbers     []EmergencyNumber
	Provider    ProviderInfo
}

type ProviderIDSeries string

const (
	ProviderIDSeriesNENA   ProviderIDSeries = "NENA"
	ProviderIDSeriesEENA   ProviderIDSeries = "EENA"
	ProviderIDSeriesDomain ProviderIDSeries = "domain"
)

// RFC 7852 section 4.1
type ProviderInfo struct {
	Name      string
	ID        string
	IDSeries  ProviderIDSeries
	Contact   string
	Languages []string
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
		Reason: DefaultEmergencyReason,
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

	if err := e.validateServiceURNs(); err != nil {
		return err
	}

	if err := e.validateNumbers(); err != nil {
		return err
	}

	return e.Provider.Validate()
}

func (p ProviderInfo) Configured() bool {
	return p.Name != ""
}

// RFC 7852 section 4.1.2
func (p ProviderInfo) Effective(homeDomain string) ProviderInfo {
	if p.ID == "" {
		p.ID, p.IDSeries = homeDomain, ProviderIDSeriesDomain
	}

	return p
}

const nenaCompanyIDPrefix = "urn:nena:companyid:"

// RFC 5646 section 2.1
var languageTag = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$`)

// RFC 7852 section 4.1
func (p ProviderInfo) Validate() error {
	if !p.Configured() {
		if p.ID != "" || p.IDSeries != "" || p.Contact != "" || len(p.Languages) > 0 {
			return invalidf("emergency.provider.name is required when another emergency.provider field is set")
		}

		return nil
	}

	if !validText(p.Name, maxProviderText) {
		return invalidf("emergency.provider.name must be 1 to %d printable characters", maxProviderText)
	}

	if err := p.validateID(); err != nil {
		return err
	}

	u, err := sip.ParseURI(p.Contact)
	if err != nil || !u.IsTel() && !u.IsSIP() {
		return invalidf("emergency.provider.contact must be a tel or sip URI, not %q", p.Contact)
	}

	if len(p.Languages) == 0 || len(p.Languages) > maxProviderLanguages {
		return invalidf("emergency.provider.languages must list 1 to %d languages", maxProviderLanguages)
	}

	for _, l := range p.Languages {
		if len(l) > 35 || !languageTag.MatchString(l) {
			return invalidf("emergency.provider.languages lists %q, which is not a language tag", l)
		}
	}

	return nil
}

// RFC 7852 section 4.1.2
// RFC 7852 section 4.1.3
func (p ProviderInfo) validateID() error {
	switch p.IDSeries {
	case "":
		if p.ID != "" {
			return invalidf("emergency.provider.id_series is required with emergency.provider.id")
		}
	case ProviderIDSeriesNENA:
		if id, ok := strings.CutPrefix(p.ID, nenaCompanyIDPrefix); !ok || !validText(id, maxProviderText) {
			return invalidf("emergency.provider.id must be %s followed by the NENA Company ID", nenaCompanyIDPrefix)
		}
	case ProviderIDSeriesEENA:
		if !validText(p.ID, maxProviderText) {
			return invalidf("emergency.provider.id must be 1 to %d printable characters", maxProviderText)
		}
	case ProviderIDSeriesDomain:
		if err := ValidDomain(p.ID); err != nil {
			return invalidf("emergency.provider.id %s", err)
		}
	default:
		return invalidf("emergency.provider.id_series must be %s, %s or %s", ProviderIDSeriesNENA, ProviderIDSeriesEENA,
			ProviderIDSeriesDomain)
	}

	return nil
}

func validText(s string, maxLen int) bool {
	return s != "" && utf8.RuneCountInString(s) <= maxLen && utf8.ValidString(s) && strings.TrimSpace(s) == s &&
		!strings.ContainsFunc(s, unicode.IsControl)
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
