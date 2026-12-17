package scscf

import (
	"context"
	"log/slog"
	"strings"

	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/transaction"
)

type Echo struct {
	Number string
	Host   string
}

func (s *Sessions) echo() Echo {
	if s.cfg.Echo == nil {
		return Echo{}
	}

	return s.cfg.Echo()
}

// RFC 3966 section 5.1.4
// RFC 3966 section 5.1.5
func (e Echo) dialled(dialled, normalised sip.URI, n Numbering, homeDomains homedomain.Domains) bool {
	if e.Number == "" || e.Host == "" {
		return false
	}

	if number, ok := globalNumber(normalised); ok && number == e.Number {
		return true
	}

	var number string

	switch t, ok := dialled.TelephoneNumber(); {
	case ok && (dialled.IsTel() || homeDomains.Covers(dialled.Host)):
		if !strings.HasPrefix(t.Number, "+") && !n.homeContext(t.Context, homeDomains) {
			return false
		}

		number = t.Number
	case dialled.IsSIP() && homeDomains.Covers(dialled.Host):
		number = dialled.User
	default:
		return false
	}

	number = sip.WithoutVisualSeparators(number)

	return number == e.Number && isDigits(strings.TrimPrefix(number, "+"))
}

// TS 23.228 clause 5.4.12.1
// TS 24.229 clause 5.4.3.2
func (s *Sessions) toEcho(ctx context.Context, tx *transaction.ServerTransaction, out *sip.Request, c *chain, e Echo, first bool) {
	req := tx.Request()

	route := sip.URI{Scheme: "sip", Host: e.Host}
	route.Params.Set("lr", "")

	r := out.Clone()
	r.Header.Prepend("Route", "<"+route.String()+">")

	to, err := s.nextHop(ctx, r, req.Flow)
	if err != nil {
		s.log.WarnContext(ctx, "no route to the echo server", slog.String("host", e.Host), slog.Any("error", err))
		s.answer(ctx, tx, sip.NewResponse(req, 503, ""))

		return
	}

	s.log.DebugContext(ctx, "call to the echo number", slog.String("impu", c.served.URI.String()),
		slog.String("dialled", out.URI.String()))

	s.forwardOnward(ctx, tx, r, to, c, first)
}
