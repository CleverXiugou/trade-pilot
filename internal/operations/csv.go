package operations

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"golang.org/x/text/encoding/simplifiedchinese"
)

const MaxCSVBytes = 1 << 20
const maxCSVRows = 1000

func ReadOrdersCSV(input io.Reader) ([]store.ImportOrder, error) {
	contents, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	bom := []byte("\uFEFF")
	if !utf8.Valid(contents) {
		// A Chinese Windows Excel export can use GBK, which is a subset of GB18030.
		if bytes.HasPrefix(contents, bom) {
			return nil, errors.New("CSV has an invalid UTF-8 encoding")
		}
		decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(contents)
		if err != nil || bytes.ContainsRune(decoded, utf8.RuneError) {
			return nil, errors.New("CSV encoding is invalid; save the file as UTF-8 or GBK")
		}
		contents = decoded
	}

	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(contents, bom)))
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read CSV header: %w", err)
	}
	columns := make(map[string]int, len(header))
	for index, name := range header {
		switch name {
		case "external_order_no", "customer", "sku_code", "quantity", "product_name", "unit_price":
		default:
			return nil, fmt.Errorf("unexpected CSV column %q", name)
		}
		if _, exists := columns[name]; exists {
			return nil, fmt.Errorf("duplicate CSV column %q", name)
		}
		columns[name] = index
	}
	for _, name := range []string{"external_order_no", "customer", "sku_code", "quantity"} {
		if _, exists := columns[name]; !exists {
			return nil, fmt.Errorf("missing required CSV column %q", name)
		}
	}

	orders := make([]store.ImportOrder, 0)
	byNumber := map[string]int{}
	for recordIndex := 1; ; recordIndex++ {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("CSV record %d: %w", recordIndex+1, err)
		}
		if recordIndex > maxCSVRows {
			return nil, errors.New("CSV may contain at most 1000 item rows")
		}
		line, _ := reader.FieldPos(0)
		number := strings.TrimSpace(row[columns["external_order_no"]])
		customer := strings.TrimSpace(row[columns["customer"]])
		code := strings.TrimSpace(row[columns["sku_code"]])
		quantity, err := strconv.ParseInt(strings.TrimSpace(row[columns["quantity"]]), 10, 64)
		switch {
		case !validText(number, 80):
			return nil, fmt.Errorf("CSV line %d: external_order_no must contain 1 to 80 characters", line)
		case !validText(customer, 120):
			return nil, fmt.Errorf("CSV line %d: customer must contain 1 to 120 characters", line)
		case !validText(code, 80):
			return nil, fmt.Errorf("CSV line %d: sku_code must contain 1 to 80 characters", line)
		case err != nil || quantity < 1 || quantity > 1000000:
			return nil, fmt.Errorf("CSV line %d: quantity must be an integer between 1 and 1000000", line)
		}
		if column, exists := columns["product_name"]; exists {
			if name := strings.TrimSpace(row[column]); name != "" && !validText(name, 120) {
				return nil, fmt.Errorf("CSV line %d: product_name must contain at most 120 characters and no NUL", line)
			}
		}
		var price *int64
		if column, exists := columns["unit_price"]; exists && strings.TrimSpace(row[column]) != "" {
			cents, valid := parseUnitPrice(strings.TrimSpace(row[column]))
			if !valid {
				return nil, fmt.Errorf("CSV line %d: unit_price must be between 0 and 10000000.00 with at most two decimal places", line)
			}
			price = &cents
		}

		index, exists := byNumber[number]
		if !exists {
			index = len(orders)
			byNumber[number] = index
			orders = append(orders, store.ImportOrder{Number: number, Customer: customer})
		}
		order := &orders[index]
		if order.Customer != customer {
			return nil, fmt.Errorf("CSV line %d: customer differs for order %q", line, number)
		}

		existing := -1
		total := quantity
		for index, item := range order.Items {
			if item.Code == code {
				total += item.Quantity
				if sameUnitPrice(item.UnitPriceCents, price) {
					existing = index
				}
			}
		}
		if total > 1000000 {
			return nil, fmt.Errorf("CSV line %d: total quantity for SKU %q exceeds 1000000", line, code)
		}
		if existing >= 0 {
			order.Items[existing].Quantity += quantity
			continue
		}
		if len(order.Items) == 50 {
			return nil, fmt.Errorf("CSV line %d: an order may contain at most 50 item lines after merging", line)
		}
		order.Items = append(order.Items, store.ImportItem{Code: code, Quantity: quantity, UnitPriceCents: price})
	}
	if len(orders) == 0 {
		return nil, errors.New("CSV must contain at least one order")
	}
	return orders, nil
}

func sameUnitPrice(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// CSV prices are in yuan. Parse the two parts as integers to keep cents exact.
func parseUnitPrice(value string) (int64, bool) {
	yuanText, fraction, hasDecimal := strings.Cut(value, ".")
	yuan, err := strconv.ParseUint(yuanText, 10, 64)
	if err != nil || yuan > 10000000 {
		return 0, false
	}
	cents := yuan * 100
	if hasDecimal {
		if len(fraction) < 1 || len(fraction) > 2 {
			return 0, false
		}
		part, err := strconv.ParseUint(fraction, 10, 64)
		if err != nil {
			return 0, false
		}
		if len(fraction) == 1 {
			part *= 10
		}
		cents += part
	}
	return int64(cents), cents <= 1000000000
}

func validText(value string, maximum int) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= maximum
}
