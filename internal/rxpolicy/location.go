package rxpolicy

import (
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/ims/internal/policy"
)

const (
	locationTAI        = 128
	locationECGI       = 129
	locationTAIECGI    = 130
	locationNCGI       = 135
	location5GSTAI     = 136
	location5GSTAINCGI = 137

	plmnOctets   = 3
	taiOctets    = plmnOctets + 2
	ecgiOctets   = plmnOctets + 4
	tai5GSOctets = plmnOctets + 3
	ncgiOctets   = plmnOctets + 5
)

// TS 29.061 clause 16.4.7.2
// TS 29.214 clause 5.4.0
func location(l rx.UserLocation) (*policy.Location, error) {
	if len(l.UserLocationInfo) == 0 {
		return nil, nil
	}

	loc := &policy.Location{At: l.UserLocationInfoTime}
	kind, data := l.UserLocationInfo[0], l.UserLocationInfo[1:]

	var err error

	switch kind {
	case locationTAI:
		loc.Access = policy.AccessEPS
		err = tai(loc, data, 2)
	case locationECGI:
		loc.Access = policy.AccessEPS
		err = cell(loc, data, 4, 28)
	case locationTAIECGI:
		loc.Access = policy.AccessEPS
		if err = tai(loc, data, 2); err == nil {
			err = cell(loc, data[min(len(data), taiOctets):], 4, 28)
		}
	case locationNCGI:
		loc.Access = policy.Access5GS
		err = cell(loc, data, 5, 36)
	case location5GSTAI:
		loc.Access = policy.Access5GS
		err = tai(loc, data, 3)
	case location5GSTAINCGI:
		loc.Access = policy.Access5GS
		if err = tai(loc, data, 3); err == nil {
			err = cell(loc, data[min(len(data), tai5GSOctets):], 5, 36)
		}
	default:
		return nil, fmt.Errorf("3GPP-User-Location-Info: geographic location type %d", kind)
	}

	if err != nil {
		return nil, fmt.Errorf("3GPP-User-Location-Info: %w", err)
	}

	if loc.TimeZone, err = timeZone(l.MSTimeZone); err != nil {
		return nil, err
	}

	return loc, nil
}

// TS 29.274 clause 8.21.4
// TS 38.413 clause 9.3.3.11
func tai(loc *policy.Location, data []byte, tacOctets int) error {
	if len(data) < plmnOctets+tacOctets {
		return fmt.Errorf("TAI of %d octets", len(data))
	}

	if err := plmn(loc, data[:plmnOctets]); err != nil {
		return err
	}

	loc.TAC = strings.ToUpper(hex.EncodeToString(data[plmnOctets : plmnOctets+tacOctets]))

	return nil
}

// TS 29.274 clause 8.21.5
// TS 38.413 clause 9.3.1.7
func cell(loc *policy.Location, data []byte, idOctets, bits int) error {
	if len(data) < plmnOctets+idOctets {
		return fmt.Errorf("cell global identity of %d octets", len(data))
	}

	mcc, mnc := loc.MCC, loc.MNC

	if err := plmn(loc, data[:plmnOctets]); err != nil {
		return err
	}

	if mcc != "" && (mcc != loc.MCC || mnc != loc.MNC) {
		return fmt.Errorf("cell PLMN %s%s differs from the TAI PLMN %s%s", loc.MCC, loc.MNC, mcc, mnc)
	}

	var id uint64
	for _, b := range data[plmnOctets : plmnOctets+idOctets] {
		id = id<<8 | uint64(b)
	}

	id &= 1<<bits - 1
	loc.CellID = fmt.Sprintf("%0*X", (bits+3)/4, id)

	return nil
}

// TS 29.274 clause 8.21.4
func plmn(loc *policy.Location, b []byte) error {
	digits := []byte{b[0] & 0x0f, b[0] >> 4, b[1] & 0x0f, b[2] & 0x0f, b[2] >> 4, b[1] >> 4}

	var sb strings.Builder

	for i, d := range digits {
		switch {
		case i == 5 && d == 0x0f:
		case d > 9:
			return fmt.Errorf("PLMN identity %X", b)
		default:
			sb.WriteByte('0' + d)
		}
	}

	s := sb.String()
	loc.MCC, loc.MNC = s[:3], s[3:]

	return nil
}

// TS 29.274 clause 8.44
// TS 23.040 clause 9.2.3.11
func timeZone(b []byte) (*policy.TimeZone, error) {
	if len(b) == 0 {
		return nil, nil
	}

	if len(b) != 2 {
		return nil, fmt.Errorf("3GPP-MS-TimeZone of %d octets", len(b))
	}

	tens, units := b[0]&0x07, b[0]>>4
	if units > 9 || b[1]&0x03 == 0x03 {
		return nil, fmt.Errorf("3GPP-MS-TimeZone %X", b)
	}

	offset := time.Duration(tens*10+units) * 15 * time.Minute
	if b[0]&0x08 != 0 {
		offset = -offset
	}

	return &policy.TimeZone{Offset: offset, Daylight: b[1] & 0x03}, nil
}
