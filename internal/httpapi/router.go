package httpapi

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/agent"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/redis/go-redis/v9"
)

//go:embed openapi.yaml
var openAPI []byte

//go:embed swagger.html
var swaggerHTML []byte

type handler struct {
	store      *store.Store
	agent      *agent.Agent
	loginRedis *redis.Client
}

func New(data *store.Store, assistant *agent.Agent, loginRedis *redis.Client) *gin.Engine {
	h := handler{store: data, agent: assistant, loginRedis: loginRedis}
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	router.Use(gin.Recovery(), func(c *gin.Context) {
		started := time.Now()
		c.Next()
		slog.Info("http request", "method", c.Request.Method, "route", c.FullPath(),
			"status", c.Writer.Status(), "duration", time.Since(started))
	})

	router.GET("/docs", func(c *gin.Context) { c.Data(http.StatusOK, "text/html; charset=utf-8", swaggerHTML) })
	registerDashboard(router)
	router.GET("/openapi.yaml", func(c *gin.Context) { c.Data(http.StatusOK, "application/yaml; charset=utf-8", openAPI) })
	router.GET("/healthz", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := data.DB().PingContext(ctx); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	v1 := router.Group("/api/v1")
	v1.POST("/auth/login", h.login)
	v1.POST("/auth/register", h.registerShop)
	v1.POST("/auth/invitations/preview", h.previewInvitation)
	v1.POST("/auth/invitations/accept", h.acceptInvitation)

	identity := v1.Group("", h.authenticate)
	identity.GET("/auth/me", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, actor(c))
	})
	identity.POST("/auth/logout", h.logout)

	platform := identity.Group("/platform", requirePlatform)
	platform.GET("/shops", h.listShops)
	platform.PATCH("/shops/:id", h.shopStatus)
	platform.GET("/accounts", h.accounts)
	platform.PATCH("/accounts/:id", h.updateAccountStatus)
	platform.GET("/audit", h.accountAudit)

	api := identity.Group("", requireShop)
	team := api.Group("/team", requireAdmin)
	team.GET("/accounts", h.accounts)
	team.PATCH("/accounts/:id", h.updateAccountStatus)
	team.PATCH("/accounts/:id/name", h.updateEmployeeName)
	team.DELETE("/accounts/:id", h.deleteEmployee)
	team.POST("/invitations", h.inviteEmployee)
	team.GET("/audit", h.accountAudit)
	api.GET("/shop/profile", requireAdmin, h.getShopProfile)
	api.PUT("/shop/profile", requireAdmin, h.updateShopProfile)
	api.GET("/products", h.listProducts)
	api.POST("/products", requireAdmin, h.createProduct)
	api.GET("/catalog/items", h.listCatalog)
	api.POST("/catalog/items", requireAdmin, h.createCatalogItem)
	api.PUT("/catalog/items/:id", requireAdmin, h.editCatalogItem)
	api.PATCH("/catalog/items/:id/status", requireAdmin, h.setCatalogItemStatus)
	api.DELETE("/catalog/items/:id", requireAdmin, h.deleteCatalogItem)
	api.GET("/skus", h.listSKUs)
	api.POST("/skus", requireAdmin, h.createSKU)
	api.PUT("/skus/:id", requireAdmin, h.updateSKU)
	api.POST("/skus/:id/adjustments", requireAdmin, h.adjustStock)
	api.POST("/skus/batch-adjustments", requireAdmin, h.adjustStockBatch)
	api.GET("/skus/:id/movements", h.listMovements)
	api.GET("/orders", h.listOrders)
	api.POST("/orders", h.createOrder)
	api.GET("/orders/:id", h.getOrder)
	api.POST("/orders/:id/ship", h.transitionOrder(store.Shipped))
	api.POST("/orders/:id/cancel", h.transitionOrder(store.Cancelled))
	api.GET("/notifications", h.listShipmentNotifications)
	api.POST("/notifications/batch", h.queueShipmentNotifications)
	api.GET("/reminders", h.listReminders)
	api.POST("/imports", h.uploadImport)
	api.GET("/imports", h.listImports)
	api.GET("/imports/:id", h.getImport)
	api.POST("/imports/:id/retry", h.retryImport)
	api.GET("/purchases", requireAdmin, h.listPurchases)
	api.POST("/purchases", requireAdmin, h.createPurchase)
	api.GET("/purchases/:id", requireAdmin, h.getPurchase)
	api.POST("/purchases/:id/receive", requireAdmin, h.receivePurchase)
	api.POST("/agent/ask", h.askAgent)
	return router
}

func (h handler) authenticate(c *gin.Context) {
	scheme, token, ok := strings.Cut(c.GetHeader("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		writeError(c, store.ErrUnauthorized)
		c.Abort()
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	user, err := h.store.Authenticate(ctx, token)
	cancel()
	if err != nil {
		writeError(c, err)
		c.Abort()
		return
	}
	c.Set("actor", user)
	c.Set("sessionToken", token)
}

func actor(c *gin.Context) store.Actor {
	return c.MustGet("actor").(store.Actor)
}

func requireAdmin(c *gin.Context) {
	if actor(c).Role != store.TenantAdmin {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "administrator role required"})
	}
}

func requireShop(c *gin.Context) {
	if actor(c).TenantID == 0 {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "shop account required"})
	}
}

func requirePlatform(c *gin.Context) {
	if actor(c).Role != store.PlatformAdmin {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "platform administrator role required"})
	}
}

func bind(c *gin.Context, input any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(input)
	if err == nil {
		switch trailing := decoder.Decode(new(any)); {
		case trailing == io.EOF:
			err = binding.Validator.ValidateStruct(input)
		case trailing == nil:
			err = errors.New("multiple JSON values")
		default:
			err = trailing
		}
	}
	if err != nil {
		var sizeError *http.MaxBytesError
		if errors.As(err, &sizeError) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body exceeds 64 KiB"})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		}
		return false
	}
	return true
}

func writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, store.ErrUnauthorized):
		c.Header("WWW-Authenticate", "Bearer")
		c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrInvitationInvalid):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, store.ErrInvalidOrder), errors.Is(err, store.ErrInvalidPurchase), errors.Is(err, store.ErrPasswordLength),
		errors.Is(err, store.ErrEmployeeName), errors.Is(err, store.ErrInvalidStockBatch), errors.Is(err, store.ErrInvalidNotificationBatch):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrInsufficientStock),
		errors.Is(err, store.ErrInactiveSKU), errors.Is(err, store.ErrCatalogInUse),
		errors.Is(err, store.ErrInvalidStatus), errors.Is(err, store.ErrIdempotencyConflict),
		errors.Is(err, store.ErrReceiptExceedsPurchase), errors.Is(err, store.ErrLastShopAdmin), errors.Is(err, store.ErrShopDisabled),
		errors.Is(err, store.ErrEmployeeActive):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, context.DeadlineExceeded):
		c.JSON(http.StatusGatewayTimeout, gin.H{"error": "request timed out"})
	default:
		slog.Error("request failed", "route", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
	}
}
