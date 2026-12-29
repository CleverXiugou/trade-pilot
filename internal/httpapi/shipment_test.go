package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/httpapi"
	"github.com/CleverXiugou/trade-pilot/internal/shipment"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func TestDashboardAssets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := httpapi.New(nil, nil, nil)
	for path, signature := range map[string]string{
		"/":                     "登录工作台",
		"/assets/dashboard.css": ".workspace",
		"/assets/dashboard.js":  "startSession",
		"/assets/table-view.js": "CursorTable",
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		expectStatus(t, response, http.StatusOK)
		if response.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s should require revalidation", path)
		}
		if !strings.Contains(response.Body.String(), signature) {
			t.Errorf("%s did not contain %q", path, signature)
		}
	}
}

type redisOutage struct {
	blocked        atomic.Bool
	publishAttempt chan struct{}
}

func (r *redisOutage) DialHook(next redis.DialHook) redis.DialHook { return next }
func (r *redisOutage) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (r *redisOutage) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, command redis.Cmder) error {
		if r.blocked.Load() {
			if command.Name() == "xadd" {
				select {
				case r.publishAttempt <- struct{}{}:
				default:
				}
			}
			return errors.New("simulated Redis outage")
		}
		return next(ctx, command)
	}
}

func TestShipmentNotificationRecoversAfterRedisOutage(t *testing.T) {
	url := os.Getenv("TRADEPILOT_TEST_REDIS_URL")
	if url == "" {
		t.Skip("set TRADEPILOT_TEST_REDIS_URL to run Redis integration tests")
	}
	gin.SetMode(gin.TestMode)
	data := testStore(t)

	options, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	options.ContextTimeoutEnabled = true
	broker := redis.NewClient(options)
	workerClient := redis.NewClient(options)
	stream := fmt.Sprintf("tradepilot:test:shipments:%d", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := broker.Del(ctx, stream).Err(); err != nil {
			t.Error(err)
		}
		broker.Close()
		workerClient.Close()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := broker.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}

	outage := &redisOutage{publishAttempt: make(chan struct{}, 1)}
	outage.blocked.Store(true)
	workerClient.AddHook(outage)
	worker := shipment.New(data, workerClient, stream, "integration-worker", 2)
	workerContext, stopWorker := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.Run(workerContext)
	}()
	defer func() {
		stopWorker()
		<-done
	}()

	router := httpapi.New(data, nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	harbor := login(t, router, "harbor", "admin")
	sku := createSKU(t, admin, "NOTIFY", 5)
	order := decode[store.Order](t, staff.send("POST", "/orders", "ship-once", input(sku.ID, 2)), 201)
	shipmentPath := orderPath(order.ID) + "/ship"
	expectStatus(t, staff.send("POST", shipmentPath, "", nil), 200)
	expectStatus(t, staff.send("POST", shipmentPath, "", nil), 200)

	select {
	case <-outage.publishAttempt:
	case <-ctx.Done():
		t.Fatal("worker did not attempt to publish the committed event")
	}
	var eventID int64
	if err := data.DB().QueryRowContext(ctx, `
        SELECT id FROM shipment_outbox WHERE order_id = $1 AND published_at IS NULL`,
		order.ID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	notifications := func(c client) []store.ShipmentNotification {
		return decode[[]store.ShipmentNotification](t, c.send("GET", "/notifications", "", nil), 200)
	}
	if got := notifications(staff); len(got) != 0 {
		t.Fatalf("notification arrived while Redis was unavailable: %+v", got)
	}

	outage.blocked.Store(false)
	waitFor(t, ctx, func() bool {
		got := notifications(staff)
		return len(got) == 1 && got[0].OrderID == order.ID
	})

	duplicate, err := broker.XAdd(ctx, &redis.XAddArgs{Stream: stream,
		Values: map[string]any{"event_id": strconv.FormatInt(eventID, 10)}}).Result()
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, ctx, func() bool {
		groups, err := broker.XInfoGroups(ctx, stream).Result()
		if err != nil {
			t.Fatal(err)
		}
		return len(groups) == 1 && groups[0].LastDeliveredID == duplicate && groups[0].Pending == 0
	})
	if got := notifications(staff); len(got) != 1 {
		t.Fatalf("duplicate event generated %d notifications", len(got))
	}
	if got := notifications(harbor); len(got) != 0 {
		t.Fatalf("other merchant saw notifications: %+v", got)
	}
}

func waitFor(t *testing.T, ctx context.Context, condition func() bool) {
	t.Helper()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-ctx.Done():
			t.Fatal("condition was not reached before timeout")
		case <-ticker.C:
		}
	}
}
