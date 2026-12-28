package httpapi

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func (h handler) login(c *gin.Context) {
	var input struct {
		Email    string `json:"email" binding:"required,email,max=254"`
		Password string `json:"password" binding:"required,max=72"`
	}
	if !bind(c, &input) {
		return
	}
	if !h.allowLogin(c, input.Email) {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	token, user, err := h.store.Login(ctx, input.Email, input.Password)
	if err != nil {
		writeError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"token": token, "actor": user})
}

var loginLimit = redis.NewScript(`
    local function use(key)
        local count = redis.call("INCR", key)
        if count == 1 then redis.call("EXPIRE", key, 300) end
        return count
    end
    local ip = use(KEYS[1])
    if ip > 80 then return redis.call("TTL", KEYS[1]) end
    local account = use(KEYS[2])
    if account > 12 then return redis.call("TTL", KEYS[2]) end
    return 0
`)

func (h handler) allowLogin(c *gin.Context, email string) bool {
	if h.loginRedis == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
	defer cancel()

	ip := c.ClientIP()
	ipKey := fmt.Sprintf("tradepilot:login:ip:%x", sha256.Sum256([]byte(ip)))
	accountKey := fmt.Sprintf("tradepilot:login:account:%x", sha256.Sum256([]byte(ip+"\x00"+store.NormalizeEmail(email))))
	delay, err := loginLimit.Run(ctx, h.loginRedis, []string{ipKey, accountKey}).Int64()
	if err != nil {
		slog.Warn("login limiter unavailable", "error", err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "login temporarily unavailable"})
		return false
	}
	if delay > 0 {
		c.Header("Retry-After", fmt.Sprint(delay))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many login attempts"})
		return false
	}
	return true
}

func (h handler) logout(c *gin.Context) {
	if err := h.store.Logout(c.Request.Context(), c.GetString("sessionToken")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h handler) registerShop(c *gin.Context) {
	var input struct {
		ShopName string `json:"shop_name" binding:"required,max=100"`
		Email    string `json:"email" binding:"required,email,max=254"`
		Password string `json:"password" binding:"required"`
	}
	if !bind(c, &input) {
		return
	}
	name := strings.TrimSpace(input.ShopName)
	if name == "" || strings.ContainsRune(name, 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "shop name required"})
		return
	}
	if !h.allowLogin(c, input.Email) {
		return
	}
	owner, err := h.store.RegisterShop(c.Request.Context(), input.Email, input.Password, name)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, owner)
}

func (h handler) inviteEmployee(c *gin.Context) {
	var input struct {
		Email string `json:"email" binding:"required,email,max=254"`
		Name  string `json:"name" binding:"required,max=80"`
	}
	if !bind(c, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || strings.ContainsRune(name, 0) {
		writeError(c, store.ErrEmployeeName)
		return
	}
	invitation, token, err := h.store.InviteEmployee(c.Request.Context(), actor(c), input.Email, name)
	if err != nil {
		writeError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"invitation": invitation, "token": token})
}

func (h handler) previewInvitation(c *gin.Context) {
	var input struct {
		Token string `json:"token" binding:"required,len=64"`
	}
	if !bind(c, &input) {
		return
	}
	invitation, err := h.store.PreviewInvitation(c.Request.Context(), input.Token)
	if err != nil {
		writeError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, invitation)
}

func (h handler) acceptInvitation(c *gin.Context) {
	var input struct {
		Token    string `json:"token" binding:"required,len=64"`
		Password string `json:"password" binding:"required"`
		Name     string `json:"name" binding:"max=80"`
	}
	if !bind(c, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if strings.ContainsRune(name, 0) {
		writeError(c, store.ErrEmployeeName)
		return
	}
	account, err := h.store.AcceptInvitation(c.Request.Context(), input.Token, input.Password, name)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, account)
}

func (h handler) listShops(c *gin.Context) {
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	shops, err := h.store.ListShops(c.Request.Context(), before, strings.TrimSpace(c.Query("q")))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, shops)
}

func (h handler) shopStatus(c *gin.Context) {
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
	if err := h.store.SetShopEnabled(c.Request.Context(), actor(c), id, *input.Enabled); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h handler) accounts(c *gin.Context) {
	tenantID := actor(c).TenantID
	if actor(c).Role == store.PlatformAdmin {
		var ok bool
		tenantID, ok = cursor(c, "tenant_id")
		if !ok {
			return
		}
	}
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	accounts, err := h.store.ListAccounts(c.Request.Context(), tenantID, before, strings.TrimSpace(c.Query("q")))
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, accounts)
}

func (h handler) updateAccountStatus(c *gin.Context) {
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
	if err := h.store.SetAccountEnabled(c.Request.Context(), actor(c), id, *input.Enabled); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h handler) accountAudit(c *gin.Context) {
	before, ok := cursor(c, "before_id")
	if !ok {
		return
	}
	events, err := h.store.ListAccountAudit(c.Request.Context(), actor(c).TenantID, before)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, events)
}
