package runner

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

type JobFunc func(context.Context) error

type job struct {
	name     string
	interval time.Duration
	fn       JobFunc
}

type Runner struct {
	logger *slog.Logger
	jobs   []job
}

func New(logger *slog.Logger) *Runner {
	return &Runner{logger: logger}
}

func (r *Runner) Add(name string, interval time.Duration, fn JobFunc) {
	r.jobs = append(r.jobs, job{
		name:     name,
		interval: interval,
		fn:       fn,
	})
}

func (r *Runner) Run(ctx context.Context) error {
	var wg sync.WaitGroup

	for _, currentJob := range r.jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			r.runJobLoop(ctx, j)
		}(currentJob)
	}

	<-ctx.Done()
	wg.Wait()
	return nil
}

func (r *Runner) runJobLoop(ctx context.Context, j job) {
	ticker := time.NewTicker(j.interval)
	defer ticker.Stop()

	r.runOnce(ctx, j)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.runOnce(ctx, j)
		}
	}
}

func (r *Runner) runOnce(ctx context.Context, j job) {
	startedAt := time.Now()
	if err := j.fn(ctx); err != nil && ctx.Err() == nil {
		r.logger.Error("job failed", slog.String("job", j.name), slog.Any("error", err), slog.Duration("elapsed", time.Since(startedAt)))
		return
	}
	r.logger.Debug("job finished", slog.String("job", j.name), slog.Duration("elapsed", time.Since(startedAt)))
}
