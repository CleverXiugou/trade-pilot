package operations

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/redis/go-redis/v9"
)

const importBatchSize = 100

func RunImports(ctx context.Context, data *store.Store, concurrency int) {
	RunImportsWithRedis(ctx, data, concurrency, nil)
}

func RunImportsWithRedis(ctx context.Context, data *store.Store, concurrency int, redisClient *redis.Client) {
	// Hand batches directly to available workers to limit the number of active leases.
	batches := make(chan []store.ImportJob)
	var workers sync.WaitGroup
	for range concurrency {
		workers.Go(func() {
			for jobs := range batches {
				if ctx.Err() != nil {
					return
				}
				slices.SortStableFunc(jobs, func(a, b store.ImportJob) int {
					return cmp.Compare(a.TenantID, b.TenantID)
				})
				for len(jobs) > 0 && ctx.Err() == nil {
					tenant := jobs[0].TenantID
					end := 1
					for end < len(jobs) && jobs[end].TenantID == tenant {
						end++
					}
					processImportBatch(ctx, data, jobs[:end], redisClient)
					jobs = jobs[end:]
				}
			}
		})
	}

	dispatchImports(ctx, data, batches)
	close(batches)
	workers.Wait()
}

func dispatchImports(ctx context.Context, data *store.Store, batches chan<- []store.ImportJob) {
	poll := time.NewTicker(350 * time.Millisecond)
	defer poll.Stop()
	for ctx.Err() == nil {
		query, cancel := context.WithTimeout(ctx, 3*time.Second)
		jobs, err := data.ClaimImports(query, importBatchSize)
		cancel()
		if err == nil && len(jobs) > 0 {
			select {
			case batches <- jobs:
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

func processImportBatch(ctx context.Context, data *store.Store, jobs []store.ImportJob, redisClient *redis.Client) {
	if len(jobs) > 1 || redisClient != nil {
		attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
		batch, err := data.PrepareImportBatch(attempt, jobs)
		if err == nil {
			release := reserveImportStock(attempt, redisClient, batch)
			err = data.CommitImportBatch(attempt, batch)
			release()
		}
		cancel()
		if err == nil {
			return
		}
		if !errors.Is(err, store.ErrImportBatchFallback) {
			if ctx.Err() == nil {
				slog.Warn("import batch will be retried", "first_job", jobs[0].ID, "error", err)
			}
			return
		}
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return
		}
		processImport(ctx, data, job)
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
