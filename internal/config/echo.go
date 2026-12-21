package config

import (
	"fmt"
	"net/netip"
	"slices"
)

const (
	EchoPort         = 5110
	EchoMediaMinPort = 22000
	EchoMediaMaxPort = 22999
)

type portRange struct {
	name     string
	addrs    []netip.Addr
	min, max int
}

func (c Config) echoNeighbours() []portRange {
	single := func(name string, addrs []netip.Addr, port int) portRange {
		return portRange{name, addrs, port, port}
	}

	out := []portRange{
		single("api.port", []netip.Addr{c.API.Address.Unmap()}, c.API.Port),
		single("diameter.port", c.Diameter.Addrs(), c.Diameter.Port),
		single("the IP-SM-GW port", c.SIP.Addresses, IPSMGWPort),
	}

	for _, p := range c.sipPorts() {
		out = append(out, single(p.name, c.SIP.Addresses, p.port))
	}

	if c.IBCF != nil {
		out = append(out, single("ecscf.port", c.SIP.Addresses, c.ECSCF.Port),
			portRange{"ibcf.media ports", slices.Concat(c.SIP.Addresses, c.IBCF.External.Addrs()), c.IBCF.Media.MinPort, c.IBCF.Media.MaxPort})
	}

	if m := c.MCPTT; m != nil {
		out = append(out, single("mcptt.media.control_port", []netip.Addr{m.Media.Address}, m.Media.ControlPort),
			portRange{"mcptt.media ports", []netip.Addr{m.Media.Address}, m.Media.MinPort, m.Media.MaxPort})
	}

	if c.N5 != nil && c.N5.Notify.Port != 0 {
		out = append(out, single("n5.notify.port", []netip.Addr{c.N5.Notify.Address}, c.N5.Notify.Port))
	}

	if c.Cluster != nil {
		out = append(out, single("cluster.port", []netip.Addr{c.Cluster.Address}, c.Cluster.Port))
	}

	return out
}

func (c Config) validateEcho() error {
	for _, a := range c.SIP.Addresses {
		for _, n := range c.echoNeighbours() {
			if !slices.ContainsFunc(n.addrs, func(b netip.Addr) bool { return overlaps(a, b) }) {
				continue
			}

			if err := n.clash(a); err != nil {
				return err
			}
		}
	}

	return nil
}

func (n portRange) clash(a netip.Addr) error {
	single := n.min == n.max
	inEcho := n.min <= EchoMediaMaxPort && EchoMediaMinPort <= n.max

	switch {
	case single && n.min == EchoPort:
		return fmt.Errorf("%s %d is the port of the echo server on %s", n.name, n.min, a)
	case single && inEcho:
		return fmt.Errorf("%s %d is in the range of the echo media ports %d-%d on %s", n.name, n.min, EchoMediaMinPort,
			EchoMediaMaxPort, a)
	case !single && n.min <= EchoPort && EchoPort <= n.max:
		return fmt.Errorf("the echo port %d is in the range of %s on %s", EchoPort, n.name, a)
	case !single && inEcho:
		return fmt.Errorf("the ranges of %s and the echo media ports %d-%d overlap on %s", n.name, EchoMediaMinPort,
			EchoMediaMaxPort, a)
	}

	return nil
}
