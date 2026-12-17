package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/ablack/truenas-zfs-unlocker/internal/config"
	"github.com/ablack/truenas-zfs-unlocker/internal/scheduler"
	"github.com/ablack/truenas-zfs-unlocker/internal/truenas"
)

const runTimeout = 60 * time.Second

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Environ(), logger); err != nil {
		logger.Error("exiting with error", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, environ []string, logger *slog.Logger) error {
	oneShot := len(args) > 0 && args[0] == "unlock"
	if len(args) > 0 && !oneShot {
		return fmt.Errorf("unknown command %q (supported: no arguments for scheduled daemon, or \"unlock\" for one-shot)", args[0])
	}

	cfg, err := config.Load(environ, !oneShot)
	if err != nil {
		return err
	}

	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return fmt.Errorf("invalid TZ %q: %w", cfg.Timezone, err)
	}

	if cfg.Username == "" {
		logger.Warn("TRUENAS_USERNAME is not set; using deprecated auth.login_with_api_key (scheduled for removal in TrueNAS v28)")
	}

	if oneShot {
		logger.Info("running one-shot unlock", "config", cfg.String())
		return executeUnlock(ctx, cfg, logger)
	}

	logger.Info("starting scheduled unlocker", "crontab", cfg.Crontab, "config", cfg.String())
	return scheduler.Run(ctx, cfg.Crontab, loc, func(runCtx context.Context) {
		if err := executeUnlock(runCtx, cfg, logger); err != nil {
			logger.Error("scheduled unlock cycle failed", "error", err)
		}
	})
}

func executeUnlock(parentCtx context.Context, cfg config.Config, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(parentCtx, runTimeout)
	defer cancel()

	client, err := truenas.Dial(ctx, truenas.Options{
		Host:           cfg.Host,
		Username:       cfg.Username,
		APIKey:         cfg.APIKey,
		SkipCertVerify: cfg.SkipCertVerify,
	})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := client.Close(); closeErr != nil {
			logger.Debug("closing websocket", "error", closeErr)
		}
	}()

	results := client.EnsureUnlocked(ctx, cfg.Datasets)
	var errs []error
	for _, r := range results {
		switch r.Status {
		case truenas.StatusAlreadyUnlocked:
			logger.Info("dataset check complete", "dataset", r.Dataset, "status", r.Status)
		case truenas.StatusUnlocked:
			logger.Info("dataset unlocked", "dataset", r.Dataset, "status", r.Status)
		case truenas.StatusFailed:
			logger.Error("dataset unlock failed", "dataset", r.Dataset, "status", r.Status, "error", r.Err)
			errs = append(errs, fmt.Errorf("%s: %w", r.Dataset, r.Err))
		}
	}

	return errors.Join(errs...)
}
