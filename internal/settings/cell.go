package settings

import (
	"strings"
)

type RAT string

const (
	RATEUTRA RAT = "eutra"
	RATNR    RAT = "nr"
)

const (
	eciHexDigits = 7
	nciHexDigits = 9
)

type PLMN struct {
	MCC string
	MNC string
}

// TS 23.003 clause 19.6
// TS 23.003 clause 19.6A
type Cell struct {
	RAT      RAT
	PLMN     PLMN
	Identity string
}

func (p PLMN) Validate(field string) error {
	switch {
	case !isDigits(p.MCC) || len(p.MCC) != 3:
		return invalidf("%s.mcc must be 3 digits", field)
	case !isDigits(p.MNC) || len(p.MNC) < 2 || len(p.MNC) > 3:
		return invalidf("%s.mnc must be 2 or 3 digits", field)
	}

	return nil
}

func (p PLMN) String() string {
	return p.MCC + "-" + p.MNC
}

// TS 23.003 clause 19.6
// TS 23.003 clause 19.6A
func (c Cell) Validate(field string) error {
	if err := c.PLMN.Validate(field); err != nil {
		return err
	}

	switch c.RAT {
	case RATEUTRA:
		if !isUpperHex(c.Identity, eciHexDigits) {
			return invalidf("%s.cell_identity must be the 28-bit E-UTRAN cell identity in %d hexadecimal digits", field,
				eciHexDigits)
		}
	case RATNR:
		if !isUpperHex(c.Identity, nciHexDigits) {
			return invalidf("%s.cell_identity must be the 36-bit NR cell identity in %d hexadecimal digits", field,
				nciHexDigits)
		}
	default:
		return invalidf("%s.rat must be %s or %s", field, RATEUTRA, RATNR)
	}

	return nil
}

func (c Cell) String() string {
	return c.PLMN.String() + "-" + c.Identity
}

func isUpperHex(s string, digits int) bool {
	return len(s) == digits && !strings.ContainsFunc(s, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'A' || r > 'F')
	})
}
