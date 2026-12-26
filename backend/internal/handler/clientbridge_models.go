package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// ETag covers availability as well as price updates. A suspended account may
// change the representation without a new operator publication, and so may a
// price the billing engine works out: a client that polls with If-None-Match
// sees either.
func (h *ClientBridgeHandler) PublicModels(c *gin.Context) {
	page, err := h.publicCatalog(c.Request.Context())
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	data := gin.H{"catalog_version": page.Version, "currency": "CNY", "per_tokens": 1000000, "items": page.Items}
	raw, err := json.Marshal(data)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	digest := sha256.Sum256(raw)
	tag := "\"" + hex.EncodeToString(digest[:]) + "\""
	c.Header("Cache-Control", "no-cache")
	c.Header("ETag", tag)
	for _, v := range strings.Split(c.GetHeader("If-None-Match"), ",") {
		v = strings.TrimSpace(v)
		if v == "*" || strings.TrimPrefix(v, "W/") == tag {
			c.Status(http.StatusNotModified)
			return
		}
	}
	response.Success(c, data)
}

// PublicModelEvents carries only version numbers. Fetch prices through
// PublicModels with If-None-Match. Subscribe before the initial SELECT to
// close the gap between the first read and a concurrent publication.
func (h *ClientBridgeHandler) PublicModelEvents(c *gin.Context) {
	ctx := c.Request.Context()
	_, changed := h.store.WatchCatalog()
	v, err := h.store.CatalogVersion(ctx)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache, no-transform")
	c.Header("X-Accel-Buffering", "no")
	ping := time.NewTicker(45 * time.Second)
	defer ping.Stop()
	send := func(s string) bool {
		if _, err := c.Writer.WriteString(s + "\n\n"); err != nil {
			return false
		}
		c.Writer.Flush()
		return true
	}
	if !send("data: " + strconv.FormatInt(v, 10)) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			if !send(": keepalive") {
				return
			}
		case <-changed:
			var latest int64
			latest, changed = h.store.WatchCatalog()
			if latest > v {
				v = latest
				if !send("data: " + strconv.FormatInt(v, 10)) {
					return
				}
			}
		}
	}
}

// The caller mounts this group behind JWT, AdminOnly and OperatorOnly.
func (h *ClientBridgeHandler) RegisterModelAdmin(operator *gin.RouterGroup, audit gin.HandlerFunc) {
	models := operator.Group("/models")
	models.GET("", func(c *gin.Context) { list, e := h.store.Models(c.Request.Context()); portalReply(c, list, e) })
	models.GET("/:id", func(c *gin.Context) {
		m, e := h.store.Model(c.Request.Context(), c.Param("id"))
		portalReply(c, m, e)
	})
	operator.GET("/model-route-options", func(c *gin.Context) { rows, e := h.store.RouteOptions(c.Request.Context()); portalReply(c, rows, e) })
	edit := func(action string) gin.HandlerFunc {
		return func(c *gin.Context) {
			user, ok := bridgeUser(c)
			if !ok {
				return
			}
			var in clientbridge.ModelEdit
			if action == "delete" || action == "unpublish" {
				v, e := strconv.ParseInt(c.Query("expected_version"), 10, 64)
				if e != nil || v < 0 {
					bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_version"})
					return
				}
				in.Expected = v
			} else if !decodePricePublication(c, &in) {
				return
			}
			v, e := h.store.EditModel(c.Request.Context(), user, action, c.Param("id"), in)
			portalReply(c, gin.H{"catalog_version": v}, e)
		}
	}
	models.POST("", audit, edit("create"))
	models.PUT("/:id", audit, edit("edit"))
	models.PUT("/:id/routes", audit, edit("routes"))
	models.DELETE("/:id", audit, edit("delete"))
	models.POST("/:id/unpublish", audit, edit("unpublish"))
	models.POST("/workbuddy", audit, func(c *gin.Context) {
		user, ok := bridgeUser(c)
		if !ok {
			return
		}
		in := clientbridge.WorkBuddyPublication{Expected: -1}
		if !decodePricePublication(c, &in) {
			return
		}
		v, err := h.store.PublishWorkBuddy(c.Request.Context(), user, in)
		portalReply(c, gin.H{"catalog_version": v}, err)
	})
	models.POST("/publish", audit, func(c *gin.Context) {
		user, ok := bridgeUser(c)
		if !ok {
			return
		}
		var in clientbridge.ModelPublish
		if !decodePricePublication(c, &in) {
			return
		}
		v, e := h.store.PublishModels(c.Request.Context(), user, in)
		portalReply(c, gin.H{"catalog_version": v}, e)
	})
}
