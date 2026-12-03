package n5policy

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/n5"
	"github.com/ellanetworks/ims/internal/pcftest"
	"github.com/ellanetworks/ims/internal/policy"
)

func emergencyRequest() policy.Request {
	r := callRequest(true)
	r.ServiceURN, r.Location = "urn:service:sos.police", true

	return r
}

var plmn = n5.PlmnIDNid{MCC: "001", MNC: "01"}

func TestLocation(t *testing.T) {
	for name, tc := range map[string]struct {
		n    n5.EventsNotification
		want policy.Location
	}{
		"E-UTRA": {
			n5.EventsNotification{
				UELoc: &n5.UserLocation{EutraLocation: &n5.EutraLocation{
					TAI: n5.Tai{PlmnID: plmn, TAC: "00ab"}, ECGI: n5.Ecgi{PlmnID: plmn, EutraCellID: "000000f"},
					UELocationTimestamp: "2026-11-30T12:00:00Z",
				}},
				UETimeZone: "-08:00+1",
			},
			policy.Location{
				Access: policy.AccessEPS, MCC: "001", MNC: "01", TAC: "00AB", CellID: "000000F",
				At: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), TimeZone: &policy.TimeZone{Offset: -8 * time.Hour, Daylight: 1},
			},
		},
		"NR": {
			n5.EventsNotification{
				UELoc: &n5.UserLocation{NrLocation: &n5.NrLocation{
					TAI: n5.Tai{PlmnID: plmn, TAC: "000001"}, NCGI: n5.Ncgi{PlmnID: plmn, NrCellID: "123456789"},
				}},
				UELocTime: "2026-11-30T12:00:00Z", UETimeZone: "+05:30",
			},
			policy.Location{
				Access: policy.Access5GS, MCC: "001", MNC: "01", TAC: "000001", CellID: "123456789",
				At: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), TimeZone: &policy.TimeZone{Offset: 5*time.Hour + 30*time.Minute},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := location(tc.n)
			if err != nil || got == nil || !reflect.DeepEqual(*got, tc.want) {
				t.Fatalf("location = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}

	for name, n := range map[string]n5.EventsNotification{
		"no 3GPP location": {UELoc: &n5.UserLocation{}},
		"bad time zone": {
			UELoc:      &n5.UserLocation{EutraLocation: &n5.EutraLocation{TAI: n5.Tai{PlmnID: plmn}, ECGI: n5.Ecgi{PlmnID: plmn}}},
			UETimeZone: "UTC+1",
		},
		"cell in other PLMN": {UELoc: &n5.UserLocation{EutraLocation: &n5.EutraLocation{
			TAI: n5.Tai{PlmnID: plmn}, ECGI: n5.Ecgi{PlmnID: n5.PlmnIDNid{MCC: "001", MNC: "02"}},
		}}},
	} {
		if got, err := location(n); err == nil {
			t.Errorf("%s: location = %+v, want an error", name, got)
		}
	}
}

// TS 29.514 clause 4.2.2.14
// TS 29.514 clause 4.2.2.18
func TestAuthorizeEmergency(t *testing.T) {
	f := newFixture(t)

	if _, err := f.b.Authorize(f.ctx(), f.b.NewSessionID(), "", emergencyRequest()); err != nil {
		t.Fatal(err)
	}

	req := f.pcf.Next(t).Create.AscReqData
	if req.ServURN != "sos.police" || !req.SuppFeat.Has(n5.FeatureNetLoc) {
		t.Fatalf("create %+v, want servUrn sos.police and NetLoc", req)
	}

	if !slices.Contains(req.EvSubsc.Events, n5.AfEventSubscription{Event: n5.EventANIReport, NotifMethod: n5.NotifOneTime}) ||
		!slices.Equal(req.EvSubsc.ReqAnis, []n5.RequiredAccessInfo{n5.AccessInfoUserLocation, n5.AccessInfoUETimeZone}) {
		t.Fatalf("evSubsc %+v, want ANI_REPORT once with the location and time zone", req.EvSubsc)
	}
}

func TestAuthorizeWithoutLocation(t *testing.T) {
	f := newFixture(t)

	if _, err := f.b.Authorize(f.ctx(), f.b.NewSessionID(), "", callRequest(true, audio())); err != nil {
		t.Fatal(err)
	}

	req := f.pcf.Next(t).Create.AscReqData
	if req.ServURN != "" || req.SuppFeat.Has(n5.FeatureNetLoc) || len(req.EvSubsc.ReqAnis) != 0 ||
		slices.ContainsFunc(req.EvSubsc.Events, func(e n5.AfEventSubscription) bool { return e.Event == n5.EventANIReport }) {
		t.Fatalf("create %+v, want no emergency or location fields", req)
	}
}

// TS 29.514 clause 4.2.2.14
func TestAuthorizeLocationInTheAnswer(t *testing.T) {
	loc := &n5.UserLocation{EutraLocation: &n5.EutraLocation{
		TAI: n5.Tai{PlmnID: plmn, TAC: "0001"}, ECGI: n5.Ecgi{PlmnID: plmn, EutraCellID: "0000001"},
	}}

	for name, tc := range map[string]struct {
		n           n5.EventsNotification
		unsupported bool
		cell        string
	}{
		"not supported": {n5.EventsNotification{NoNetLocSupp: n5.NetLocANRNotSupported}, true, ""},
		"location":      {n5.EventsNotification{EvNotifs: []n5.AfEventNotification{{Event: n5.EventANIReport}}, UELoc: loc}, false, "0000001"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.pcf.AnswerWith(func(r pcftest.Request) *n5.EventsNotification {
				n := tc.n
				n.EvSubsURI = r.URI + "/events-subscription"

				return &n
			})

			g, err := f.b.Authorize(f.ctx(), f.b.NewSessionID(), "", emergencyRequest())
			if err != nil {
				t.Fatal(err)
			}

			f.pcf.Next(t)

			if g.LocationUnsupported != tc.unsupported || (g.Location == nil) != (tc.cell == "") ||
				g.Location != nil && g.Location.CellID != tc.cell {
				t.Fatalf("grant %+v, want unsupported %t and cell %q", g, tc.unsupported, tc.cell)
			}
		})
	}
}

// TS 29.514 clause 4.2.5.11
func TestNotifyAccessNetworkInfo(t *testing.T) {
	f := newFixture(t)
	id := f.b.NewSessionID()

	g, err := f.b.Authorize(f.ctx(), id, "", emergencyRequest())
	if err != nil {
		t.Fatal(err)
	}

	f.pcf.Next(t)
	f.sink.add(id)

	for name, tc := range map[string]struct {
		n    n5.EventsNotification
		kind policy.EventKind
		cell string
	}{
		"location": {
			n5.EventsNotification{
				EvNotifs: []n5.AfEventNotification{{Event: n5.EventANIReport}},
				UELoc: &n5.UserLocation{NrLocation: &n5.NrLocation{
					TAI: n5.Tai{PlmnID: plmn, TAC: "000001"}, NCGI: n5.Ncgi{PlmnID: plmn, NrCellID: "000000010"},
				}},
			},
			policy.EventAccessNetworkInfo, "000000010",
		},
		"no location": {n5.EventsNotification{EvNotifs: []n5.AfEventNotification{{Event: n5.EventANIReport}}}, policy.EventAccessNetworkInfoFailure, ""},
		"not supported": {
			n5.EventsNotification{EvNotifs: []n5.AfEventNotification{{Event: n5.EventANIReport}}, NoNetLocSupp: n5.NetLocLocNotSupported},
			policy.EventAccessNetworkInfoFailure, "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := f.pcf.Notify(f.ctx(), g.Ref, tc.n)
			if err != nil || res.Status != http.StatusNoContent {
				t.Fatalf("notify = %+v, %v, want 204", res, err)
			}

			n := <-f.sink.notifies
			if !slices.Equal(n.e.Kinds, []policy.EventKind{tc.kind}) || (n.e.Location == nil) != (tc.cell == "") ||
				n.e.Location != nil && n.e.Location.CellID != tc.cell {
				t.Fatalf("event %+v, want %s with cell %q", n.e, tc.kind, tc.cell)
			}
		})
	}
}

func TestUpdateKeepsTheLocationSubscription(t *testing.T) {
	f := newFixture(t)
	id := f.b.NewSessionID()

	g, err := f.b.Authorize(f.ctx(), id, "", emergencyRequest())
	if err != nil {
		t.Fatal(err)
	}

	f.pcf.Next(t)

	update := callRequest(false, audio())
	update.ServiceURN = "urn:service:sos.police"

	if _, err := f.b.Authorize(f.ctx(), id, g.Ref, update); err != nil {
		t.Fatal(err)
	}

	if patch := string(f.pcf.Next(t).Patch); strings.Contains(patch, "evSubsc") {
		t.Fatalf("patch %s, want the event subscription untouched", patch)
	}
}

// TS 29.514 clause 4.2.2.18
func TestAuthorizeNonEmergency(t *testing.T) {
	f := newFixture(t)
	f.pcf.RefuseWhen(func(pcftest.Request) *pcftest.Failure {
		return &pcftest.Failure{Status: http.StatusForbidden, Cause: n5.CauseUnauthorizedNonEmergencySession}
	})

	if _, err := f.b.Authorize(f.ctx(), f.b.NewSessionID(), "", callRequest(true, audio())); !errors.Is(err, policy.ErrNonEmergency) {
		t.Fatalf("Authorize = %v, want ErrNonEmergency", err)
	}
}
