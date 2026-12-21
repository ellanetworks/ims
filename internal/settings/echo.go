package settings

import (
	"slices"
	"strings"
)

const minEchoDigits = 2

type Echo struct {
	Enabled bool
	Number  string
}

func (e Echo) Validate() error {
	digits := strings.TrimPrefix(e.Number, "+")

	switch {
	case e.Number == "" && e.Enabled:
		return invalidf("echo.number is required when echo is enabled")
	case e.Number != "" && (!isDigits(digits) || len(digits) < minEchoDigits || len(digits) > maxE164Digits):
		return invalidf("echo.number must be %d to %d digits, optionally after a +", minEchoDigits, maxE164Digits)
	}

	return nil
}

func (s Settings) validateEcho() error {
	e := s.Operator.Echo
	if !e.Enabled {
		return nil
	}

	digits := strings.TrimPrefix(e.Number, "+")

	switch {
	case slices.ContainsFunc(s.Emergency.Numbers, func(n EmergencyNumber) bool { return n.Number == e.Number }):
		return conflictf("echo.number %s is an emergency number", e.Number)
	case s.IPSMGW.Number != "" && s.IPSMGW.Number == digits:
		return conflictf("echo.number %s is the number of the IP-SM-GW", e.Number)
	}

	return nil
}
