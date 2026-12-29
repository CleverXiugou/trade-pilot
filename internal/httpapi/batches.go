package httpapi

import (
	"net/http"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

func (h handler) adjustStockBatch(c *gin.Context) {
	key, ok := idempotencyKey(c)
	if !ok {
		return
	}
	var input store.StockAdjustmentBatch
	if !bind(c, &input) {
		return
	}
	results, err := h.store.AdjustStockBatch(c.Request.Context(), actor(c).TenantID, key, input)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": results})
}

func (h handler) queueShipmentNotifications(c *gin.Context) {
	var input store.NotificationBatchInput
	if !bind(c, &input) {
		return
	}
	results, err := h.store.QueueShipmentNotifications(c.Request.Context(), actor(c).TenantID, input)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"items": results})
}
