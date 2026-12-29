package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/httpapi"
	"github.com/CleverXiugou/trade-pilot/internal/operations"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func uploadCSV(c client, source, contents string) *httptest.ResponseRecorder {
	request := httptest.NewRequest("POST", "/api/v1/imports?source="+source, strings.NewReader(contents))
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "text/csv")
	response := httptest.NewRecorder()
	c.router.ServeHTTP(response, request)
	return response
}

func TestImportBatchCommitsOrdersStockAndJobResults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	router := httpapi.New(data, nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	coffee := createSKU(t, admin, "BATCH-COFFEE", 10)
	apple := createSKU(t, admin, "BATCH-APPLE", 2)
	const header = "external_order_no,customer,sku_code,quantity,unit_price\n"
	const rows = "A,客户甲,BATCH-COFFEE,2,15.90\nA,客户甲,BATCH-COFFEE,1,\n" +
		"B,客户乙,BATCH-COFFEE,1,\nB,客户乙,BATCH-APPLE,1,\n"
	prepare := func(csv string) (store.ImportSummary, store.ImportBatch) {
		t.Helper()
		summary := decode[store.ImportSummary](t, uploadCSV(staff, "batch-test", header+csv), 202)
		jobs, err := data.ClaimImports(t.Context(), 100)
		if err != nil || len(jobs) != 2 {
			t.Fatalf("expected two claimed orders: %d %v", len(jobs), err)
		}
		batch, err := data.PrepareImportBatch(t.Context(), jobs)
		if err != nil {
			t.Fatal(err)
		}
		return summary, batch
	}
	summary, batch := prepare(rows)
	if err := data.CommitImportBatch(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	detail := decode[store.ImportDetail](t, staff.send("GET", fmt.Sprintf("/imports/%d", summary.ID), "", nil), 200)
	if detail.Succeeded != 2 || detail.Results[0].OrderID == nil {
		t.Fatalf("batch result was not committed with the orders: %+v", detail)
	}
	order := decode[store.Order](t, staff.send("GET", orderPath(*detail.Results[0].OrderID), "", nil), 200)
	expected := []store.OrderItem{
		{SKUID: coffee.ID, Quantity: 2, UnitPriceCents: 1590},
		{SKUID: coffee.ID, Quantity: 1, UnitPriceCents: 1990},
	}
	if !slices.Equal(order.Items, expected) || getStock(t, staff, coffee.ID) != 6 || getStock(t, staff, apple.ID) != 1 {
		t.Fatalf("unexpected batch stock or priced order: %+v", order)
	}

	_, replay := prepare(rows)
	if err := data.CommitImportBatch(t.Context(), replay); !errors.Is(err, store.ErrImportBatchFallback) {
		t.Fatalf("duplicate batch should use the individual idempotency path, got %v", err)
	}
	failed, shortage := prepare("C,客户丙,BATCH-COFFEE,2,\nD,客户丁,BATCH-APPLE,2,\n")
	if err := data.CommitImportBatch(t.Context(), shortage); !errors.Is(err, store.ErrImportBatchFallback) {
		t.Fatalf("stock shortage should use the individual validation path, got %v", err)
	}
	if getStock(t, staff, coffee.ID) != 6 || getStock(t, staff, apple.ID) != 1 {
		t.Fatal("failed batch committed a partial inventory deduction")
	}
	detail = decode[store.ImportDetail](t, staff.send("GET", fmt.Sprintf("/imports/%d", failed.ID), "", nil), 200)
	if detail.Processing != 2 || detail.Succeeded != 0 {
		t.Fatalf("rolled-back batch changed job results: %+v", detail)
	}
}

func TestImportsAndPurchasing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	router := httpapi.New(data, nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	harbor := login(t, router, "harbor", "admin")
	a := createSKU(t, admin, "IMPORT-A", 5)
	b := createSKU(t, admin, "IMPORT-B", 3)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		operations.RunImports(workerCtx, data, 4)
	}()
	defer func() { stop(); <-done }()

	expectStatus(t, uploadCSV(staff, "offline", "customer,quantity\nAlice,1\n"), 400)
	csv := "\uFEFFexternal_order_no,customer,sku_code,quantity\n" +
		"EXT-1,客户甲,IMPORT-A,3\nEXT-1,客户甲,IMPORT-B,1\nEXT-2,客户乙,IMPORT-A,6\nEXT-3,客户丙,UNKNOWN,1\n"
	batch := decode[store.ImportSummary](t, uploadCSV(staff, "offline", csv), 202)
	if batch.Total != 3 {
		t.Fatalf("grouped order count = %d", batch.Total)
	}
	importPath := fmt.Sprintf("/imports/%d", batch.ID)
	expectStatus(t, harbor.send("GET", importPath, "", nil), 404)
	expectStatus(t, harbor.send("POST", importPath+"/retry", "", nil), 404)
	awaitBatch := func(id int64, successes, failures int) store.ImportDetail {
		t.Helper()
		var got store.ImportDetail
		waitFor(t, ctx, func() bool {
			got = decode[store.ImportDetail](t, staff.send("GET", fmt.Sprintf("/imports/%d", id), "", nil), 200)
			return got.Succeeded == successes && got.Failed == failures && got.Queued+got.Processing == 0
		})
		return got
	}

	first := awaitBatch(batch.ID, 1, 2)
	if first.Results[0].OrderID == nil || !strings.Contains(*first.Results[1].Failure, "insufficient stock") ||
		!strings.Contains(*first.Results[2].Failure, "UNKNOWN") {
		t.Fatalf("unexpected per-order results: %+v", first.Results)
	}
	legacyPayload, err := json.Marshal(store.OrderInput{Customer: "客户甲", Items: []store.ItemInput{
		{SKUID: a.ID, Quantity: 3}, {SKUID: b.ID, Quantity: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var recordedHash []byte
	if err := data.DB().QueryRowContext(ctx, "SELECT request_hash FROM orders WHERE id = $1", *first.Results[0].OrderID).Scan(&recordedHash); err != nil {
		t.Fatal(err)
	}
	if legacyHash := sha256.Sum256(legacyPayload); !slices.Equal(recordedHash, legacyHash[:]) {
		t.Fatal("unpriced imports must keep the request hash used by earlier versions")
	}
	gbk, err := simplifiedchinese.GBK.NewEncoder().String(strings.TrimPrefix(csv, "\uFEFF"))
	if err != nil {
		t.Fatal(err)
	}
	duplicate := decode[store.ImportSummary](t, uploadCSV(staff, "offline", gbk), 202)
	replay := awaitBatch(duplicate.ID, 1, 2)
	if replay.Results[0].OrderID == nil || *replay.Results[0].OrderID != *first.Results[0].OrderID ||
		getStock(t, admin, a.ID) != 2 || getStock(t, admin, b.ID) != 2 {
		t.Fatal("duplicate upload changed an existing order or inventory")
	}

	purchaseInput := store.PurchaseInput{Supplier: "Coffee Supplier", Items: []store.ItemInput{
		{SKUID: a.ID, Quantity: 10}, {SKUID: b.ID, Quantity: 2},
	}}
	expectStatus(t, staff.send("POST", "/purchases", "", purchaseInput), 403)
	purchase := decode[store.Purchase](t, admin.send("POST", "/purchases", "", purchaseInput), 201)
	if purchase.Status != "ordered" || purchase.Quantity != 12 {
		t.Fatalf("unexpected purchase: %+v", purchase)
	}
	purchasePath := fmt.Sprintf("/purchases/%d", purchase.ID)
	expectStatus(t, harbor.send("GET", purchasePath, "", nil), 404)

	receipt := map[string][]store.ItemInput{"items": {
		{SKUID: a.ID, Quantity: 4}, {SKUID: b.ID, Quantity: 1},
	}}
	for _, result := range concurrently(5, func(_ int) *httptest.ResponseRecorder {
		return admin.send("POST", purchasePath+"/receive", "receipt-one", receipt)
	}) {
		partial := decode[store.Purchase](t, result, 200)
		if partial.Status != "partial" || partial.Received != 5 {
			t.Fatalf("unexpected receipt: %+v", partial)
		}
	}
	if getStock(t, admin, a.ID) != 6 || getStock(t, admin, b.ID) != 3 {
		t.Fatal("receipt retry changed stock twice")
	}

	invalid := map[string][]store.ItemInput{"items": {{SKUID: a.ID, Quantity: 1}, {SKUID: b.ID, Quantity: 2}}}
	expectStatus(t, admin.send("POST", purchasePath+"/receive", "excess", invalid), 409)
	if getStock(t, admin, a.ID) != 6 {
		t.Fatal("over-receipt did not roll back the earlier SKU")
	}

	expectStatus(t, staff.send("POST", importPath+"/retry", "", nil), 202)
	retried := awaitBatch(batch.ID, 2, 1)
	if retried.Results[1].OrderID == nil || getStock(t, admin, a.ID) != 0 {
		t.Fatal("failed order did not succeed after receipt")
	}

	remaining := map[string][]store.ItemInput{"items": {{SKUID: a.ID, Quantity: 6}, {SKUID: b.ID, Quantity: 1}}}
	complete := decode[store.Purchase](t, admin.send("POST", purchasePath+"/receive", "receipt-two", remaining), 200)
	if complete.Status != "received" || complete.Received != 12 {
		t.Fatalf("purchase was not fully received: %+v", complete)
	}
	movements := decode[[]store.Movement](t, admin.send("GET", skuPath(a.ID)+"/movements", "", nil), 200)
	if movements[0].Reason != "purchase_received" || movements[0].ReceiptID == nil || movements[0].Delta != 6 {
		t.Fatalf("missing receipt reference in inventory movements: %+v", movements[0])
	}
}

func TestImportPricesAndInventory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	router := httpapi.New(data, nil, nil)
	staff := login(t, router, "orchard", "staff")
	admin := login(t, router, "orchard", "admin")
	coffee := createSKU(t, admin, "COFFEE-PRICED", 10)
	apple := createSKU(t, admin, "APPLE-PRICED", 0)

	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		operations.RunImports(ctx, data, 4)
	}()
	defer func() { stop(); <-done }()

	importCSV := func(rows string) store.ImportResult {
		t.Helper()
		const header = "external_order_no,customer,sku_code,quantity,product_name,unit_price\n"
		batch := decode[store.ImportSummary](t, uploadCSV(staff, "douyin", header+rows), 202)
		var detail store.ImportDetail
		waitFor(t, ctx, func() bool {
			detail = decode[store.ImportDetail](t, staff.send("GET", fmt.Sprintf("/imports/%d", batch.ID), "", nil), 200)
			return detail.Succeeded+detail.Failed == 1
		})
		return detail.Results[0]
	}
	const rows = "D1,客户甲,COFFEE-PRICED,2,咖啡,15.90\n" +
		"D1,客户甲,COFFEE-PRICED,1,咖啡,15.9\n" +
		"D1,客户甲,COFFEE-PRICED,1,咖啡,0\n" +
		"D1,客户甲,COFFEE-PRICED,1,咖啡,19.90\n" +
		"D1,客户甲,COFFEE-PRICED,1,咖啡,\n"
	created := importCSV(rows)
	if created.OrderID == nil {
		t.Fatalf("priced order did not import: %+v", created)
	}
	path := orderPath(*created.OrderID)
	order := decode[store.Order](t, staff.send("GET", path, "", nil), 200)
	wantItems := []store.OrderItem{
		{SKUID: coffee.ID, Quantity: 1, UnitPriceCents: 0},
		{SKUID: coffee.ID, Quantity: 3, UnitPriceCents: 1590},
		{SKUID: coffee.ID, Quantity: 2, UnitPriceCents: 1990},
	}
	if !slices.Equal(order.Items, wantItems) || getStock(t, staff, coffee.ID) != 4 {
		t.Fatalf("unexpected priced lines: %+v", order.Items)
	}
	duplicate := importCSV(strings.ReplaceAll(rows, "咖啡", "挂耳咖啡"))
	if duplicate.OrderID == nil || *duplicate.OrderID != order.ID || getStock(t, staff, coffee.ID) != 4 {
		t.Fatal("replaying an import deducted stock or failed to match the original order")
	}
	changed := importCSV(strings.Replace(rows, ",15.90\n", ",15.80\n", 1))
	if changed.Failure == nil || !strings.Contains(*changed.Failure, "idempotency key") {
		t.Fatalf("price change should conflict with the original import: %+v", changed)
	}
	failed := importCSV("D2,客户乙,COFFEE-PRICED,1,咖啡,15.90\nD2,客户乙,APPLE-PRICED,1,苹果,5.00\n")
	if failed.Failure == nil || !strings.Contains(*failed.Failure, "insufficient stock") ||
		getStock(t, staff, coffee.ID) != 4 || getStock(t, staff, apple.ID) != 0 {
		t.Fatal("priced order with unavailable stock should roll back every item")
	}
	for range 2 {
		expectStatus(t, staff.send("POST", path+"/cancel", "", nil), 200)
	}
	if getStock(t, staff, coffee.ID) != 10 {
		t.Fatal("cancelling an order should restore the total stock exactly once")
	}
	movements := decode[[]store.Movement](t, staff.send("GET", skuPath(coffee.ID)+"/movements", "", nil), 200)
	if len(movements) != 3 || movements[0].Reason != "order_cancelled" || movements[0].Delta != 6 ||
		movements[1].Reason != "order_created" || movements[1].Delta != -6 {
		t.Fatalf("expected one stock change per operation and SKU: %+v", movements)
	}
}

func TestOverdueReminderIsTenantScopedAndEmittedOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	router := httpapi.New(data, nil, nil)
	admin := login(t, router, "orchard", "admin")
	harbor := login(t, router, "harbor", "admin")
	sku := createSKU(t, admin, "SLA", 10)

	create := func(key string) store.Order {
		return decode[store.Order](t, admin.send("POST", "/orders", key, input(sku.ID, 1)), 201)
	}
	pending, shipped, cancelled, recent := create("old-pending"), create("old-ship"), create("old-cancel"), create("recent")
	expectStatus(t, admin.send("POST", orderPath(shipped.ID)+"/ship", "", nil), 200)
	expectStatus(t, admin.send("POST", orderPath(cancelled.ID)+"/cancel", "", nil), 200)

	if _, err := data.DB().ExecContext(t.Context(),
		"UPDATE orders SET created_at = now() - interval '2 days' WHERE id = ANY($1::bigint[])",
		[]int64{pending.ID, shipped.ID, cancelled.ID}); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	for _, expected := range []int64{1, 0} {
		inserted, err := data.CreateOverdueReminders(t.Context(), cutoff)
		if err != nil || inserted != expected {
			t.Fatalf("inserted %d, expected %d: %v", inserted, expected, err)
		}
	}
	reminders := decode[[]store.ShipmentReminder](t, admin.send("GET", "/reminders", "", nil), http.StatusOK)
	if len(reminders) != 1 || reminders[0].OrderID != pending.ID || reminders[0].OrderStatus != store.Pending {
		t.Fatalf("unexpected reminders including new order %d: %+v", recent.ID, reminders)
	}
	if other := decode[[]store.ShipmentReminder](t, harbor.send("GET", "/reminders", "", nil), 200); len(other) != 0 {
		t.Fatalf("reminders leaked to other merchant: %+v", other)
	}
}
