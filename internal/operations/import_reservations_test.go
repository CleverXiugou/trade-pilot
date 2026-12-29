package operations

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/redis/go-redis/v9"
)

func TestImportStockReservationsShareDemandAndRelease(t *testing.T) {
	endpoint := os.Getenv("TRADEPILOT_TEST_REDIS_URL")
	if endpoint == "" {
		t.Skip("set TRADEPILOT_TEST_REDIS_URL")
	}
	options, err := redis.ParseURL(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(options)
	tenant := time.Now().UnixNano()
	prefix := fmt.Sprintf("tradepilot:import:{%d}:reservation:", tenant)
	holds := prefix + "holds"
	expirations := prefix + "expires"
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := client.Del(ctx, holds, expirations).Err(); err != nil {
			t.Error(err)
		}
		client.Close()
	})
	batch := store.ImportBatch{
		TenantID: tenant,
		Stock: map[int64]store.ImportStockDemand{
			1: {Available: 10, Quantity: 5},
			2: {Available: 9, Quantity: 5},
		},
	}
	first := reserveImportStock(t.Context(), client, batch)
	defer first()
	second := reserveImportStock(t.Context(), client, batch)
	defer second()
	if n, err := client.HLen(t.Context(), holds).Result(); err != nil || n != 1 {
		t.Fatalf("expected only the first batch to reserve both products, holds=%d %v", n, err)
	}
	first()
	third := reserveImportStock(t.Context(), client, batch)
	defer third()
	if n, err := client.HLen(t.Context(), holds).Result(); err != nil || n != 1 {
		t.Fatalf("expected the released stock to be available again, holds=%d %v", n, err)
	}
}
