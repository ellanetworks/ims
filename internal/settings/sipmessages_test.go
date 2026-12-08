package settings

import (
	"errors"
	"testing"
	"time"
)

func TestSIPMessagesValidate(t *testing.T) {
	for _, tc := range []struct {
		m     SIPMessages
		valid bool
	}{
		{DefaultSIPMessages(), true},
		{SIPMessages{Enabled: false, RetentionDays: 365, MaxSizeGB: 1000}, true},
		{SIPMessages{RetentionDays: 0, MaxSizeGB: 10}, false},
		{SIPMessages{RetentionDays: 366, MaxSizeGB: 10}, false},
		{SIPMessages{RetentionDays: 1, MaxSizeGB: 0}, false},
		{SIPMessages{RetentionDays: 1, MaxSizeGB: 1001}, false},
	} {
		err := tc.m.Validate()
		if (err == nil) != tc.valid || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("Validate(%+v) = %v, want valid %v", tc.m, err, tc.valid)
		}
	}
}

func TestSIPMessagesDefaults(t *testing.T) {
	d := DefaultSIPMessages()
	if !d.Enabled || d.Retention() != 24*time.Hour || d.MaxBytes() != 10<<30 {
		t.Errorf("defaults = %+v, retention %v, max %d", d, d.Retention(), d.MaxBytes())
	}
}
