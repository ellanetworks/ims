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
		{SIPMessages{Enabled: false, RetentionDays: 365}, true},
		{SIPMessages{RetentionDays: 0}, false},
		{SIPMessages{RetentionDays: 366}, false},
	} {
		err := tc.m.Validate()
		if (err == nil) != tc.valid || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("Validate(%+v) = %v, want valid %v", tc.m, err, tc.valid)
		}
	}
}

func TestSIPMessagesDefaults(t *testing.T) {
	d := DefaultSIPMessages()
	if !d.Enabled || d.Retention() != 24*time.Hour {
		t.Errorf("defaults = %+v, retention %v", d, d.Retention())
	}
}
