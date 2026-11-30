package transport

import (
	"net/netip"
	"testing"

	"github.com/ellanetworks/ims/sip"
)

func TestDefaultMaxConnections(t *testing.T) {
	for _, c := range []struct{ openFiles, want int }{
		{524288, 393216},
		{1024, 768},
		{1, DefaultMaxConnections},
		{0, DefaultMaxConnections},
	} {
		if got := defaultMaxConnections(c.openFiles); got != c.want {
			t.Errorf("defaultMaxConnections(%d) = %d, want %d", c.openFiles, got, c.want)
		}
	}

	if openFileLimit() <= 0 {
		t.Errorf("openFileLimit() = %d", openFileLimit())
	}
}

func TestSourceOf(t *testing.T) {
	local := netip.MustParseAddrPort("192.0.2.1:5060")

	of := func(a string) source {
		return sourceOf(sip.Flow{Local: local, Remote: netip.AddrPortFrom(netip.MustParseAddr(a), 1)})
	}

	switch {
	case of("2001:db8:1:2::1") != of("2001:db8:1:2:ffff::9"):
		t.Error("two addresses of one /64 are different sources")
	case of("2001:db8:1:2::1") == of("2001:db8:1:3::1"):
		t.Error("two /64s are one source")
	case of("198.51.100.1") == of("198.51.100.2"):
		t.Error("two IPv4 addresses are one source")
	case of("::ffff:198.51.100.1") != of("198.51.100.1"):
		t.Error("an IPv4-mapped address is not its IPv4 source")
	case of("fe80::1%eth0") != of("fe80::2"):
		t.Error("a zone splits a /64")
	}
}
