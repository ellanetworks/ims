//go:build linux && (amd64 || arm64)

package integration

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/api"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip/imsxml"
	"github.com/ellanetworks/ims/testue"
	"github.com/ellanetworks/ims/ue"
)

func (s *scene) enableEmergency() {
	s.t.Helper()

	var trunk struct {
		Result struct {
			ID string `json:"id"`
		} `json:"result"`
	}

	s.post("/api/v1/sip-trunks", map[string]any{
		"name": "PSAP", "addresses": []map[string]any{{"host": "192.0.2.91", "transport": "tcp"}},
		"domain": "psap." + carrierDomain, "trusted": true, "emergency": true, "keepalive_interval": 0,
	}, &trunk)
	s.post("/api/v1/emergency-routes", map[string]any{
		"name": "Default", "trunks": []string{trunk.Result.ID},
	}, nil)

	e := settings.DefaultEmergency()

	body := api.Emergency{
		Enabled: true, Reason: e.Reason, ServiceURNs: e.ServiceURNs,
		Provider: &api.ProviderInfo{Name: "Example Mobile", Contact: "tel:+15550100", Languages: []string{"en"}},
	}

	for _, n := range e.Numbers {
		body.Numbers = append(body.Numbers, api.EmergencyNumber{Number: n.Number, ServiceURN: n.ServiceURN, Action: string(n.Action)})
	}

	s.put("/api/v1/emergency", body)
}

func (s *scene) emergencyUE(i int, of subscriber) *testue.UE {
	s.t.Helper()

	return s.newDevice(i, of, false, testue.Config{Emergency: true, MMTel: testue.MMTelConfig{AcceptCalls: true}})
}

// TS 24.229 clause 5.2.10.5
func alternativeService(t *testing.T, ctx context.Context, c *testue.Call, urn string) {
	t.Helper()

	res, err := c.Wait(ctx)
	if rerr, ok := errors.AsType[*ue.ResponseError](err); !ok || rerr.Response.StatusCode != 380 {
		t.Fatalf("Wait = %v, %v, want 380", res, err)
	}

	if contacts, _ := res.Header.Contacts(); len(contacts) != 1 || contacts[0].URI.String() != urn {
		t.Errorf("Contact = %q, want <%s>", res.Header.Values("Contact"), urn)
	}

	doc, err := imsxml.Decode(res.Body)
	if err != nil || doc.AlternativeService == nil || !doc.AlternativeService.HasType(imsxml.TypeEmergency) {
		t.Errorf("380 body %q, %v: want an emergency alternative service", res.Body, err)
	}

	ended(t, c, testue.Rejected)
}

// TS 24.229 clause 5.2.10.5
// TS 23.167 clause 6.1
func TestEmergencyWhileDisabled(t *testing.T) {
	s := newScene(t)
	ctx := s.ctx()

	a := s.caller(0, false, testue.Config{})

	for target, urn := range map[string]string{
		"urn:service:sos":                     settings.SOSURN,
		"urn:service:sos.fire":                settings.SOSURN + ".fire",
		"tel:911;phone-context=" + domain:     settings.SOSURN,
		"sip:112@" + domain + ";user=phone":   settings.SOSURN,
		"urn:service:sos.unknown-sub-service": settings.SOSURN,
	} {
		alternativeService(t, ctx, invite(t, a, target, testue.CallOptions{}), urn)
	}

	e := s.emergencyUE(1, subscriberAt(0))

	err := e.Register(ctx)
	if rerr, ok := errors.AsType[*ue.ResponseError](err); !ok || rerr.Response.StatusCode != 403 {
		t.Fatalf("emergency Register = %v, want 403", err)
	}

	b := s.caller(1, false, testue.Config{})
	connect(t, ctx, b, a, phone(0), testue.CallOptions{})
}

// TS 24.229 clause 5.1.6.2
// TS 24.229 clause 5.2.10.1
// TS 24.229 clause 5.4.8.2
func TestEmergencyRegistrationBesideTheNormalOne(t *testing.T) {
	for name, host := range map[string]int{"another address": 2, "the same address": 0} {
		t.Run(name, func(t *testing.T) {
			s := newScene(t)
			s.enableEmergency()

			ctx := s.ctx()

			a := s.caller(0, false, testue.Config{})
			b := s.caller(1, false, testue.Config{})

			e := s.emergencyUE(host, subscriberAt(0))
			s.register(e)

			connect(t, ctx, b, a, phone(0), testue.CallOptions{})

			select {
			case c := <-e.MMTel().Calls():
				t.Fatalf("the emergency contact got the call %s", callID(c))
			case <-time.After(500 * time.Millisecond):
			}

			connect(t, ctx, a, b, phone(1), testue.CallOptions{})

			failed(t, ctx, invite(t, e, phone(1), testue.CallOptions{}), 403)
			alternativeService(t, ctx, invite(t, e, "urn:service:sos", testue.CallOptions{}), settings.SOSURN)

			if err := a.Reregister(ctx); err != nil {
				t.Fatalf("Reregister: %v", err)
			}

			if err := e.Deregister(ctx); !errors.Is(err, ue.ErrEmergencyDeregistration) {
				t.Fatalf("emergency Deregister = %v", err)
			}

			contacts := s.registeredContacts(subscriberAt(0).impi)
			if len(contacts) != 2 || slices.IndexFunc(contacts, func(c api.RegisteredContactResponse) bool { return c.Emergency }) < 0 {
				t.Fatalf("contacts %+v, want the normal and the emergency one", contacts)
			}

			if err := a.Deregister(ctx); err != nil {
				t.Fatalf("Deregister: %v", err)
			}

			contacts = s.registeredContacts(subscriberAt(0).impi)
			if len(contacts) != 1 || !contacts[0].Emergency {
				t.Fatalf("contacts %+v, want only the emergency one", contacts)
			}

			failed(t, ctx, invite(t, b, phone(0), testue.CallOptions{}), 480)
		})
	}
}

func (s *scene) registeredContacts(impi string) []api.RegisteredContactResponse {
	s.t.Helper()

	var out []api.RegisteredContactResponse

	for _, reg := range s.registrations(impi).Items {
		if reg.IMPI != impi {
			continue
		}

		for _, set := range reg.ImplicitRegistrationSets {
			out = append(out, set.Contacts...)
		}
	}

	return out
}
