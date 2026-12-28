package operations

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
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
	if !slices.Equal(header, []string{"external_order_no", "customer", "sku_code", "quantity"}) {
		return nil, errors.New("expected CSV header: external_order_no,customer,sku_code,quantity")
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
		number, customer, code := strings.TrimSpace(row[0]), strings.TrimSpace(row[1]), strings.TrimSpace(row[2])
		quantity, err := strconv.ParseInt(strings.TrimSpace(row[3]), 10, 64)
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

		existing := slices.IndexFunc(order.Items, func(item store.ImportItem) bool { return item.Code == code })
		if existing >= 0 {
			order.Items[existing].Quantity += quantity
			if order.Items[existing].Quantity > 1000000 {
				return nil, fmt.Errorf("CSV line %d: total quantity for SKU %q exceeds 1000000", line, code)
			}
			continue
		}
		if len(order.Items) == 50 {
			return nil, fmt.Errorf("CSV line %d: an order may contain at most 50 SKUs", line)
		}
		order.Items = append(order.Items, store.ImportItem{Code: code, Quantity: quantity})
	}
	if len(orders) == 0 {
		return nil, errors.New("CSV must contain at least one order")
	}
	return orders, nil
}

func validText(value string, maximum int) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= maximum
}
