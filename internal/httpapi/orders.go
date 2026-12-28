package httpapi

import (
	"net/http"
	"strings"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

func (h handler) createOrder(c *gin.Context) {
	key, ok := idempotencyKey(c)
	if !ok {
		return
	}
	var input store.OrderInput
	if !bind(c, &input) {
		return
	}
	order, created, err := h.store.CreateOrder(c.Request.Context(), actor(c).TenantID, key, input)
	if err != nil {
		writeError(c, err)
		return
	}
	if created {
		c.JSON(http.StatusCreated, order)
		return
	}
	c.JSON(http.StatusOK, order)
}

func idempotencyKey(c *gin.Context) (string, bool) {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Idempotency-Key must contain 1 to 128 bytes"})
		return "", false
	}
	return key, true
}

func (h handler) getOrder(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	order, err := h.store.GetOrder(c.Request.Context(), actor(c).TenantID, id)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, order)
}

func (h handler) listOrders(c *gin.Context) {
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	status := c.Query("status")
	if status != "" && status != store.Pending && status != store.Shipped && status != store.Cancelled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid order status"})
		return
	}
	orders, err := h.store.ListOrders(c.Request.Context(), actor(c).TenantID, before, status)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, orders)
}

func (h handler) transitionOrder(target string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := pathID(c)
		if !ok {
			return
		}
		order, err := h.store.TransitionOrder(c.Request.Context(), actor(c).TenantID, id, target)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, order)
	}
}
