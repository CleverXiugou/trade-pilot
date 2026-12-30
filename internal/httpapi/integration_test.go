package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/agent"
	"github.com/CleverXiugou/trade-pilot/internal/httpapi"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

const demoPassword = "Pilot-Test-2026"

func testStore(t *testing.T) *store.Store {
	t.Helper()
	dsn := os.Getenv("TRADEPILOT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TRADEPILOT_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	base, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { base.DB().Close() })

	// Each suite owns its schema, so reruns can share one test database.
	schema := fmt.Sprintf("tradepilot_test_%d", time.Now().UnixNano())
	if _, err := base.DB().ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := base.DB().ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})

	testURL, err := url.Parse(dsn)
	if err != nil || testURL.Host == "" {
		t.Fatalf("test database URL must be a PostgreSQL URL: %v", err)
	}
	query := testURL.Query()
	query.Set("search_path", schema)
	testURL.RawQuery = query.Encode()
	data, err := store.Open(testURL.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { data.DB().Close() })
	migrationsDir := filepath.Join("..", "..", "db", "migrations")
	migrations, err := os.ReadDir(migrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	applied := 0
	for _, migration := range migrations {
		if migration.IsDir() || filepath.Ext(migration.Name()) != ".sql" {
			continue
		}
		ddl, err := os.ReadFile(filepath.Join(migrationsDir, migration.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := data.DB().ExecContext(ctx, string(ddl)); err != nil {
			t.Fatalf("apply migration %s: %v", migration.Name(), err)
		}
		applied++
	}
	if applied == 0 {
		t.Fatal("no SQL migrations found")
	}
	if err := data.SeedDemo(ctx, demoPassword); err != nil {
		t.Fatal(err)
	}
	return data
}

type client struct {
	router http.Handler
	token  string
}

func (c client) send(method, path, key string, body any) *httptest.ResponseRecorder {
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			panic(err)
		}
	}
	request := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(data))
	request.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	response := httptest.NewRecorder()
	c.router.ServeHTTP(response, request)
	return response
}

func expectStatus(t *testing.T, response *httptest.ResponseRecorder, expected int) {
	t.Helper()
	if response.Code != expected {
		t.Fatalf("status %d, want %d: %s", response.Code, expected, response.Body)
	}
}

func decode[T any](t *testing.T, response *httptest.ResponseRecorder, status int) T {
	t.Helper()
	expectStatus(t, response, status)
	var value T
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func login(t *testing.T, router http.Handler, tenant, role string) client {
	t.Helper()
	anonymous := client{router: router}
	response := anonymous.send("POST", "/auth/login", "", map[string]string{
		"email": role + "@" + tenant + ".example", "password": demoPassword,
	})
	session := decode[struct{ Token string }](t, response, http.StatusOK)
	if session.Token == "" {
		t.Fatal("missing session token")
	}
	return client{router: router, token: session.Token}
}

func createSKU(t *testing.T, admin client, code string, stock int64) store.SKU {
	t.Helper()
	product := decode[store.Product](t, admin.send("POST", "/products", "", map[string]string{"name": code}), 201)
	sku := decode[store.SKU](t, admin.send("POST", "/skus", "", map[string]any{
		"product_id": product.ID, "code": code, "price_cents": 1990, "safety_stock": 2,
	}), 201)
	if stock > 0 {
		expectStatus(t, admin.send("POST", skuPath(sku.ID)+"/adjustments", "", map[string]any{
			"delta": stock, "reason": "opening stock",
		}), 200)
	}
	return sku
}

func skuPath(id int64) string   { return fmt.Sprintf("/skus/%d", id) }
func orderPath(id int64) string { return fmt.Sprintf("/orders/%d", id) }

func getStock(t *testing.T, c client, skuID int64) int64 {
	t.Helper()
	skus := decode[[]store.SKU](t, c.send("GET", "/skus?after_id="+strconv.FormatInt(skuID-1, 10), "", nil), 200)
	if len(skus) == 0 || skus[0].ID != skuID {
		t.Fatalf("missing SKU %d", skuID)
	}
	return skus[0].Stock
}

func input(skuID, quantity int64) store.OrderInput {
	return store.OrderInput{Customer: "test customer", Items: []store.ItemInput{{SKUID: skuID, Quantity: quantity}}}
}

func concurrently(count int, run func(int) *httptest.ResponseRecorder) []*httptest.ResponseRecorder {
	var group sync.WaitGroup
	start := make(chan struct{})
	responses := make([]*httptest.ResponseRecorder, count)
	for i := range responses {
		group.Go(func() {
			<-start
			responses[i] = run(i)
		})
	}
	close(start)
	group.Wait()
	return responses
}

func TestOrderWorkflow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	router := httpapi.New(data, nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	other := login(t, router, "harbor", "admin")

	t.Run("concurrent orders do not oversell", func(t *testing.T) {
		sku := createSKU(t, admin, "LOW-STOCK", 5)
		responses := concurrently(12, func(i int) *httptest.ResponseRecorder {
			return staff.send("POST", "/orders", fmt.Sprintf("low-stock-%d", i), input(sku.ID, 1))
		})
		var created int
		for _, response := range responses {
			if response.Code == http.StatusCreated {
				created++
				continue
			}
			expectStatus(t, response, http.StatusConflict)
		}
		if stock := getStock(t, admin, sku.ID); created != 5 || stock != 0 {
			t.Fatalf("created %d orders, stock %d; want 5 orders and zero stock", created, stock)
		}
	})

	t.Run("retries charge stock once and concurrent cancellation restores once", func(t *testing.T) {
		sku := createSKU(t, admin, "RETRY", 10)
		responses := concurrently(8, func(_ int) *httptest.ResponseRecorder {
			return staff.send("POST", "/orders", "repeat", input(sku.ID, 3))
		})
		var orderID int64
		var created int
		for _, response := range responses {
			if response.Code == 201 {
				created++
			} else {
				expectStatus(t, response, 200)
			}
			order := decode[store.Order](t, response, response.Code)
			if orderID != 0 && orderID != order.ID {
				t.Fatalf("retry returned a different order ID")
			}
			orderID = order.ID
		}
		if stock := getStock(t, admin, sku.ID); created != 1 || stock != 7 {
			t.Fatalf("created %d orders, stock %d; want 1 order and stock 7", created, stock)
		}
		expectStatus(t, staff.send("POST", "/orders", "repeat", input(sku.ID, 4)), 409)

		for _, response := range concurrently(8, func(_ int) *httptest.ResponseRecorder {
			return staff.send("POST", orderPath(orderID)+"/cancel", "", nil)
		}) {
			order := decode[store.Order](t, response, 200)
			if order.Status != store.Cancelled {
				t.Fatalf("unexpected cancellation status %s", order.Status)
			}
		}
		movements := decode[[]store.Movement](t, admin.send("GET", skuPath(sku.ID)+"/movements", "", nil), 200)
		if len(movements) != 3 || movements[0].Delta != 3 || movements[1].Delta != -3 ||
			getStock(t, admin, sku.ID) != 10 {
			t.Fatalf("unexpected inventory ledger: %+v", movements)
		}
		expectStatus(t, staff.send("POST", orderPath(orderID)+"/ship", "", nil), 409)
	})

	t.Run("failure on second SKU rolls back order and first deduction", func(t *testing.T) {
		first := createSKU(t, admin, "ROLLBACK-A", 5)
		second := createSKU(t, admin, "ROLLBACK-B", 1)
		order := input(first.ID, 2)
		order.Items = append(order.Items, store.ItemInput{SKUID: second.ID, Quantity: 2})
		expectStatus(t, staff.send("POST", "/orders", "rollback", order), 409)
		if stock := getStock(t, admin, first.ID); stock != 5 {
			t.Fatalf("first SKU stock %d after rollback, want 5", stock)
		}
		movements := decode[[]store.Movement](t, admin.send("GET", skuPath(first.ID)+"/movements", "", nil), 200)
		if len(movements) != 1 {
			t.Fatalf("rolled-back movement was retained: %+v", movements)
		}
		order.Items[1].Quantity = 1
		expectStatus(t, staff.send("POST", "/orders", "rollback", order), 201)
	})

	t.Run("access is tenant scoped and inventory writes require admin", func(t *testing.T) {
		sku := createSKU(t, admin, "TENANT-SCOPE", 8)
		order := decode[store.Order](t, staff.send("POST", "/orders", "shared-key", input(sku.ID, 3)), 201)

		expectStatus(t, staff.send("POST", skuPath(sku.ID)+"/adjustments", "", map[string]any{"delta": 1, "reason": "test"}), 403)
		expectStatus(t, other.send("POST", skuPath(sku.ID)+"/adjustments", "", map[string]any{"delta": 1, "reason": "test"}), 404)
		expectStatus(t, other.send("GET", skuPath(sku.ID)+"/movements", "", nil), 404)
		expectStatus(t, other.send("GET", orderPath(order.ID), "", nil), 404)
		expectStatus(t, other.send("POST", orderPath(order.ID)+"/cancel", "", nil), 404)
		expectStatus(t, other.send("POST", "/orders", "shared-key", input(sku.ID, 3)), 404)
		orders := decode[[]store.Order](t, other.send("GET", "/orders", "", nil), 200)
		if len(orders) != 0 {
			t.Fatalf("other merchant sees %d orders", len(orders))
		}

		otherSKU := createSKU(t, other, "TENANT-SCOPE", 7)
		expectStatus(t, other.send("POST", "/orders", "shared-key", input(otherSKU.ID, 3)), 201)
		expectStatus(t, staff.send("POST", orderPath(order.ID)+"/ship", "", nil), 200)
		expectStatus(t, staff.send("POST", orderPath(order.ID)+"/cancel", "", nil), 409)
	})
}

func TestAgentUsesTenantDataAndReturnsEvidence(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)

	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		w.Header().Set("Content-Type", "application/json")
		if last.Role == "user" {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"one","type":"function","function":{"name":"recommend_replenishment","arguments":"{}"}}]}}]}`)
			return
		}

		var report store.Replenishment
		if err := json.Unmarshal([]byte(last.Content), &report); err != nil {
			t.Error(err)
		}
		if last.Role != "tool" || len(report.Items) != 1 || report.Items[0].Code != "OWN-SKU" {
			t.Errorf("unexpected tool result: %s", last.Content)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"OWN-SKU 建议补货 2 件。"}}]}`)
	}))
	t.Cleanup(model.Close)

	assistant, err := agent.New(data, model.URL, "integration-model", "")
	if err != nil {
		t.Fatal(err)
	}
	router := httpapi.New(data, assistant, nil)
	admin := login(t, router, "orchard", "admin")
	other := login(t, router, "harbor", "admin")
	own := createSKU(t, admin, "OWN-SKU", 6)
	createSKU(t, other, "OTHER-SKU", 0)
	order := decode[store.Order](t, admin.send("POST", "/orders", "ship", input(own.ID, 4)), 201)
	expectStatus(t, admin.send("POST", orderPath(order.ID)+"/ship", "", nil), 200)
	pending := decode[store.Order](t, admin.send("POST", "/orders", "cancel", input(own.ID, 1)), 201)
	expectStatus(t, admin.send("POST", orderPath(pending.ID)+"/cancel", "", nil), 200)

	result := decode[agent.Answer](t, admin.send("POST", "/agent/ask", "", map[string]string{"question": "哪些 SKU 要补货？"}), 200)
	if !strings.Contains(result.Text, "2 件") || len(result.Evidence) != 1 ||
		result.Evidence[0].Tool != "recommend_replenishment" {
		t.Fatalf("unexpected answer: %+v", result)
	}
	var report store.Replenishment
	if err := json.Unmarshal(result.Evidence[0].Data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Items) != 1 || report.Items[0].SKUID != own.ID || report.Items[0].Stock != 2 ||
		report.Items[0].ShippedQuantity != 4 || report.Items[0].SuggestedQuantity != 2 ||
		report.To.Sub(report.From) != 7*24*time.Hour {
		t.Fatalf("unexpected replenishment report: %+v", report)
	}
}
