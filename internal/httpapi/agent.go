package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func (h handler) askAgent(c *gin.Context) {
	if h.agent == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "agent is not configured"})
		return
	}
	var input struct {
		Question string `json:"question" binding:"required,max=2000"`
	}
	if !bind(c, &input) {
		return
	}
	question := strings.TrimSpace(input.Question)
	if question == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "question required"})
		return
	}
	answer, err := h.agent.Ask(c.Request.Context(), actor(c).TenantID, question)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			writeError(c, err)
			return
		}
		slog.Warn("agent request failed", "error", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "agent could not produce an answer"})
		return
	}
	c.JSON(http.StatusOK, answer)
}
