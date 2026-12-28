package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

func pathID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id must be a positive integer"})
		return 0, false
	}
	return id, true
}

func cursor(c *gin.Context, key string) (int64, bool) {
	value, err := strconv.ParseInt(c.DefaultQuery(key, "0"), 10, 64)
	if err != nil || value < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": key + " must be a non-negative integer"})
		return 0, false
	}
	return value, true
}

func (h handler) createProduct(c *gin.Context) {
	var input struct {
		Name string `json:"name" binding:"required,max=120"`
	}
	if !bind(c, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "product name required"})
		return
	}
	product, err := h.store.CreateProduct(c.Request.Context(), actor(c).TenantID, name)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, product)
}

func (h handler) listProducts(c *gin.Context) {
	after, ok := cursor(c, "after_id")
	if !ok {
		return
	}
	products, err := h.store.ListProducts(c.Request.Context(), actor(c).TenantID, after)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, products)
}

func (h handler) createCatalogItem(c *gin.Context) {
	var input struct {
		Name         string `json:"name" binding:"max=120"`
		ProductID    int64  `json:"product_id" binding:"gte=0"`
		Code         string `json:"code" binding:"required,max=80"`
		PriceCents   *int64 `json:"price_cents" binding:"required,gte=0,lte=1000000000"`
		SafetyStock  *int64 `json:"safety_stock" binding:"required,gte=0,lte=1000000"`
		InitialStock *int64 `json:"initial_stock" binding:"required,gte=0,lte=1000000"`
	}
	if !bind(c, &input) {
		return
	}
	name, code := strings.TrimSpace(input.Name), strings.TrimSpace(input.Code)
	hasName, hasProduct := name != "", input.ProductID > 0
	if hasName == hasProduct {
		c.JSON(http.StatusBadRequest, gin.H{"error": "provide a new product name or select an existing product"})
		return
	}
	if code == "" || strings.ContainsRune(code, 0) || strings.ContainsRune(name, 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "product code and name must contain valid text"})
		return
	}
	sku, err := h.store.CreateCatalogItem(c.Request.Context(), actor(c).TenantID, name, store.SKU{
		ProductID: input.ProductID, Code: code, PriceCents: *input.PriceCents,
		SafetyStock: *input.SafetyStock, Stock: *input.InitialStock,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, sku)
}

func (h handler) listCatalog(c *gin.Context) {
	after, ok := cursor(c, "after_id")
	if !ok {
		return
	}
	search, status := strings.TrimSpace(c.Query("q")), c.Query("status")
	if utf8.RuneCountInString(search) > 120 || strings.ContainsRune(search, 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid catalog search"})
		return
	}
	if status != "" && status != "active" && status != "inactive" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid catalog status"})
		return
	}
	page, err := h.store.ListCatalog(c.Request.Context(), actor(c).TenantID, after, search, status)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}

func (h handler) editCatalogItem(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var input struct {
		Name        string `json:"name" binding:"required,max=120"`
		Code        string `json:"code" binding:"required,max=80"`
		PriceCents  *int64 `json:"price_cents" binding:"required,gte=0,lte=1000000000"`
		SafetyStock *int64 `json:"safety_stock" binding:"required,gte=0,lte=1000000"`
	}
	if !bind(c, &input) {
		return
	}
	name, code := strings.TrimSpace(input.Name), strings.TrimSpace(input.Code)
	if name == "" || code == "" || strings.ContainsRune(name, 0) || strings.ContainsRune(code, 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "product code and name must contain valid text"})
		return
	}
	err := h.store.EditCatalogItem(c.Request.Context(), actor(c).TenantID, id, store.CatalogEdit{
		Name: name, Code: code, PriceCents: *input.PriceCents, SafetyStock: *input.SafetyStock,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h handler) setCatalogItemStatus(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var input struct {
		Enabled *bool `json:"enabled" binding:"required"`
	}
	if !bind(c, &input) {
		return
	}
	if err := h.store.SetCatalogItemEnabled(c.Request.Context(), actor(c).TenantID, id, *input.Enabled); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h handler) deleteCatalogItem(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.store.DeleteCatalogItem(c.Request.Context(), actor(c).TenantID, id); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h handler) createSKU(c *gin.Context) {
	var input struct {
		ProductID   int64  `json:"product_id" binding:"required,gt=0"`
		Code        string `json:"code" binding:"required,max=80"`
		PriceCents  *int64 `json:"price_cents" binding:"required,gte=0,lte=1000000000"`
		SafetyStock *int64 `json:"safety_stock" binding:"required,gte=0,lte=1000000"`
	}
	if !bind(c, &input) {
		return
	}
	if strings.TrimSpace(input.Code) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "SKU code required"})
		return
	}
	sku, err := h.store.CreateSKU(c.Request.Context(), actor(c).TenantID, store.SKU{
		ProductID: input.ProductID, Code: strings.TrimSpace(input.Code),
		PriceCents: *input.PriceCents, SafetyStock: *input.SafetyStock,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, sku)
}

func (h handler) updateSKU(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var input struct {
		PriceCents  *int64 `json:"price_cents" binding:"required,gte=0,lte=1000000000"`
		SafetyStock *int64 `json:"safety_stock" binding:"required,gte=0,lte=1000000"`
	}
	if !bind(c, &input) {
		return
	}
	sku, err := h.store.UpdateSKU(c.Request.Context(), actor(c).TenantID, id, *input.PriceCents, *input.SafetyStock)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, sku)
}

func (h handler) listSKUs(c *gin.Context) {
	after, ok := cursor(c, "after_id")
	if !ok {
		return
	}
	lowOnly, err := strconv.ParseBool(c.DefaultQuery("low_stock", "false"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "low_stock must be a boolean"})
		return
	}
	skus, err := h.store.ListSKUs(c.Request.Context(), actor(c).TenantID, after, lowOnly)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, skus)
}

func (h handler) adjustStock(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var input struct {
		Delta  int64  `json:"delta" binding:"required,gte=-1000000,lte=1000000"`
		Reason string `json:"reason" binding:"required,max=120"`
	}
	if !bind(c, &input) {
		return
	}
	reason := strings.TrimSpace(input.Reason)
	if reason == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "adjustment reason required"})
		return
	}
	stock, err := h.store.AdjustStock(c.Request.Context(), actor(c).TenantID, id, input.Delta, "manual: "+reason)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"stock": stock})
}

func (h handler) listMovements(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	result, err := h.store.ListMovements(c.Request.Context(), actor(c).TenantID, id, before)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
