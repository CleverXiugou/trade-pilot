package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/CleverXiugou/trade-pilot/internal/operations"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

func (h handler) uploadImport(c *gin.Context) {
	source := strings.TrimSpace(c.Query("source"))
	if source == "" || !utf8.ValidString(source) || strings.ContainsRune(source, 0) || utf8.RuneCountInString(source) > 80 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source must contain 1 to 80 characters"})
		return
	}
	body := http.MaxBytesReader(c.Writer, c.Request.Body, operations.MaxCSVBytes)
	orders, err := operations.ReadOrdersCSV(body)
	if err != nil {
		var size *http.MaxBytesError
		if errors.As(err, &size) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "CSV exceeds 1 MiB"})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return
	}
	batch, err := h.store.QueueImport(c.Request.Context(), actor(c).TenantID, source, orders)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, batch)
}

func (h handler) listImports(c *gin.Context) {
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	batches, err := h.store.ListImports(c.Request.Context(), actor(c).TenantID, before)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, batches)
}

func (h handler) getImport(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	batch, err := h.store.GetImport(c.Request.Context(), actor(c).TenantID, id)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, batch)
}

func (h handler) retryImport(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	count, err := h.store.RetryImport(c.Request.Context(), actor(c).TenantID, id)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"retried": count})
}

func (h handler) createPurchase(c *gin.Context) {
	var input store.PurchaseInput
	if !bind(c, &input) {
		return
	}
	purchase, err := h.store.CreatePurchase(c.Request.Context(), actor(c).TenantID, input)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, purchase)
}

func (h handler) listPurchases(c *gin.Context) {
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	purchases, err := h.store.ListPurchases(c.Request.Context(), actor(c).TenantID, before)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, purchases)
}

func (h handler) getPurchase(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	purchase, err := h.store.GetPurchase(c.Request.Context(), actor(c).TenantID, id)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, purchase)
}

func (h handler) receivePurchase(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	key, ok := idempotencyKey(c)
	if !ok {
		return
	}
	var input struct {
		Items []store.ItemInput `json:"items" binding:"required,min=1,max=50,dive"`
	}
	if !bind(c, &input) {
		return
	}
	purchase, err := h.store.ReceivePurchase(c.Request.Context(), actor(c).TenantID, id, key, input.Items)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, purchase)
}

func (h handler) listReminders(c *gin.Context) {
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	reminders, err := h.store.ListShipmentReminders(c.Request.Context(), actor(c).TenantID, before)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, reminders)
}
