package rxpolicy

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/core/diameter/tgpp"
	"github.com/ellanetworks/ims/internal/policy"
)

func TestLocation(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	for name, tc := range map[string]struct {
		uli  []byte
		tz   []byte
		want policy.Location
	}{
		"TAI and ECGI": {
			uli:  []byte{130, 0x00, 0xf1, 0x10, 0x00, 0x01, 0x00, 0xf1, 0x10, 0x0a, 0xbc, 0xde, 0xf1},
			want: policy.Location{Access: policy.AccessEPS, MCC: "001", MNC: "01", TAC: "0001", CellID: "ABCDEF1", At: at},
		},
		"ECGI with a three-digit MNC": {
			uli:  []byte{129, 0x13, 0x00, 0x14, 0x00, 0x00, 0x00, 0x01},
			want: policy.Location{Access: policy.AccessEPS, MCC: "310", MNC: "410", CellID: "0000001", At: at},
		},
		"TAI": {
			uli:  []byte{128, 0x00, 0xf1, 0x10, 0x12, 0x34},
			want: policy.Location{Access: policy.AccessEPS, MCC: "001", MNC: "01", TAC: "1234", At: at},
		},
		"5GS TAI and NCGI": {
			uli:  []byte{137, 0x00, 0xf1, 0x10, 0x00, 0x00, 0x01, 0x00, 0xf1, 0x10, 0xf1, 0x23, 0x45, 0x67, 0x89},
			want: policy.Location{Access: policy.Access5GS, MCC: "001", MNC: "01", TAC: "000001", CellID: "123456789", At: at},
		},
		"NCGI": {
			uli:  []byte{135, 0x00, 0xf1, 0x10, 0x00, 0x00, 0x00, 0x00, 0x10},
			want: policy.Location{Access: policy.Access5GS, MCC: "001", MNC: "01", CellID: "000000010", At: at},
		},
		"time zone east with daylight saving": {
			uli: []byte{128, 0x00, 0xf1, 0x10, 0x00, 0x01},
			tz:  []byte{0x80, 0x01},
			want: policy.Location{
				Access: policy.AccessEPS, MCC: "001", MNC: "01", TAC: "0001", At: at,
				TimeZone: &policy.TimeZone{Offset: 2 * time.Hour, Daylight: 1},
			},
		},
		"time zone west": {
			uli: []byte{128, 0x00, 0xf1, 0x10, 0x00, 0x01},
			tz:  []byte{0x1a, 0x00},
			want: policy.Location{
				Access: policy.AccessEPS, MCC: "001", MNC: "01", TAC: "0001", At: at,
				TimeZone: &policy.TimeZone{Offset: -(5*time.Hour + 15*time.Minute)},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := location(rx.UserLocation{UserLocationInfo: tc.uli, UserLocationInfoTime: at, MSTimeZone: tc.tz})
			if err != nil || got == nil || !reflect.DeepEqual(*got, tc.want) {
				t.Fatalf("location = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestLocationInvalid(t *testing.T) {
	for name, uli := range map[string][]byte{
		"eNodeB ID":          {131, 0x00, 0xf1, 0x10, 0x00, 0x00, 0x01},
		"short TAI":          {128, 0x00, 0xf1, 0x10, 0x00},
		"short ECGI":         {130, 0x00, 0xf1, 0x10, 0x00, 0x01, 0x00, 0xf1, 0x10, 0x0a},
		"non-BCD PLMN":       {128, 0xa0, 0xf1, 0x10, 0x00, 0x01},
		"cell in other PLMN": {130, 0x00, 0xf1, 0x10, 0x00, 0x01, 0x00, 0xf2, 0x10, 0x00, 0x00, 0x00, 0x01},
	} {
		if got, err := location(rx.UserLocation{UserLocationInfo: uli}); err == nil {
			t.Errorf("%s: location = %+v, want an error", name, got)
		}
	}

	if _, err := location(rx.UserLocation{UserLocationInfo: []byte{128, 0x00, 0xf1, 0x10, 0x00, 0x01}, MSTimeZone: []byte{0x80, 0x03}}); err == nil {
		t.Error("spare daylight saving time accepted")
	}

	if got, err := location(rx.UserLocation{}); got != nil || err != nil {
		t.Errorf("location without 3GPP-User-Location-Info = %+v, %v; want none", got, err)
	}
}

// TS 29.214 clause 4.4.6.7
func TestEventAccessNetworkInfo(t *testing.T) {
	e := event(rx.ReAuthRequest{
		SpecificActions: []rx.SpecificAction{rx.ActionAccessNetworkInfoReport},
		Location:        rx.UserLocation{UserLocationInfo: []byte{130, 0x00, 0xf1, 0x10, 0x00, 0x01, 0x00, 0xf1, 0x10, 0x00, 0x00, 0x00, 0x07}},
	})
	if !slices.Equal(e.Kinds, []policy.EventKind{policy.EventAccessNetworkInfo}) || e.Location == nil || e.Location.CellID != "0000007" {
		t.Fatalf("event = %+v, want the access network information with cell 0000007", e)
	}

	for name, r := range map[string]rx.ReAuthRequest{
		"failure": {SpecificActions: []rx.SpecificAction{rx.ActionIndicationOfAccessNetworkInfoReportFailure}},
		"no location": {
			SpecificActions: []rx.SpecificAction{rx.ActionAccessNetworkInfoReport},
		},
		"unusable location": {
			SpecificActions: []rx.SpecificAction{rx.ActionAccessNetworkInfoReport},
			Location:        rx.UserLocation{UserLocationInfo: []byte{131, 0x00, 0xf1, 0x10, 0x00, 0x00, 0x01}},
		},
	} {
		if e := event(r); !slices.Equal(e.Kinds, []policy.EventKind{policy.EventAccessNetworkInfoFailure}) || e.Location != nil {
			t.Errorf("%s: event = %+v, want only the failure", name, e)
		}
	}
}

// TS 29.214 clause 5.5.1
func TestClassifyNonEmergency(t *testing.T) {
	err := classify(&rx.ResultError{Result: tgpp.Experimental(tgpp.ResultUnauthorizedNonEmergencySession)})
	if !errors.Is(err, policy.ErrNonEmergency) || errors.Is(err, policy.ErrRefused) {
		t.Fatalf("classify = %v, want ErrNonEmergency only", err)
	}
}

type aaPCRF struct {
	aars   []rx.AARequest
	answer func(req *diameter.Message, id diameter.Identity) (*diameter.Message, error)
}

func (p *aaPCRF) Identity() diameter.Identity {
	return diameter.Identity{OriginHost: "ims.ims.example.org", OriginRealm: "ims.example.org"}
}

func (p *aaPCRF) NewSessionID() string { return "ims.ims.example.org;1;1" }

func (p *aaPCRF) Send(_ context.Context, req *diameter.Message, _ ...diameter.RequestOption) (*diameter.Message, error) {
	aar, err := rx.ParseAARequest(req)
	if err != nil {
		return nil, err
	}

	p.aars = append(p.aars, aar)

	return p.answer(req, diameter.Identity{OriginHost: pcrf1, OriginRealm: pcrfRealm})
}

// TS 29.214 clause 4.4.1
// TS 29.214 clause 4.4.6.7
// TS 29.214 clause 5.3.23
func TestAuthorizeEmergency(t *testing.T) {
	unsupported := rx.NetLocAccessNotSupported

	for name, tc := range map[string]struct {
		netLoc *rx.NetLocAccessSupport
		want   bool
	}{
		"location coming":     {nil, false},
		"location not served": {&unsupported, true},
	} {
		t.Run(name, func(t *testing.T) {
			p := &aaPCRF{answer: func(req *diameter.Message, id diameter.Identity) (*diameter.Message, error) {
				return rx.NewAAAnswer(req, id, rx.AAAnswer{NetLocAccessSupport: tc.netLoc})
			}}
			b := New(Config{Diameter: p, Realm: func() string { return pcrfRealm }})

			g, err := b.Authorize(context.Background(), "s1", "", policy.Request{
				UE: ue, Initial: true, ServiceURN: "urn:service:sos.police", Location: true,
			})
			if err != nil {
				t.Fatal(err)
			}

			if g.LocationUnsupported != tc.want {
				t.Errorf("LocationUnsupported = %t, want %t", g.LocationUnsupported, tc.want)
			}

			aar := p.aars[0]
			if aar.ServiceURN != "sos.police" || !slices.Contains(aar.SpecificActions, rx.ActionAccessNetworkInfoReport) ||
				!slices.Equal(aar.RequiredAccessInfo, []rx.RequiredAccessInfo{rx.RequiredUserLocation, rx.RequiredMSTimeZone}) ||
				aar.Features&rx.FeatureNetLoc == 0 {
				t.Fatalf("AAR %+v, want Service-URN sos.police, ACCESS_NETWORK_INFO_REPORT, the location and time zone, NetLoc", aar)
			}
		})
	}
}

func TestAuthorizeWithoutLocation(t *testing.T) {
	p := &aaPCRF{answer: func(req *diameter.Message, id diameter.Identity) (*diameter.Message, error) {
		return rx.NewAAAnswer(req, id, rx.AAAnswer{})
	}}
	b := New(Config{Diameter: p, Realm: func() string { return pcrfRealm }})

	if _, err := b.Authorize(context.Background(), "s1", "", policy.Request{UE: ue, Initial: true}); err != nil {
		t.Fatal(err)
	}

	aar := p.aars[0]
	if aar.ServiceURN != "" || slices.Contains(aar.SpecificActions, rx.ActionAccessNetworkInfoReport) ||
		len(aar.RequiredAccessInfo) != 0 || aar.Features&rx.FeatureNetLoc != 0 {
		t.Fatalf("AAR %+v, want no emergency or location fields", aar)
	}
}

// TS 29.214 clause 5.5.1
func TestAuthorizeNonEmergency(t *testing.T) {
	p := &aaPCRF{answer: func(req *diameter.Message, id diameter.Identity) (*diameter.Message, error) {
		return rx.NewAAErrorAnswer(req, id, rx.AAError{
			ResultError: rx.ResultError{Result: tgpp.Experimental(tgpp.ResultUnauthorizedNonEmergencySession)},
		})
	}}
	b := New(Config{Diameter: p, Realm: func() string { return pcrfRealm }})

	if _, err := b.Authorize(context.Background(), "s1", "", policy.Request{UE: ue, Initial: true}); !errors.Is(err, policy.ErrNonEmergency) {
		t.Fatalf("Authorize = %v, want ErrNonEmergency", err)
	}
}
