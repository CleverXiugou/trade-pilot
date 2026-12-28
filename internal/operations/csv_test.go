package operations

import (
	"bytes"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestReadOrdersCSVExcelChinese(t *testing.T) {
	csv := "external_order_no,customer,sku_code,quantity\r\n" +
		"DEMO-001,演示客户甲,COFFEE-01,10\r\n" +
		"DEMO-002,演示客户乙,APPLE,101\r\n" +
		"DEMO-003,演示客户甲,BANANA,70\r\n"
	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(csv))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"UTF-8", []byte(csv)},
		{"UTF-8 with BOM", []byte("\uFEFF" + csv)},
		{"UTF-8 with BOM and quoted header", []byte("\uFEFF" + strings.Replace(csv, "external_order_no", `"external_order_no"`, 1))},
		{"Excel Chinese CSV", gbk},
	} {
		t.Run(test.name, func(t *testing.T) {
			orders, err := ReadOrdersCSV(bytes.NewReader(test.data))
			if err != nil {
				t.Fatal(err)
			}
			if len(orders) != 3 || orders[0].Customer != "演示客户甲" ||
				orders[1].Items[0].Quantity != 101 || orders[2].Items[0].Code != "BANANA" {
				t.Fatalf("unexpected orders: %+v", orders)
			}
		})
	}
}

func TestReadOrdersCSVReportsInvalidField(t *testing.T) {
	csv := "external_order_no,customer,sku_code,quantity\nDEMO-001,演示客户甲,COFFEE-01,0\n"
	_, err := ReadOrdersCSV(strings.NewReader(csv))
	if err == nil || !strings.Contains(err.Error(), "CSV line 2: quantity") {
		t.Fatalf("expected error naming the quantity field, got %v", err)
	}
}
