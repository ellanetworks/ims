package rxpolicy

import (
	"testing"

	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/ims/internal/policy"
)

// TS 29.214 clause A.5
func TestIdentities(t *testing.T) {
	a := rx.AAAnswer{
		SubscriptionIDs: []rx.SubscriptionID{
			{Type: rx.SubscriptionIDIMSI, Data: "001010000000001"},
			{Type: rx.SubscriptionIDE164, Data: "15551230001"},
			{Type: rx.SubscriptionIDNAI, Data: "user@example.org"},
		},
		UserEquipmentInfo: &rx.UserEquipmentInfo{Type: rx.UserEquipmentIMEISV, Value: []byte("3531480000000101")},
	}

	want := policy.Identities{MSISDN: "15551230001", IMSI: "001010000000001", IMEI: "3531480000000101"}
	if got := identities(a); got == nil || *got != want {
		t.Fatalf("identities = %+v, want %+v", got, want)
	}

	if got := identities(rx.AAAnswer{UserEquipmentInfo: &rx.UserEquipmentInfo{Type: rx.UserEquipmentMAC, Value: []byte{1}}}); got != nil {
		t.Fatalf("identities of a MAC only = %+v, want none", got)
	}
}
