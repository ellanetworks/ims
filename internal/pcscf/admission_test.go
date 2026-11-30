package pcscf

import (
	"net/netip"
	"testing"

	"github.com/ellanetworks/ims/internal/ipsec"
	"github.com/ellanetworks/ims/sip/transport"
)

func TestProtectedPortsAcceptOnlyFlowsOfSecurityAssociations(t *testing.T) {
	s := newIPsecScene(t, ipsec.DefaultPolicy())
	u := s.newUE(25656)

	if s.p.Accept(s.ps, u.uc.Addr()) {
		t.Fatal("the protected server port accepted a connection before any security association")
	}

	server := s.challenge(u)
	pc := netip.AddrPortFrom(s.ps.Addr(), portParam(t, server, "port-c"))
	stranger := netip.AddrPortFrom(u.uc.Addr().Addr(), u.uc.Addr().Port()+1)

	switch {
	case !s.p.Accept(s.ps, u.uc.Addr()):
		t.Error("the protected server port refused the UE's protected client port")
	case !s.p.Accept(pc, u.us.Addr()):
		t.Error("the protected client port refused the UE's protected server port")
	case s.p.Accept(s.ps, stranger):
		t.Error("the protected server port accepted a port without security associations")
	case s.p.Accept(pc, u.uc.Addr()):
		t.Error("the protected client port accepted the UE's protected client port")
	case !s.p.Accept(s.pcscf, stranger):
		t.Error("the unprotected port refused a connection")
	}
}

func TestUnprotectedPortAdmission(t *testing.T) {
	s := newIPsecScene(t, ipsec.DefaultPolicy())
	outsider := netip.MustParseAddrPort("127.0.0.2:4000")

	want := transport.Admission{PerSource: MaxConnectionsPerSource, Untrusted: true, IdleTimeout: 128 * s.layer.T1()}
	if got := s.p.Admission(s.pcscf, outsider); got != want {
		t.Errorf("admission on the unprotected port %+v, want %+v", got, want)
	}

	if got := s.p.Admission(s.pcscf, s.scscf.Addr()); got != (transport.Admission{}) {
		t.Errorf("admission of the trust domain %+v", got)
	}

	if got := s.p.Admission(s.ps, outsider); got != (transport.Admission{}) {
		t.Errorf("admission on the protected server port %+v", got)
	}
}
