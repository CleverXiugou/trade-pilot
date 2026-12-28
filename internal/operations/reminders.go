package operations

import (
	"context"
	"log/slog"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/store"
)

func RunReminders(ctx context.Context, data *store.Store, after, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		cutoff := time.Now().Add(-after)
		scan, cancel := context.WithTimeout(ctx, 5*time.Second)
		// Clear a burst in bounded batches. Orders missed while the process was down are picked up on startup.
		for scan.Err() == nil {
			inserted, err := data.CreateOverdueReminders(scan, cutoff)
			if err != nil && ctx.Err() == nil {
				slog.Warn("shipment reminder scan failed", "error", err)
			}
			if err != nil || inserted < 100 {
				break
			}
		}
		cancel()

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
