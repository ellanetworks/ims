package n5policy

import (
	"testing"

	"github.com/ellanetworks/ims/internal/n5"
	"github.com/ellanetworks/ims/internal/policy"
)

// TS 29.514 clause 4.2.2.18
// TS 29.571 clause 5.3.2
func TestIdentities(t *testing.T) {
	for name, tc := range map[string]struct {
		ids  []n5.UEIdentityInfo
		want *policy.Identities
	}{
		"all": {
			[]n5.UEIdentityInfo{{SUPI: "imsi-001010000000001", GPSI: "msisdn-15551230001", PEI: "imeisv-3531480000000101"}},
			&policy.Identities{MSISDN: "15551230001", IMSI: "001010000000001", IMEI: "3531480000000101"},
		},
		"IMEI only":   {[]n5.UEIdentityInfo{{PEI: "imei-353148000000010"}}, &policy.Identities{IMEI: "353148000000010"}},
		"NAI and MAC": {[]n5.UEIdentityInfo{{SUPI: "nai-user@example.org", PEI: "mac-00-11-22-33-44-55"}}, nil},
		"none":        {nil, nil},
	} {
		got := identities(tc.ids)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%s: identities = %+v, want %+v", name, got, tc.want)
		}
	}
}
