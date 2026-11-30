package icscf

import (
	"net/netip"
	"testing"

	"github.com/ellanetworks/ims/internal/trust"
	"github.com/ellanetworks/ims/sip/transport"
)

func TestAdmissionBoundsSourcesOutsideTheTrustDomain(t *testing.T) {
	i := &ICSCF{cfg: Config{Trust: trust.New([]netip.Addr{loopback}, nil)}}
	local := netip.AddrPortFrom(loopback, 5070)

	want := transport.Admission{PerSource: MaxConnectionsPerSource, Untrusted: true}
	if got := i.Admission(local, netip.MustParseAddrPort("192.0.2.1:5060")); got != want {
		t.Errorf("admission of an outsider %+v, want %+v", got, want)
	}

	if got := i.Admission(local, netip.AddrPortFrom(loopback, 5060)); got != (transport.Admission{}) {
		t.Errorf("admission of the trust domain %+v", got)
	}
}
