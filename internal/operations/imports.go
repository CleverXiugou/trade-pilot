package operations

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/store"
)

func RunImports(ctx context.Context, data *store.Store, concurrency int) {
	jobs := make(chan store.ImportJob, concurrency)
	var workers sync.WaitGroup
	for range concurrency {
		workers.Go(func() {
			for job := range jobs {
				if ctx.Err() != nil {
					return
				}
				processImport(ctx, data, job)
			}
		})
	}

	dispatchImports(ctx, data, jobs)
	close(jobs)
	workers.Wait()
}

func dispatchImports(ctx context.Context, data *store.Store, jobs chan<- store.ImportJob) {
	poll := time.NewTicker(350 * time.Millisecond)
	defer poll.Stop()
	for ctx.Err() == nil {
		query, cancel := context.WithTimeout(ctx, 3*time.Second)
		job, found, err := data.ClaimImport(query)
		cancel()
		if found {
			select {
			case jobs <- job:
				continue
			case <-ctx.Done():
				return
			}
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("could not claim an imported order", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
	}
}

func processImport(ctx context.Context, data *store.Store, job store.ImportJob) {
	attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
	order, err := data.CreateImportedOrder(attempt, job)
	cancel()

	var id *int64
	var failure *string
	switch {
	case err == nil:
		id = &order.ID
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrInsufficientStock), errors.Is(err, store.ErrInactiveSKU),
		errors.Is(err, store.ErrIdempotencyConflict), errors.Is(err, store.ErrInvalidOrder):
		message := err.Error()
		failure = &message
	default:
		// A database failure is retryable after the lease. The idempotency key also covers an uncertain commit.
		if ctx.Err() == nil {
			slog.Warn("imported order will be retried", "job", job.ID, "error", err)
		}
		return
	}

	finish, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if err := data.FinishImport(finish, job, id, failure); err != nil && ctx.Err() == nil {
		slog.Warn("could not save imported order result", "job", job.ID, "error", err)
	}
}
