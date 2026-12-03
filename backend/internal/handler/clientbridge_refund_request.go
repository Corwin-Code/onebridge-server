package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"strconv"
)

func (h *ClientBridgeHandler) RequestRefund(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var body struct {
		Fen string `json:"amount_cny_fen"`
	}
	if !decodeBridge(c, &body, false) {
		return
	}
	fen, e := strconv.ParseInt(body.Fen, 10, 64)
	if e != nil || fen <= 0 || strconv.FormatInt(fen, 10) != body.Fen {
		bridgeFailure(c, &clientbridge.Fault{Status: 422, Reason: "invalid_refund"})
		return
	}
	v, e := h.store.RequestRefund(c.Request.Context(), user, c.Param("order_id"), c.GetHeader("Idempotency-Key"), fen)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, v)
}
func (h *ClientBridgeHandler) ListRefundRequests(c *gin.Context) {
	v, e := h.store.RefundRequests(c.Request.Context())
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, v)
}
func (h *ClientBridgeHandler) ReviewRefund(c *gin.Context) {
	var b struct {
		Decision string `json:"decision"`
	}
	if !decodeBridge(c, &b, false) {
		return
	}
	if b.Decision != "approve" && b.Decision != "decline" {
		c.Status(400)
		return
	}
	if e := h.store.ReviewRefund(c.Request.Context(), c.Param("ticket"), b.Decision == "approve"); e != nil {
		bridgeFailure(c, e)
		return
	}
	c.Status(204)
}
