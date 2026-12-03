package callrecords

import (
	"context"
	"log/slog"
	"time"
)

const (
	MaxRecords = 1_000_000

	DefaultPruneInterval = time.Hour
)

type Pruner interface {
	PruneCallRecords(ctx context.Context, before, emergencyBefore time.Time, maxRows int) (int64, error)
}

type PruneConfig struct {
	Store     Pruner
	Retention func() time.Duration

	EmergencyRetention func() time.Duration
	MaxRecords         int
	Interval           time.Duration
	Active             func() bool
	Clock              Clock
	Logger             *slog.Logger
}

// 47 CFR 9.10(k)
func Prune(ctx context.Context, cfg PruneConfig) {
	if cfg.MaxRecords <= 0 {
		cfg.MaxRecords = MaxRecords
	}

	if cfg.Interval <= 0 {
		cfg.Interval = DefaultPruneInterval
	}

	if cfg.Clock == nil {
		cfg.Clock = systemClock{}
	}

	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()

	for {
		if cfg.Active == nil || cfg.Active() {
			now := cfg.Clock.Now()
			n, err := cfg.Store.PruneCallRecords(ctx, now.Add(-cfg.Retention()), now.Add(-cfg.EmergencyRetention()), cfg.MaxRecords)

			switch {
			case err != nil && ctx.Err() == nil:
				cfg.Logger.ErrorContext(ctx, "pruning call records failed", slog.Any("error", err))
			case n > 0:
				cfg.Logger.InfoContext(ctx, "pruned call records", slog.Int64("records", n))
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
