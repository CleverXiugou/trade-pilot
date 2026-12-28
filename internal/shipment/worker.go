package shipment

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/redis/go-redis/v9"
)

const (
	Stream          = "tradepilot:shipments"
	Group           = "notifications"
	pollInterval    = 500 * time.Millisecond
	deliveryTimeout = 3 * time.Second
	claimIdle       = 30 * time.Second
)

type Worker struct {
	data        *store.Store
	redis       *redis.Client
	stream      string
	consumer    string
	concurrency int
}

func New(data *store.Store, client *redis.Client, stream, consumer string, concurrency int) *Worker {
	return &Worker{data: data, redis: client, stream: stream, consumer: consumer, concurrency: concurrency}
}

func (w *Worker) Run(ctx context.Context) {
	jobs := make(chan redis.XMessage, 2*w.concurrency)
	workContext, stopWork := context.WithCancel(context.Background())
	defer stopWork()

	var workers sync.WaitGroup
	for range w.concurrency {
		workers.Go(func() {
			for message := range jobs {
				if workContext.Err() != nil {
					return
				}
				w.handle(workContext, message)
			}
		})
	}

	var relay sync.WaitGroup
	relay.Go(func() { w.relay(ctx) })
	w.consume(ctx, jobs)

	// Stop fetching first. In-flight writes may still finish, and unfinished messages remain pending.
	close(jobs)
	drainDeadline := time.AfterFunc(5*time.Second, stopWork)
	defer drainDeadline.Stop()
	workers.Wait()
	relay.Wait()
}

func (w *Worker) relay(ctx context.Context) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for ctx.Err() == nil {
		for range 20 {
			attempt, cancel := context.WithTimeout(ctx, deliveryTimeout)
			published, err := w.data.PublishNextShipment(attempt, w.publish)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("shipment event awaits publication", "error", err)
			}
			if err != nil || !published {
				break
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) publish(ctx context.Context, eventID int64) error {
	return w.redis.XAdd(ctx, &redis.XAddArgs{
		Stream: w.stream,
		Values: map[string]any{"event_id": strconv.FormatInt(eventID, 10)},
	}).Err()
}

func (w *Worker) consume(ctx context.Context, jobs chan<- redis.XMessage) {
	for ctx.Err() == nil {
		err := w.readGroup(ctx, jobs)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("shipment stream unavailable", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (w *Worker) readGroup(ctx context.Context, jobs chan<- redis.XMessage) error {
	if err := w.redis.XGroupCreateMkStream(ctx, w.stream, Group, "0").Err(); err != nil &&
		!redis.HasErrorPrefix(err, "BUSYGROUP") {
		return err
	}

	var nextClaim time.Time
	for ctx.Err() == nil {
		if time.Now().After(nextClaim) {
			if err := w.reclaim(ctx, jobs); err != nil {
				return err
			}
			nextClaim = time.Now().Add(5 * time.Second)
		}

		streams, err := w.redis.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group: Group, Consumer: w.consumer, Streams: []string{w.stream, ">"},
			Count: int64(w.concurrency), Block: time.Second,
		}).Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return err
		}
		for _, stream := range streams {
			if err := enqueue(ctx, jobs, stream.Messages); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func (w *Worker) reclaim(ctx context.Context, jobs chan<- redis.XMessage) error {
	start := "0-0"
	for {
		messages, next, err := w.redis.XAutoClaim(ctx, &redis.XAutoClaimArgs{
			Stream: w.stream, Group: Group, Consumer: w.consumer, Start: start,
			MinIdle: claimIdle, Count: int64(w.concurrency),
		}).Result()
		if err != nil {
			return err
		}
		if err := enqueue(ctx, jobs, messages); err != nil {
			return err
		}
		if next == "0-0" {
			return nil
		}
		start = next
	}
}

func enqueue(ctx context.Context, jobs chan<- redis.XMessage, messages []redis.XMessage) error {
	for _, message := range messages {
		select {
		case jobs <- message:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (w *Worker) handle(ctx context.Context, message redis.XMessage) {
	attempt, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()

	value, _ := message.Values["event_id"].(string)
	eventID, err := strconv.ParseInt(value, 10, 64)
	if err != nil || eventID <= 0 {
		slog.Warn("invalid shipment stream entry", "message_id", message.ID)
	} else {
		err := w.data.RecordShipmentNotification(attempt, eventID)
		if errors.Is(err, store.ErrNotFound) {
			slog.Warn("unknown shipment event", "event_id", eventID)
		} else if err != nil {
			slog.Warn("shipment notification remains pending", "event_id", eventID, "error", err)
			return
		}
	}

	// Acknowledge only after the database write. Redelivery is safe because event_id is unique.
	if err := w.redis.XAck(attempt, w.stream, Group, message.ID).Err(); err != nil {
		slog.Warn("shipment acknowledgment failed", "message_id", message.ID, "error", err)
	}
}
