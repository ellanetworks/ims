package server

import (
	"context"
	"log/slog"

	"github.com/ellanetworks/ims/internal/echo"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/scscf"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip/transaction"
)

func (s *Server) startEcho(ctx context.Context, domains homedomain.Domains) error {
	a, err := echo.Start(ctx, echo.Config{
		Addresses:   s.Config.SIP.Addresses,
		Transaction: transaction.Config{Network: s.ases.network, TracerProvider: s.tracerProvider},
		Logger:      s.Logger,
	})
	if err != nil {
		return err
	}

	s.echo.Store(a)
	s.routeEcho(domains)

	return nil
}

func (s *Server) routeEcho(domains homedomain.Domains) {
	if a := s.echo.Load(); a != nil {
		s.echoHosts = s.ases.route(s.echoHosts, asHosts(domains, echo.Host), a.Servers())
	}
}

func (s *Server) stopEcho(ctx context.Context) {
	a := s.echo.Swap(nil)
	if a == nil {
		return
	}

	s.echoHosts = s.ases.route(s.echoHosts, nil, nil)

	if err := a.Shutdown(ctx); err != nil {
		s.Logger.WarnContext(ctx, "failed to stop the echo server cleanly", slog.Any("error", err))
	}
}

func echoNumber(op settings.Operator) scscf.Echo {
	if !op.Echo.Enabled {
		return scscf.Echo{}
	}

	return scscf.Echo{Number: op.Echo.Number, Host: echo.Host(op.HomeDomain())}
}
