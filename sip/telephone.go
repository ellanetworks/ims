package sip

import (
	"net/url"
	"strings"
)

type TelephoneNumber struct {
	Number  string
	Context string
	Params  Params
}

// RFC 3966 section 3
// RFC 3966 section 5.1.5
// RFC 3261 section 19.1.6
func (u URI) TelephoneNumber() (TelephoneNumber, bool) {
	switch {
	case u.IsTel():
		var t TelephoneNumber

		for _, p := range u.Params {
			if strings.EqualFold(p.Name, "phone-context") {
				t.Context = p.Value
			} else {
				t.Params = append(t.Params, p)
			}
		}

		t.Number = u.User

		return t, true
	case u.IsSIP():
		if user, _ := u.Params.Get("user"); !strings.EqualFold(user, "phone") {
			return TelephoneNumber{}, false
		}

		user := u.User
		if unescaped, err := url.PathUnescape(user); err == nil {
			user = unescaped
		}

		number, rest, _ := strings.Cut(user, ";")
		t := TelephoneNumber{Number: number}

		for p := range strings.SplitSeq(rest, ";") {
			name, value, _ := strings.Cut(p, "=")

			switch {
			case name == "":
			case strings.EqualFold(name, "phone-context"):
				t.Context = value
			default:
				t.Params = append(t.Params, Param{Name: name, Value: value})
			}
		}

		if t.Context == "" {
			t.Context = u.Host
		}

		return t, number != ""
	}

	return TelephoneNumber{}, false
}

// RFC 3966 section 5.1.1
func WithoutVisualSeparators(number string) string {
	return strings.Map(func(c rune) rune {
		if strings.ContainsRune("-.()", c) {
			return -1
		}

		return c
	}, number)
}
