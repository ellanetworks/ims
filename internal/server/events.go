package server

import (
	"context"
	"log/slog"
	"sync"

	"github.com/ellanetworks/ims/internal/db"
)

type events struct {
	mu      sync.Mutex
	pending db.Events
	wake    chan struct{}
}

func subscribeEvents(database *db.DB) *events {
	e := &events{wake: make(chan struct{}, 1)}
	database.OnEvents(e.add)

	return e
}

func (e *events) add(ev db.Events) {
	e.mu.Lock()
	e.pending.Settings = e.pending.Settings || ev.Settings || ev.Replaced
	e.pending.OIDC = e.pending.OIDC || ev.OIDC || ev.Replaced
	e.pending.MCPTT = e.pending.MCPTT || ev.MCPTT || ev.Replaced
	e.pending.Replaced = e.pending.Replaced || ev.Replaced
	e.pending.Members = e.pending.Members || ev.Members
	e.pending.Encryption = e.pending.Encryption || ev.Encryption
	e.mu.Unlock()

	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *events) take() db.Events {
	e.mu.Lock()
	defer e.mu.Unlock()

	ev := e.pending
	e.pending = db.Events{}

	return ev
}

func (s *Server) followEvents(ctx context.Context, e *events, database *db.DB, reloads *reloader) func() {
	ctx, cancel := context.WithCancel(ctx)
	done, reloaded := make(chan struct{}), make(chan struct{})

	go func() {
		defer close(reloaded)

		reloads.run(ctx)
	}()

	go func() {
		defer close(done)

		for {
			select {
			case <-ctx.Done():
				return
			case <-e.wake:
			}

			s.applyEvents(ctx, e.take(), database, reloads)
		}
	}()

	return func() {
		cancel()
		<-done
		<-reloaded
	}
}

func (s *Server) applyEvents(ctx context.Context, ev db.Events, database *db.DB, reloads *reloader) {
	if ev.Members || ev.Replaced {
		s.drain.changed()
	}

	reloads.request(ev.Replaced || ev.Encryption, ev.OIDC || ev.Replaced || ev.Encryption, ev.Replaced)

	if ev.Settings {
		if err := s.settings.Reload(ctx, database.GetSettings); err != nil {
			s.Logger.ErrorContext(ctx, "failed to reload the settings", slog.Any("error", err))
		}
	}

	if ev.Members || ev.Replaced || ev.Settings {
		s.peers.refresh(ctx)
	}

	if ev.MCPTT {
		if a := s.mcptt.Load(); a != nil {
			if err := a.Reload(ctx); err != nil {
				s.Logger.ErrorContext(ctx, "failed to reload the MCPTT settings", slog.Any("error", err))
			}
		}
	}

	if ev.Replaced {
		if a := s.mcptt.Load(); a != nil {
			a.Republish(ctx)
		}
	}
}
