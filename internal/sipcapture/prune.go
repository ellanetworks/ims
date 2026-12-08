package sipcapture

import (
	"context"
	"log/slog"
	"time"
)

func (r *Recorder) prune(ctx context.Context) {
	ticker := time.NewTicker(r.cfg.PruneInterval)
	defer ticker.Stop()

	for {
		r.pruneOnce(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Recorder) pruneOnce(ctx context.Context) {
	limits := r.limits.Load()

	n, err := r.cfg.Store.PruneSIPMessages(ctx, r.cfg.Now().Add(-limits.Retention()), limits.MaxBytes())

	switch {
	case err != nil && ctx.Err() == nil:
		r.cfg.Logger.WarnContext(ctx, "pruning SIP messages failed", slog.Any("error", err))
	case n > 0:
		r.cfg.Logger.DebugContext(ctx, "pruned SIP messages", slog.Int64("messages", n))
	}

	if size, err := r.cfg.Store.SIPMessagesSize(ctx); err == nil {
		r.metrics.size.Set(float64(size))
	}
}
