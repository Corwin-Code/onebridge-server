package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"time"
)

func (h *ClientBridgeHandler) WalletStatus(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	managed, e := h.store.IsManaged(c.Request.Context(), user)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, gin.H{"managed": managed})
}
func (h *ClientBridgeHandler) ExportUsage(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	end := time.Now().UTC()
	start := end.Add(-30 * 24 * time.Hour)
	if raw := c.Query("from"); raw != "" {
		v, e := time.Parse(time.RFC3339, raw)
		if e != nil {
			c.Status(400)
			return
		}
		start = v
	}
	if raw := c.Query("to"); raw != "" {
		v, e := time.Parse(time.RFC3339, raw)
		if e != nil {
			c.Status(400)
			return
		}
		end = v
	}
	if !end.After(start) || end.Sub(start) > 32*24*time.Hour {
		c.Status(400)
		return
	}
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="onebridge-CNY.csv"`)
	if e := h.store.ExportUsage(c.Request.Context(), user, start, end, c.Writer); e != nil && !c.Writer.Written() {
		bridgeFailure(c, e)
	}
}
