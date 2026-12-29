package store

import (
	"errors"
	"reflect"
	"testing"
)

func TestNormalizeStockBatch(t *testing.T) {
	original := StockAdjustmentBatch{Reason: "  count  ", Items: []StockAdjustmentItem{{SKUID: 2, Delta: -1}, {SKUID: 1, Delta: 3}}}
	got, err := normalizeStockBatch(original)
	if err != nil || got.Reason != "count" || !reflect.DeepEqual(got.Items, []StockAdjustmentItem{{SKUID: 1, Delta: 3}, {SKUID: 2, Delta: -1}}) || original.Items[0].SKUID != 2 {
		t.Fatalf("unexpected normalized batch: %+v, %v", got, err)
	}
	for _, input := range []StockAdjustmentBatch{
		{}, {Reason: " ", Items: original.Items}, {Reason: "count", Items: []StockAdjustmentItem{{SKUID: 1, Delta: 0}}},
		{Reason: "count", Items: []StockAdjustmentItem{{SKUID: 1, Delta: 1}, {SKUID: 1, Delta: -1}}},
		{Reason: "count", Items: []StockAdjustmentItem{{SKUID: 1, Delta: 1000001}}},
		{Reason: "count", Items: []StockAdjustmentItem{{SKUID: 0, Delta: 1}}},
		{Reason: "null\x00", Items: original.Items},
	} {
		if _, err := normalizeStockBatch(input); !errors.Is(err, ErrInvalidStockBatch) {
			t.Fatalf("invalid input accepted: %+v, %v", input, err)
		}
	}
}

func TestNormalizeNotificationOrderIDs(t *testing.T) {
	original := []int64{3, 1, 2}
	got, err := normalizeOrderIDs(original)
	if err != nil || !reflect.DeepEqual(got, []int64{1, 2, 3}) || original[0] != 3 {
		t.Fatalf("unexpected normalized IDs: %v, %v", got, err)
	}
	for _, ids := range [][]int64{nil, {1, 1}, {0}, {-1}, make([]int64, 51)} {
		if _, err := normalizeOrderIDs(ids); !errors.Is(err, ErrInvalidNotificationBatch) {
			t.Fatalf("invalid IDs accepted: %v, %v", ids, err)
		}
	}
}
