package httpapi

import (
	"net/http"
	"strings"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

func (h handler) getShopProfile(c *gin.Context) {
	profile, err := h.store.ShopProfile(c.Request.Context(), actor(c).TenantID)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, profile)
}

func (h handler) updateShopProfile(c *gin.Context) {
	var input struct {
		Name         string `json:"name" binding:"required,max=100"`
		ContactPhone string `json:"contact_phone" binding:"max=40"`
		Address      string `json:"address" binding:"max=240"`
	}
	if !bind(c, &input) {
		return
	}
	profile := store.ShopProfile{
		Name: strings.TrimSpace(input.Name), ContactPhone: strings.TrimSpace(input.ContactPhone),
		Address: strings.TrimSpace(input.Address),
	}
	if profile.Name == "" || strings.ContainsRune(profile.Name, 0) ||
		strings.ContainsRune(profile.ContactPhone, 0) || strings.ContainsRune(profile.Address, 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "shop profile contains invalid text"})
		return
	}
	profile, err := h.store.UpdateShopProfile(c.Request.Context(), actor(c), profile)
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, profile)
}

func (h handler) updateEmployeeName(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var input struct {
		Name string `json:"name" binding:"required,max=80"`
	}
	if !bind(c, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || strings.ContainsRune(name, 0) {
		writeError(c, store.ErrEmployeeName)
		return
	}
	if err := h.store.UpdateEmployeeName(c.Request.Context(), actor(c), id, name); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h handler) deleteEmployee(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.store.DeleteEmployee(c.Request.Context(), actor(c), id); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
