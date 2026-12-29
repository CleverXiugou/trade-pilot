package httpapi_test

import (
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/CleverXiugou/trade-pilot/internal/httpapi"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

func TestBatchStockAdjustments(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	router := httpapi.New(data, nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	other := login(t, router, "harbor", "admin")
	a := createSKU(t, admin, "BATCH-A", 10)
	b := createSKU(t, admin, "BATCH-B", 8)
	foreign := createSKU(t, other, "BATCH-C", 7)
	const endpoint = "/skus/batch-adjustments"
	body := func(items ...store.StockAdjustmentItem) store.StockAdjustmentBatch {
		return store.StockAdjustmentBatch{Reason: "count", Items: items}
	}
	item := func(id, delta int64) store.StockAdjustmentItem {
		return store.StockAdjustmentItem{SKUID: id, Delta: delta}
	}
	input := body(item(b.ID, -2), item(a.ID, 3))
	expectStatus(t, staff.send("POST", endpoint, "forbidden", input), 403)
	expectStatus(t, admin.send("POST", endpoint, "", input), 400)
	expectStatus(t, admin.send("POST", endpoint, "duplicate", body(item(a.ID, 1), item(a.ID, 2))), 400)
	expectStatus(t, admin.send("POST", endpoint, "zero", body(item(a.ID, 0))), 400)
	expectStatus(t, admin.send("POST", endpoint, "insufficient", body(item(a.ID, 1), item(b.ID, -99))), 409)
	expectStatus(t, admin.send("POST", endpoint, "foreign", body(item(a.ID, 1), item(foreign.ID, 1))), 404)
	if getStock(t, admin, a.ID) != 10 || getStock(t, admin, b.ID) != 8 || getStock(t, other, foreign.ID) != 7 {
		t.Fatal("partial batch mutation")
	}
	type response struct {
		Items []store.StockAdjustmentResult `json:"items"`
	}
	results := decode[response](t, admin.send("POST", endpoint, "batch", input), 200)
	if !reflect.DeepEqual(results.Items, []store.StockAdjustmentResult{{SKUID: a.ID, Delta: 3, Stock: 13}, {SKUID: b.ID, Delta: -2, Stock: 6}}) {
		t.Fatalf("unexpected results %+v", results)
	}
	// Same logical payload, different order: same committed result.
	replay := decode[response](t, admin.send("POST", endpoint, "batch", body(item(a.ID, 3), item(b.ID, -2))), 200)
	if !reflect.DeepEqual(replay, results) {
		t.Fatal("replay result changed")
	}
	expectStatus(t, admin.send("POST", endpoint, "batch", body(item(a.ID, 4))), 409)
	for _, r := range concurrently(4, func(i int) *httptest.ResponseRecorder {
		return admin.send("POST", endpoint, "concurrent", body(item(a.ID, 1), item(b.ID, 1)))
	}) {
		expectStatus(t, r, 200)
	}
	if getStock(t, admin, a.ID) != 14 || getStock(t, admin, b.ID) != 7 {
		t.Fatal("duplicate adjustment or incorrect stock")
	}
	for _, id := range []int64{a.ID, b.ID} {
		moves := decode[[]store.Movement](t, admin.send("GET", skuPath(id)+"/movements", "", nil), 200)
		if len(moves) != 3 || moves[0].Reason != "manual: count" {
			t.Fatalf("incorrect ledger: %+v", moves)
		}
	}
}

func TestBatchShipmentNotifications(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	router := httpapi.New(data, nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	other := login(t, router, "harbor", "admin")
	sku := createSKU(t, admin, "NOTICE-BATCH", 10)
	foreignSKU := createSKU(t, other, "NOTICE-FOREIGN", 3)
	create := func(c client, id int64, key string) store.Order {
		return decode[store.Order](t, c.send("POST", "/orders", key, input(id, 1)), 201)
	}
	a := create(staff, sku.ID, "a")
	b := create(staff, sku.ID, "b")
	pending := create(staff, sku.ID, "pending")
	foreign := create(other, foreignSKU.ID, "foreign")
	for _, order := range []store.Order{a, b} {
		expectStatus(t, staff.send("POST", orderPath(order.ID)+"/ship", "", nil), 200)
	}
	expectStatus(t, other.send("POST", orderPath(foreign.ID)+"/ship", "", nil), 200)
	const endpoint = "/notifications/batch"
	req := func(ids ...int64) store.NotificationBatchInput { return store.NotificationBatchInput{OrderIDs: ids} }
	expectStatus(t, staff.send("POST", endpoint, "", req(a.ID, a.ID)), 400)
	expectStatus(t, staff.send("POST", endpoint, "", req(a.ID, pending.ID)), 409)
	expectStatus(t, staff.send("POST", endpoint, "", req(a.ID, foreign.ID)), 404)
	// Simulate published but missing notification, without requiring Redis.
	var eventA, eventB int64
	for i, order := range []store.Order{a, b} {
		out := &eventA
		if i == 1 {
			out = &eventB
		}
		if err := data.DB().QueryRowContext(t.Context(), `UPDATE shipment_outbox SET published_at=now() WHERE order_id=$1 RETURNING id`, order.ID).Scan(out); err != nil {
			t.Fatal(err)
		}
	}
	if err := data.RecordShipmentNotification(t.Context(), eventB); err != nil {
		t.Fatal(err)
	}
	type response struct {
		Items []store.NotificationBatchResult `json:"items"`
	}
	got := decode[response](t, staff.send("POST", endpoint, "", req(a.ID, b.ID)), 202)
	if !reflect.DeepEqual(got.Items, []store.NotificationBatchResult{{OrderID: a.ID, Status: "queued"}, {OrderID: b.ID, Status: "already_recorded"}}) {
		t.Fatalf("unexpected results %+v", got)
	}
	for _, event := range []struct {
		id   int64
		want bool
	}{{eventA, true}, {eventB, false}} {
		var unpublished bool
		if err := data.DB().QueryRowContext(t.Context(), `SELECT published_at IS NULL FROM shipment_outbox WHERE id=$1`, event.id).Scan(&unpublished); err != nil || unpublished != event.want {
			t.Fatal(fmt.Sprintf("event state %d: %v, %v", event.id, unpublished, err))
		}
	}
	if err := data.RecordShipmentNotification(t.Context(), eventA); err != nil {
		t.Fatal(err)
	}
	if err := data.RecordShipmentNotification(t.Context(), eventA); err != nil {
		t.Fatal(err)
	}
	again := decode[response](t, staff.send("POST", endpoint, "", req(a.ID, b.ID)), 202)
	for _, r := range again.Items {
		if r.Status != "already_recorded" {
			t.Fatalf("repeat queued completed event %+v", r)
		}
	}
	notifications := decode[[]store.ShipmentNotification](t, staff.send("GET", "/notifications", "", nil), 200)
	if len(notifications) != 2 {
		t.Fatalf("unexpected notifications: %+v", notifications)
	}
	if getStock(t, admin, sku.ID) != 7 {
		t.Fatal("notification retry changed inventory")
	}
}
