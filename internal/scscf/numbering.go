package scscf

import (
	"cmp"
	"slices"
	"strings"

	"github.com/ellanetworks/core/diameter/cx"
	"github.com/ellanetworks/ims/internal/bgcf"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/sip"
)

type Numbering struct {
	CountryCode         string
	NationalPrefix      string
	InternationalPrefix string
	MinNationalDigits   int
}

func globalNumber(u sip.URI) (string, bool) {
	t, ok := u.TelephoneNumber()
	if !ok {
		return "", false
	}

	number := sip.WithoutVisualSeparators(t.Number)

	return number, len(number) > 1 && number[0] == '+' && isDigits(number[1:])
}

// RFC 3966 section 5.1.5
// RFC 3966 section 5.4
func (n Numbering) normalise(u sip.URI, homeDomains homedomain.Domains) (out sip.URI, onNet, ok bool) {
	if n.CountryCode == "" {
		return u, false, false
	}

	t, ok := u.TelephoneNumber()
	digits := sip.WithoutVisualSeparators(t.Number)

	if !ok || !isDigits(digits) || !n.homeContext(t.Context, homeDomains) {
		return u, false, false
	}

	onNet = strings.HasPrefix(t.Context, "+")

	switch {
	case n.InternationalPrefix != "" && strings.HasPrefix(digits, n.InternationalPrefix):
		digits = digits[len(n.InternationalPrefix):]
	case n.NationalPrefix != "" && strings.HasPrefix(digits, n.NationalPrefix):
		digits = n.CountryCode + digits[len(n.NationalPrefix):]
	default:
		onNet = onNet || n.MinNationalDigits == 0 || len(digits) < n.MinNationalDigits
		digits = n.CountryCode + digits
	}

	if !bgcf.E164(digits) {
		return u, false, false
	}

	return sip.URI{Scheme: "tel", User: "+" + digits, Params: t.Params}, onNet, true
}

// TS 24.229 clause 5.4.3.2
func localNumber(u sip.URI, homeDomains homedomain.Domains) bool {
	t, ok := u.TelephoneNumber()
	if !ok || strings.HasPrefix(t.Number, "+") {
		return false
	}

	return u.IsTel() || homeDomains.Covers(u.Host)
}

// TS 24.229 clause 7.2A.10.3
// RFC 3966
func (n Numbering) homeContext(context string, homeDomains homedomain.Domains) bool {
	context = strings.ToLower(strings.TrimSuffix(context, "."))

	switch {
	case homeDomains.Covers(context):
		return true
	case strings.HasPrefix(context, "+"):
		return sip.WithoutVisualSeparators(context) == "+"+n.CountryCode
	}

	return !isDomainName(context)
}

// RFC 3966
func isDomainName(s string) bool {
	if s == "" {
		return false
	}

	labels := strings.Split(s, ".")

	for _, l := range labels {
		if l == "" || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}

		if strings.ContainsFunc(l, func(c rune) bool { return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' }) {
			return false
		}
	}

	top := labels[len(labels)-1]

	return top[0] >= 'a' && top[0] <= 'z'
}

var numberPortability = []string{"rn", "npdi"}

func calledPartyID(u sip.URI) sip.URI {
	u = u.Clone()
	ported := func(name string) bool {
		return slices.ContainsFunc(numberPortability, func(p string) bool { return strings.EqualFold(p, name) })
	}

	switch {
	case u.IsTel():
		u.Params = slices.DeleteFunc(u.Params, func(p sip.Param) bool { return ported(p.Name) })
	case u.IsSIP():
		number, rest, ok := strings.Cut(u.User, ";")
		if !ok {
			return u
		}

		kept := []string{number}

		for p := range strings.SplitSeq(rest, ";") {
			if name, _, _ := strings.Cut(p, "="); !ported(name) {
				kept = append(kept, p)
			}
		}

		u.User = strings.Join(kept, ";")
	}

	return u
}

func identityKeys(u sip.URI, homeDomains homedomain.Domains) []string {
	keys := []string{identityKey(u)}

	add := func(k string) {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}

	if number, ok := globalNumber(u); ok {
		add(identityKey(sip.URI{Scheme: "tel", User: number}))

		for _, d := range homeDomains {
			add(identityKey(phoneURI(number, d)))
		}

		return keys
	}

	if number, context, ok := localTelephoneNumber(u); ok {
		tel := sip.URI{Scheme: "tel", User: number}
		tel.Params.Set("phone-context", context)

		add(identityKey(tel))

		for _, d := range homeDomains {
			add(identityKey(phoneURI(number+";phone-context="+context, d)))
		}
	}

	if u.IsTel() {
		add(identityKey(sip.URI{Scheme: "tel", User: u.User}))
	}

	return keys
}

// RFC 3966 section 5.1.5
// RFC 3261 section 19.1.6
func localTelephoneNumber(u sip.URI) (number, context string, ok bool) {
	t, ok := u.TelephoneNumber()
	number, context = sip.WithoutVisualSeparators(t.Number), t.Context

	if !ok || number == "" || strings.HasPrefix(number, "+") || context == "" {
		return "", "", false
	}

	return number, strings.ToLower(context), true
}

func phoneURI(number, host string) sip.URI {
	u := sip.URI{Scheme: "sip", User: number, Host: host}
	u.Params.Set("user", "phone")

	return u
}

// TS 24.229 clause 5.4.3.2
// TS 24.229 clause 5.4.3.3
func assertedAlias(asserted sip.Address, sub cx.IMSSubscription, homeDomains homedomain.Domains) (sip.Address, bool) {
	number, global := globalNumber(asserted.URI)

	switch {
	case asserted.URI.IsTel() && global:
		return sip.Address{Display: asserted.Display, URI: phoneURI(number, userHome(sub, homeDomains))}, true
	case asserted.URI.IsTel() || !asserted.URI.IsSIP():
		return sip.Address{}, false
	case global:
		tel := sip.URI{Scheme: "tel", User: number}
		a := sip.Address{Display: asserted.Display, URI: tel}

		if pi, ok := profileIdentity(sub, identityKey(tel)); ok {
			if pi.Barred {
				return sip.Address{}, false
			}

			if pi.DisplayName != "" {
				a.Display = sip.Quote(pi.DisplayName)
			}
		}

		return a, true
	}

	tel, ok := telAlias(sub, identityKey(asserted.URI))
	if !ok {
		return sip.Address{}, false
	}

	u, err := sip.ParseURI(tel.Identity)
	if err != nil {
		return sip.Address{}, false
	}

	a := sip.Address{URI: u}
	if tel.DisplayName != "" {
		a.Display = sip.Quote(tel.DisplayName)
	}

	return a, true
}

func profileIdentity(sub cx.IMSSubscription, key string) (cx.ProfileIdentity, bool) {
	for _, profile := range sub.ServiceProfiles {
		for _, pi := range profile.PublicIdentities {
			if identityKeyOf(pi.Identity) == key {
				return pi, true
			}
		}
	}

	return cx.ProfileIdentity{}, false
}

// TS 29.228 clause 6.6.4
func telAlias(sub cx.IMSSubscription, key string) (cx.ProfileIdentity, bool) {
	for _, profile := range sub.ServiceProfiles {
		i := -1

		for k, pi := range profile.PublicIdentities {
			if identityKeyOf(pi.Identity) == key {
				i = k
				break
			}
		}

		if i < 0 {
			continue
		}

		self := profile.PublicIdentities[i]

		for _, pi := range profile.PublicIdentities {
			if pi.Barred || !strings.HasPrefix(strings.ToLower(pi.Identity), "tel:") || pi.AliasIdentityGroupID != self.AliasIdentityGroupID {
				continue
			}

			return pi, true
		}
	}

	return cx.ProfileIdentity{}, false
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}

	return s != ""
}

// TS 24.229 clause 5.4.3.2
func userHome(sub cx.IMSSubscription, homeDomains homedomain.Domains) string {
	host := ""

	for _, p := range sub.ServiceProfiles {
		for _, id := range p.PublicIdentities {
			u, err := sip.ParseURI(id.Identity)
			if err != nil || !u.IsSIP() || !homeDomains.Has(u.Host) {
				continue
			}

			if !id.Barred {
				return strings.ToLower(u.Host)
			}

			if host == "" {
				host = strings.ToLower(u.Host)
			}
		}
	}

	return cmp.Or(host, homeDomains.Primary())
}
