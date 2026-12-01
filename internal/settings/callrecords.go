package settings

import "time"

const maxRetentionDays = 3650

// 47 CFR 9.10(k)
const DefaultEmergencyRetentionDays = 731

type CallRecords struct {
	RetentionDays          int
	EmergencyRetentionDays int
}

func (c CallRecords) Retention() time.Duration {
	return days(c.RetentionDays)
}

func (c CallRecords) EmergencyRetention() time.Duration {
	return days(c.EmergencyRetentionDays)
}

func days(n int) time.Duration {
	return time.Duration(n) * 24 * time.Hour
}

func (c CallRecords) Validate() error {
	if c.RetentionDays < 1 || c.RetentionDays > maxRetentionDays {
		return invalidf("call record retention must be 1 to %d days", maxRetentionDays)
	}

	if c.EmergencyRetentionDays < 1 || c.EmergencyRetentionDays > maxRetentionDays {
		return invalidf("emergency call record retention must be 1 to %d days", maxRetentionDays)
	}

	return nil
}
