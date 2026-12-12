package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ellanetworks/ims/internal/config"
	"github.com/ellanetworks/ims/internal/server"
	"github.com/ellanetworks/ims/internal/tracing"
	"golang.org/x/sys/unix"
)

func main() {
	configPath := flag.String("config", "ims.yaml", "path to the configuration file")

	flag.Parse()

	if err := noCoreDumps(); err != nil {
		newLogger(slog.LevelInfo).Error("ims stopped", "error", err)
		os.Exit(1)
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		newLogger(slog.LevelInfo).Error("ims stopped", "error", err)
		os.Exit(1)
	}

	logger := newLogger(cfg.Logging.Level)

	for _, w := range cfg.Warnings() {
		logger.Warn(w)
	}

	if err := run(cfg, logger); err != nil {
		logger.Error("ims stopped", "error", err)
		os.Exit(1)
	}
}

func noCoreDumps() error {
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return fmt.Errorf("disable core dumps: %w", err)
	}

	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("disable core dumps: %w", err)
	}

	return nil
}

func newLogger(level slog.Level) *slog.Logger {
	return slog.New(tracing.LogHandler(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch {
			case a.Key == slog.TimeKey:
				a.Key = "ts"
			case a.Key == slog.LevelKey:
				a.Value = slog.StringValue(strings.ToLower(a.Value.String()))
			case a.Value.Kind() == slog.KindDuration:
				a.Value = slog.StringValue(a.Value.Duration().String())
			}

			return a
		},
	})))
}

func run(cfg config.Config, logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &server.Server{Config: cfg, Logger: logger}

	if err := srv.Start(ctx); err != nil {
		return err
	}

	var failed error

	select {
	case <-ctx.Done():
	case failed = <-srv.Err():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), server.ShutdownTimeout)
	defer cancel()

	srv.Shutdown(shutdownCtx)

	return failed
}
