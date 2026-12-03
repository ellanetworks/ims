package n5policy

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/n5"
	"github.com/ellanetworks/ims/internal/policy"
)

const serviceURNPrefix = "urn:service:"

// TS 29.514 clause 4.2.5.11
// TS 29.571 clause 5.4.4.7
func location(n n5.EventsNotification) (*policy.Location, error) {
	if n.UELoc == nil {
		return nil, nil
	}

	var (
		loc      policy.Location
		tai      n5.Tai
		cellPLMN n5.PlmnIDNid
		at       string
	)

	switch l := n.UELoc; {
	case l.EutraLocation != nil:
		loc.Access, tai, cellPLMN, at = policy.AccessEPS, l.EutraLocation.TAI, l.EutraLocation.ECGI.PlmnID, l.EutraLocation.UELocationTimestamp
		loc.CellID = strings.ToUpper(l.EutraLocation.ECGI.EutraCellID)
	case l.NrLocation != nil:
		loc.Access, tai, cellPLMN, at = policy.Access5GS, l.NrLocation.TAI, l.NrLocation.NCGI.PlmnID, l.NrLocation.UELocationTimestamp
		loc.CellID = strings.ToUpper(l.NrLocation.NCGI.NrCellID)
	default:
		return nil, errors.New("ueLoc without eutraLocation or nrLocation")
	}

	if cellPLMN.MCC != tai.PlmnID.MCC || cellPLMN.MNC != tai.PlmnID.MNC {
		return nil, fmt.Errorf("cell PLMN %s%s differs from the TAI PLMN %s%s", cellPLMN.MCC, cellPLMN.MNC, tai.PlmnID.MCC, tai.PlmnID.MNC)
	}

	loc.MCC, loc.MNC, loc.TAC = tai.PlmnID.MCC, tai.PlmnID.MNC, strings.ToUpper(tai.TAC)

	if t := cmpOr(at, n.UELocTime); t != "" {
		parsed, err := time.Parse(time.RFC3339, t)
		if err != nil {
			return nil, fmt.Errorf("ueLocTime %q: %w", t, err)
		}

		loc.At = parsed
	}

	tz, err := timeZone(n.UETimeZone)
	if err != nil {
		return nil, err
	}

	loc.TimeZone = tz

	return &loc, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}

	return b
}

var timeZoneFormat = regexp.MustCompile(`^([+-])(\d{2}):(\d{2})(?:\+([12]))?$`)

// TS 29.571 clause 5.2.2
// RFC 3339 section 5.6
func timeZone(s string) (*policy.TimeZone, error) {
	if s == "" {
		return nil, nil
	}

	m := timeZoneFormat.FindStringSubmatch(s)
	if m == nil {
		return nil, fmt.Errorf("ueTimeZone %q", s)
	}

	hours, _ := strconv.Atoi(m[2])
	minutes, _ := strconv.Atoi(m[3])

	offset := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	if m[1] == "-" {
		offset = -offset
	}

	tz := &policy.TimeZone{Offset: offset}
	if m[4] != "" {
		tz.Daylight = m[4][0] - '0'
	}

	return tz, nil
}

// TS 29.514 clause 4.2.2.14
func locationUnsupported(n *n5.EventsNotification) bool {
	return n != nil && (n.NoNetLocSupp == n5.NetLocANRNotSupported || n.NoNetLocSupp == n5.NetLocLocNotSupported)
}
