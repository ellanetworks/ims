package settings

import "time"

const maxSIPMessageRetentionDays = 365

type SIPMessages struct {
	Enabled       bool
	RetentionDays int
}

func DefaultSIPMessages() SIPMessages {
	return SIPMessages{Enabled: true, RetentionDays: 1}
}

func (m SIPMessages) Retention() time.Duration {
	return days(m.RetentionDays)
}

func (m SIPMessages) Validate() error {
	if m.RetentionDays < 1 || m.RetentionDays > maxSIPMessageRetentionDays {
		return invalidf("SIP message retention must be 1 to %d days", maxSIPMessageRetentionDays)
	}

	return nil
}
