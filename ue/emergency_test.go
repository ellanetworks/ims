package ue

import (
	"errors"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/uetest"
)

// TS 24.229 clause 5.1.6.2
// TS 24.229 clause 5.1.6.3
// TS 24.229 clause 5.1.6.6
func TestEmergencyRegistration(t *testing.T) {
	n := newNetwork(t)
	u, _ := n.newUE(Config{Emergency: true})

	done := uetest.Start(u.Register)

	req, f := n.Recv(n.PCSCF)

	contacts, err := req.Header.Contacts()
	if err != nil || len(contacts) != 1 || !contacts[0].URI.Params.Has("sos") {
		t.Fatalf("Contact = %q, want the sos SIP URI parameter", req.Header.Values("Contact"))
	}

	n.Challenge(req, f, n.PCSCF, true)

	req, f = n.Recv(n.PS)
	if contacts, _ := req.Header.Contacts(); len(contacts) != 1 || !contacts[0].URI.Params.Has("sos") {
		t.Fatalf("protected Contact = %q, want the sos SIP URI parameter", req.Header.Values("Contact"))
	}

	n.OK(req, f, n.PC, 3600)

	if err := uetest.Wait(t, done); err != nil {
		t.Fatal(err)
	}

	n.RecvNone(n.PS, 200*time.Millisecond)

	if err := u.Deregister(t.Context()); !errors.Is(err, ErrEmergencyDeregistration) {
		t.Fatalf("Deregister = %v, want ErrEmergencyDeregistration", err)
	}

	n.RecvNone(n.PS, 200*time.Millisecond)
}
