package httpapi_test

import (
	"fmt"
	"testing"

	"github.com/CleverXiugou/trade-pilot/internal/httpapi"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

func TestCatalogCreationAndOpeningStock(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := httpapi.New(testStore(t), nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	other := login(t, router, "harbor", "admin")

	input := map[string]any{
		"name": "Catalog item", "code": "CATALOG-01", "price_cents": 2500,
		"safety_stock": 5, "initial_stock": 24,
	}
	expectStatus(t, staff.send("POST", "/catalog/items", "", input), 403)
	item := decode[store.SKU](t, admin.send("POST", "/catalog/items", "", input), 201)
	if item.ProductID == 0 || item.Stock != 24 || item.Code != "CATALOG-01" {
		t.Fatalf("unexpected created item: %+v", item)
	}
	movements := decode[[]store.Movement](t, admin.send("GET", skuPath(item.ID)+"/movements", "", nil), 200)
	if len(movements) != 1 || movements[0].Reason != "opening_stock" || movements[0].Delta != 24 {
		t.Fatalf("unexpected opening stock movements: %+v", movements)
	}

	input["name"] = "Duplicate should roll back"
	expectStatus(t, admin.send("POST", "/catalog/items", "", input), 409)
	products := decode[[]store.Product](t, admin.send("GET", "/products", "", nil), 200)
	if len(products) != 1 || products[0].ID != item.ProductID {
		t.Fatalf("duplicate code left an extra product: %+v", products)
	}

	delete(input, "name")
	input["product_id"] = item.ProductID
	input["code"] = "CATALOG-02"
	input["initial_stock"] = 0
	expectStatus(t, other.send("POST", "/catalog/items", "", input), 404)
	second := decode[store.SKU](t, admin.send("POST", "/catalog/items", "", input), 201)
	if second.ProductID != item.ProductID || second.Stock != 0 {
		t.Fatalf("unexpected additional product code: %+v", second)
	}
	zeroMovements := decode[[]store.Movement](t, admin.send("GET", skuPath(second.ID)+"/movements", "", nil), 200)
	if len(zeroMovements) != 0 {
		t.Fatalf("zero stock produced movements: %+v", zeroMovements)
	}
}

func TestCatalogLifecyclePreservesOrderHistory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := httpapi.New(testStore(t), nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	other := login(t, router, "harbor", "admin")

	item := decode[store.SKU](t, admin.send("POST", "/catalog/items", "", map[string]any{
		"name": "Draft", "code": "DRAFT", "price_cents": 100, "safety_stock": 0, "initial_stock": 0,
	}), 201)
	path := fmt.Sprintf("/catalog/items/%d", item.ID)
	edit := map[string]any{"name": "Fresh tea", "code": "TEA-01", "price_cents": 250, "safety_stock": 2}
	expectStatus(t, staff.send("PUT", path, "", edit), 403)
	expectStatus(t, other.send("PUT", path, "", edit), 404)
	expectStatus(t, admin.send("PUT", path, "", edit), 204)

	catalog := func(c client, query string) []store.CatalogItem {
		t.Helper()
		return decode[store.CatalogPage](t, c.send("GET", "/catalog/items"+query, "", nil), 200).Items
	}
	for _, query := range []string{"?q=fresh", "?q=tea-01"} {
		items := catalog(staff, query)
		if len(items) != 1 || items[0].Name != "Fresh tea" || items[0].Code != "TEA-01" ||
			!items[0].Enabled || !items[0].Unused || items[0].PriceCents != 250 {
			t.Fatalf("wrong catalog result for %s: %+v", query, items)
		}
	}
	if items := catalog(other, "?q=tea-01"); len(items) != 0 {
		t.Fatalf("catalog exposed another shop's items: %+v", items)
	}

	extra := decode[store.SKU](t, admin.send("POST", "/catalog/items", "", map[string]any{
		"product_id": item.ProductID, "code": "TEA-WRONG", "price_cents": 300, "safety_stock": 0, "initial_stock": 0,
	}), 201)
	extraPath := fmt.Sprintf("/catalog/items/%d", extra.ID)
	expectStatus(t, other.send("DELETE", extraPath, "", nil), 404)
	expectStatus(t, admin.send("DELETE", extraPath, "", nil), 204)
	if matches := catalog(admin, "?q=TEA-WRONG"); len(matches) != 0 {
		t.Fatalf("deleted code returned in search: %+v", matches)
	}
	if matches := catalog(admin, "?q=TEA-01"); len(matches) != 1 {
		t.Fatalf("deletion removed the other code on the same product: %+v", matches)
	}

	expectStatus(t, admin.send("POST", skuPath(item.ID)+"/adjustments", "", map[string]any{
		"delta": 10, "reason": "opening inventory",
	}), 200)
	order := decode[store.Order](t, staff.send("POST", "/orders", "first", input(item.ID, 2)), 201)
	edit["name"] = "Fresh green tea"
	edit["price_cents"] = 300
	expectStatus(t, admin.send("PUT", path, "", edit), 204)
	next := decode[store.Order](t, staff.send("POST", "/orders", "second", input(item.ID, 1)), 201)
	if next.Items[0].UnitPriceCents != 300 {
		t.Fatalf("new sale did not use the edited price: %+v", next)
	}
	edit["code"] = "TEA-CHANGED"
	expectStatus(t, admin.send("PUT", path, "", edit), 409)
	expectStatus(t, admin.send("DELETE", path, "", nil), 409)
	expectStatus(t, admin.send("PATCH", path+"/status", "", map[string]bool{"enabled": false}), 204)
	expectStatus(t, staff.send("POST", "/orders", "blocked", input(item.ID, 1)), 409)

	replay := decode[store.Order](t, staff.send("POST", "/orders", "first", input(item.ID, 2)), 200)
	if replay.ID != order.ID || replay.Items[0].UnitPriceCents != 250 {
		t.Fatalf("changed catalog details altered the original sale: %+v", replay)
	}
	if active := catalog(staff, "?status=active"); len(active) != 0 {
		t.Fatalf("inactive item appeared in active search: %+v", active)
	}
	if inactive := catalog(staff, "?status=inactive&q=green"); len(inactive) != 1 || inactive[0].Enabled || inactive[0].Unused {
		t.Fatalf("inactive item could not be found: %+v", inactive)
	}
	expectStatus(t, staff.send("POST", orderPath(order.ID)+"/cancel", "", nil), 200)
	expectStatus(t, staff.send("POST", orderPath(next.ID)+"/ship", "", nil), 200)
	movements := decode[[]store.Movement](t, staff.send("GET", skuPath(item.ID)+"/movements", "", nil), 200)
	if len(movements) != 4 || movements[0].Reason != "order_cancelled" || movements[0].Delta != 2 {
		t.Fatalf("inactive item lost its stock history: %+v", movements)
	}
	expectStatus(t, admin.send("PATCH", path+"/status", "", map[string]bool{"enabled": true}), 204)
	expectStatus(t, staff.send("POST", "/orders", "enabled-again", input(item.ID, 1)), 201)
}
