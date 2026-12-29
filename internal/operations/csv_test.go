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

func TestReadOrdersCSVOptionalColumns(t *testing.T) {
	csv := "external_order_no,customer,sku_code,quantity,unit_price,product_name\n" +
		"A1,客户甲,COFFEE,2,15.90,挂耳咖啡\n" +
		"A1,客户甲,COFFEE,1,15.9,咖啡\n" +
		"A1,客户甲,COFFEE,2,19.90,咖啡\n" +
		"A1,客户甲,COFFEE,1,0,咖啡\n" +
		"A1,客户甲,COFFEE,1,,\n"
	orders, err := ReadOrdersCSV(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	if len(orders) != 1 || len(orders[0].Items) != 4 {
		t.Fatalf("unexpected orders: %+v", orders)
	}
	items := orders[0].Items
	for i, want := range []struct{ quantity, price int64 }{{3, 1590}, {2, 1990}, {1, 0}} {
		if items[i].Quantity != want.quantity || items[i].UnitPriceCents == nil || *items[i].UnitPriceCents != want.price {
			t.Fatalf("line %d does not match %+v", i, want)
		}
	}
	if items[3].Quantity != 1 || items[3].UnitPriceCents != nil {
		t.Fatal("blank price should defer to the catalog price")
	}
}

func TestReadOrdersCSVRejectsInvalidUnitPrice(t *testing.T) {
	for _, price := range []string{"-1", "+1", "1.001", "1e2", "1.", "10000000.01"} {
		t.Run(price, func(t *testing.T) {
			csv := "external_order_no,customer,sku_code,quantity,unit_price\nA1,客户甲,COFFEE,1," + price + "\n"
			_, err := ReadOrdersCSV(strings.NewReader(csv))
			if err == nil || !strings.Contains(err.Error(), "CSV line 2: unit_price") {
				t.Fatalf("expected error naming the price field, got %v", err)
			}
		})
	}
}
