package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dronm/notifier/internal/config"
	"github.com/dronm/notifier/internal/runner"
	"github.com/dronm/notifier/internal/sms"
	"github.com/dronm/notifier/internal/tm"
)

type App struct {
	logger *slog.Logger
	cfg    *config.Config
	pool   *pgxpool.Pool
	runner *runner.Runner
}

func New(cfg *config.Config, logger *slog.Logger) (*App, error) {
	pool, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}

	smsService := sms.NewService(pool, logger.With("component", "sms"), cfg.SMS)
	tmService := tm.NewService(pool, logger.With("component", "telegram"), cfg.TM)

	r := runner.New(logger)
	if cfg.SMS.Send.Enabled {
		r.Add("sms-send", cfg.SMS.Send.Interval, smsService.SendPending)
	}
	if cfg.SMS.Delivery.Enabled {
		r.Add("sms-delivery", cfg.SMS.Delivery.Interval, smsService.CheckDelivery)
	}
	if cfg.TM.Send.Enabled {
		r.Add("tm-send", cfg.TM.Send.Interval, tmService.SendPending)
	}

	return &App{
		logger: logger,
		cfg:    cfg,
		pool:   pool,
		runner: r,
	}, nil
}

func (a *App) Run(ctx context.Context) error {
	a.logger.Info("starting notifier")
	defer a.logger.Info("notifier stopped")

	if err := a.pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	return a.runner.Run(ctx)
}

func (a *App) Close(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.pool.Close()
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}
