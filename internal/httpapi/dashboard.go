package httpapi

import (
	"embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed dashboard/*
var dashboard embed.FS

func registerDashboard(router *gin.Engine) {
	page := serveDashboardFile("index.html", "text/html; charset=utf-8")
	router.GET("/", page)
	router.GET("/register", page)
	router.GET("/join", page)
	router.GET("/app", page)
	router.GET("/platform", page)
	router.GET("/assets/dashboard.css", serveDashboardFile("dashboard.css", "text/css; charset=utf-8"))
	router.GET("/assets/login-packing.webp", serveDashboardFile("login-packing.webp", "image/webp"))
	router.GET("/assets/dashboard.js", serveDashboardFile("dashboard.js", "text/javascript; charset=utf-8"))
	router.GET("/assets/account-views.js", serveDashboardFile("account-views.js", "text/javascript; charset=utf-8"))
	router.GET("/assets/table-view.js", serveDashboardFile("table-view.js", "text/javascript; charset=utf-8"))
	router.GET("/assets/orders-template.csv", serveDashboardFile("orders-template.csv", "text/csv; charset=utf-8"))
}

func serveDashboardFile(file, contentType string) gin.HandlerFunc {
	body, err := dashboard.ReadFile("dashboard/" + file)
	if err != nil {
		panic(err)
	}
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		c.Data(http.StatusOK, contentType, body)
	}
}

func (h handler) listShipmentNotifications(c *gin.Context) {
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	notifications, err := h.store.ListShipmentNotifications(c.Request.Context(), actor(c).TenantID, before)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, notifications)
}
