package handler

import (
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

func portalReply(c *gin.Context, v any, e error) {
	c.Header("Cache-Control", "private, no-store")
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, v)
}
func (h *ClientBridgeHandler) OperatorOnly(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		c.Abort()
		return
	}
	yes, e := h.store.IsConsoleOperator(c.Request.Context(), user)
	if e != nil {
		bridgeFailure(c, e)
		c.Abort()
		return
	}
	if !yes {
		portalReply(c, nil, &clientbridge.Fault{Status: 403, Reason: "forbidden"})
		c.Abort()
		return
	}
	c.Next()
}
func (h *ClientBridgeHandler) PortalCapabilities(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	yes, e := h.store.IsConsoleOperator(c.Request.Context(), user)
	portalReply(c, gin.H{"manage_console": yes}, e)
}
func supportActor(c *gin.Context) clientbridge.SupportActor {
	u, _ := middleware.GetAuthSubjectFromContext(c)
	return clientbridge.SupportActor{User: u.UserID, Visitor: c.GetHeader("OneBridge-Visitor")}
}
func (h *ClientBridgeHandler) SupportMessages(c *gin.Context) {
	after, e := strconv.ParseInt(c.DefaultQuery("after", "0"), 10, 64)
	if e != nil {
		bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_cursor"})
		return
	}
	page, e := h.store.Conversation(c.Request.Context(), supportActor(c), c.Param("session"), after)
	portalReply(c, page, e)
}
func (h *ClientBridgeHandler) SupportSend(c *gin.Context) {
	var in clientbridge.SupportInput
	if !decodeBridge(c, &in, false) {
		return
	}
	result, e := h.store.SupportSend(c.Request.Context(), supportActor(c), c.Param("session"), in)
	portalReply(c, result, e)
}
func (h *ClientBridgeHandler) SupportInbox(c *gin.Context) {
	offset, e := strconv.Atoi(c.DefaultQuery("offset", "0"))
	if e != nil {
		bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_cursor"})
		return
	}
	items, e := h.store.SupportInbox(c.Request.Context(), offset)
	portalReply(c, gin.H{"items": items}, e)
}
func (h *ClientBridgeHandler) SupportRead(c *gin.Context) {
	var in struct {
		Through int64 `json:"through_id"`
	}
	if decodeBridge(c, &in, false) {
		portalReply(c, gin.H{}, h.store.SupportMark(c.Request.Context(), c.Param("session"), in.Through, false))
	}
}
func (h *ClientBridgeHandler) SupportClose(c *gin.Context) {
	portalReply(c, gin.H{}, h.store.SupportMark(c.Request.Context(), c.Param("session"), 0, true))
}
func (h *ClientBridgeHandler) Catalog(c *gin.Context) {
	if c.Query("view") == "website" {
		page, e := h.store.WebsiteCatalog(c.Request.Context())
		portalReply(c, page, e)
		return
	}
	page, e := h.store.PublicCatalog(c.Request.Context())
	portalReply(c, page, e)
}
func (h *ClientBridgeHandler) CatalogDraft(c *gin.Context) {
	page, e := h.store.AdminCatalog(c.Request.Context())
	portalReply(c, page, e)
}
func (h *ClientBridgeHandler) CatalogPublish(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var in clientbridge.PricePublication
	if !decodePricePublication(c, &in) {
		return
	}
	v, e := h.store.PublishCatalog(c.Request.Context(), user, in)
	portalReply(c, gin.H{"pricing_version": v}, e)
}

func (h *ClientBridgeHandler) ReferencePrices(c *gin.Context) {
	edition, err := h.store.ReferenceEdition(c.Request.Context())
	portalReply(c, edition, err)
}

func (h *ClientBridgeHandler) ReferencePublish(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var in clientbridge.ReferencePublication
	if !decodePricePublication(c, &in) {
		return
	}
	version, err := h.store.PublishReferencePrices(c.Request.Context(), user, in)
	portalReply(c, gin.H{"reference_version": version}, err)
}

func decodePricePublication(c *gin.Context, out any) bool {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_publication"})
		return false
	}
	return true
}

//go:embed portal_operator.html
var operatorMarkup string

func (h *ClientBridgeHandler) OperatorView(c *gin.Context) {
	portalReply(c, gin.H{"template": operatorMarkup}, nil)
}
