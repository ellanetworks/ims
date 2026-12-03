package emergency

import (
	"slices"
	"strings"

	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
)

const RouteParam = "emergency-route"

type Match struct {
	URN    string
	Number string
	Action settings.EmergencyAction
}

func (m Match) URI() sip.URI {
	return sip.URI{Scheme: "urn", Opaque: strings.TrimPrefix(m.URN, "urn:")}
}

// TS 24.229 clause 5.2.10.1
type List struct {
	enabled     bool
	reason      string
	urns        []string
	numbers     []settings.EmergencyNumber
	homeDomains homedomain.Domains
}

func NewList(e settings.Emergency, homeDomains homedomain.Domains) List {
	return List{
		enabled: e.Enabled, reason: e.Reason, urns: e.ServiceURNs, numbers: e.Numbers, homeDomains: homeDomains,
	}
}

func (l List) Enabled() bool {
	return l.enabled
}

func (l List) Reason() string {
	if l.reason == "" {
		return settings.DefaultEmergencyReason
	}

	return l.reason
}

// TS 24.229 clause 5.2.10.3
// TS 24.229 clause 5.2.10.4
func (l List) Match(u sip.URI) (Match, bool) {
	if urn, ok := l.matchURN(u); ok {
		return Match{URN: urn, Action: settings.EmergencyAccept}, true
	}

	number, ok := l.dialled(u)
	if !ok {
		return Match{}, false
	}

	i := slices.IndexFunc(l.numbers, func(n settings.EmergencyNumber) bool { return n.Number == number })
	if i < 0 {
		return Match{}, false
	}

	n := l.numbers[i]

	return Match{URN: n.ServiceURN, Number: n.Number, Action: n.Action}, true
}

// TS 24.229 clause 5.2.10.3
// RFC 5031 section 3
func (l List) matchURN(u sip.URI) (string, bool) {
	if !IsURN(u) {
		return "", false
	}

	urn := "urn:" + strings.ToLower(u.Opaque)

	for {
		if slices.Contains(l.urns, urn) {
			return urn, true
		}

		parent, found := parentOf(urn)
		if !found {
			return settings.SOSURN, true
		}

		urn = parent
	}
}

// TS 24.229 clause 5.11.2
func (l List) Number(urn string) (string, bool) {
	urn = strings.ToLower(urn)

	for {
		for _, n := range l.numbers {
			if n.ServiceURN == urn {
				return n.Number, true
			}
		}

		parent, found := parentOf(urn)
		if !found || !strings.HasPrefix(parent, settings.SOSURN) {
			break
		}

		urn = parent
	}

	if len(l.numbers) == 0 {
		return "", false
	}

	return l.numbers[0].Number, true
}

// RFC 5031 section 3
// RFC 5031 section 4.2
func IsURN(u sip.URI) bool {
	if !strings.EqualFold(u.Scheme, "urn") {
		return false
	}

	service, ok := cutPrefixFold(u.Opaque, "service:")
	if !ok {
		return false
	}

	top, _, _ := strings.Cut(service, ".")

	return strings.EqualFold(top, "sos")
}

// RFC 3966 section 5.1.5
// RFC 3261 section 19.1.6
func (l List) dialled(u sip.URI) (string, bool) {
	var number string

	if t, ok := u.TelephoneNumber(); ok {
		number = t.Number
	} else if u.IsSIP() && u.User != "" && l.homeDomains.Has(u.Host) {
		number = u.User
	} else {
		return "", false
	}

	number = sip.WithoutVisualSeparators(number)
	if number == "" || strings.ContainsFunc(number, func(c rune) bool { return c < '0' || c > '9' }) {
		return "", false
	}

	return number, true
}

// TS 24.229 clause 5.1.6.2
func IsRegistration(req *sip.Request) bool {
	contacts, err := req.Header.Contacts()
	if err != nil {
		return false
	}

	return slices.ContainsFunc(contacts, func(c sip.Address) bool { return !c.Star && c.URI.Params.Has("sos") })
}

func parentOf(urn string) (string, bool) {
	i := strings.LastIndex(urn, ".")
	if i < 0 {
		return urn, false
	}

	return urn[:i], true
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}

	return s[len(prefix):], true
}
