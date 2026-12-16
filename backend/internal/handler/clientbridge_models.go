package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// ETag covers availability as well as price updates. A suspended account may
// change the representation without a new operator publication.
func (h *ClientBridgeHandler) PublicModels(c *gin.Context) {
	page, err := h.store.PublicCatalog(c.Request.Context())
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
