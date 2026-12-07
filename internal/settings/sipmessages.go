package settings

import "time"

const (
	maxSIPMessageRetentionDays = 365
	maxSIPMessageSizeGB        = 1000
)

type SIPMessages struct {
	Enabled       bool
	RetentionDays int
	MaxSizeGB     int
}

func DefaultSIPMessages() SIPMessages {
	return SIPMessages{Enabled: true, RetentionDays: 1, MaxSizeGB: 10}
}

func (m SIPMessages) Retention() time.Duration {
	return days(m.RetentionDays)
}

func (m SIPMessages) MaxBytes() int64 {
	return int64(m.MaxSizeGB) << 30
}

func (m SIPMessages) Validate() error {
	if m.RetentionDays < 1 || m.RetentionDays > maxSIPMessageRetentionDays {
		return invalidf("SIP message retention must be 1 to %d days", maxSIPMessageRetentionDays)
	}

	if m.MaxSizeGB < 1 || m.MaxSizeGB > maxSIPMessageSizeGB {
		return invalidf("the SIP message size limit must be 1 to %d GB", maxSIPMessageSizeGB)
	}

	return nil
}
