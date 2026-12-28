package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/CleverXiugou/trade-pilot/internal/store"
)

type recordingReader struct {
	Reader
	tenantID int64
	beforeID int64
	status   string
}

func (r *recordingReader) ListOrders(_ context.Context, tenantID, beforeID int64, status string) ([]store.Order, error) {
	r.tenantID, r.beforeID, r.status = tenantID, beforeID, status
	return []store.Order{{ID: 10, Customer: "private customer", Status: store.Shipped}}, nil
}

func TestOrderToolUsesAuthenticatedTenant(t *testing.T) {
	reader := &recordingReader{}
	assistant := &Agent{reader: reader}
	var call toolCall
	call.Function.Name = "list_orders"
	call.Function.Arguments = `{"tenant_id":99,"before_id":15,"status":"shipped"}`
	if _, err := assistant.executeTool(t.Context(), 4, call); err == nil || reader.tenantID != 0 {
		t.Fatal("tool should reject a tenant argument before reading data")
	}

	call.Function.Arguments = `{"before_id":15,"status":"shipped"}`
	data, err := assistant.executeTool(t.Context(), 4, call)
	if err != nil {
		t.Fatal(err)
	}
	if reader.tenantID != 4 || reader.beforeID != 15 || reader.status != "shipped" {
		t.Fatalf("unexpected read: %+v", reader)
	}
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["status"] != "shipped" || strings.Contains(string(data), "private customer") {
		t.Fatalf("unexpected tool output: %s", data)
	}

	call.Function.Name = "cancel_order"
	if _, err := assistant.executeTool(t.Context(), 4, call); err == nil {
		t.Fatal("agent must reject write tools")
	}
}
