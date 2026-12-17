package echo

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"

	"github.com/ellanetworks/ims/internal/trgw"
)

var ErrNoPorts = errors.New("echo: no free port pair")

type portPool struct {
	addr netip.Addr

	mu   sync.Mutex
	free []uint16
}

// RFC 3550 section 11
func newPortPool(addr netip.Addr, lo, hi int) *portPool {
	p := &portPool{addr: addr}

	for port := lo; port+1 <= hi; port += 2 {
		p.free = append(p.free, uint16(port))
	}

	return p
}

// RFC 3550 section 11
func (p *portPool) open() (uint16, *net.UDPConn, *net.UDPConn, error) {
	p.mu.Lock()
	n := len(p.free)
	p.mu.Unlock()

	var last error

	for range n {
		port, ok := p.take()
		if !ok {
			break
		}

		rtp, rtcp, err := p.bind(port)
		if err == nil {
			return port, rtp, rtcp, nil
		}

		p.release(port)

		last = err
	}

	if last != nil {
		return 0, nil, nil, fmt.Errorf("%w on %s: %w", ErrNoPorts, p.addr, last)
	}

	return 0, nil, nil, fmt.Errorf("%w on %s", ErrNoPorts, p.addr)
}

func (p *portPool) take() (uint16, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.free) == 0 {
		return 0, false
	}

	port := p.free[0]
	p.free = p.free[1:]

	return port, true
}

func (p *portPool) bind(port uint16) (*net.UDPConn, *net.UDPConn, error) {
	rtp, err := p.listen(port)
	if err != nil {
		return nil, nil, err
	}

	rtcp, err := p.listen(port + 1)
	if err != nil {
		_ = rtp.Close()
		return nil, nil, err
	}

	return rtp, rtcp, nil
}

func (p *portPool) listen(port uint16) (*net.UDPConn, error) {
	lc := net.ListenConfig{Control: trgw.MarkEF}

	c, err := lc.ListenPacket(context.Background(), familyOf(p.addr), netip.AddrPortFrom(p.addr, port).String())
	if err != nil {
		return nil, err
	}

	return c.(*net.UDPConn), nil
}

func (p *portPool) release(port uint16) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.free = append(p.free, port)
}
