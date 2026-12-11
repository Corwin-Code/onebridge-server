package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

func (h *ClientBridgeHandler) TopupDenominations(c *gin.Context) {
	if _, ok := bridgeUser(c); !ok {
		return
	}
	values, err := h.store.TopupDenominations(c.Request.Context())
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	response.Success(c, values)
}

func (h *ClientBridgeHandler) BillingOrders(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	rows, e := h.store.BillingOrders(c.Request.Context(), u)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, rows)
}
func (h *ClientBridgeHandler) RequestInvoice(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	if e := h.store.RequestInvoice(c.Request.Context(), u, c.Param("order_id")); e != nil {
		bridgeFailure(c, e)
		return
	}
	c.Status(202)
}
func (h *ClientBridgeHandler) InvoiceDocument(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	pdf, e := h.store.InvoiceDocument(c.Request.Context(), u, c.Param("order_id"))
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	disposition := "inline"
	if c.Query("download") == "1" {
		disposition = "attachment"
	}
	c.Header("Content-Disposition", disposition+`; filename="OneBridge-invoice.pdf"`)
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(200, "application/pdf", pdf)
}
func (h *ClientBridgeHandler) ReferralBalance(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	r, e := h.store.ReferralBalance(c.Request.Context(), u)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, r)
}
func (h *ClientBridgeHandler) TransferReferral(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	units, e := h.store.TransferReferral(c.Request.Context(), u, c.GetHeader("Idempotency-Key"))
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, gin.H{"credited_units": units})
}

func (h *ClientBridgeHandler) BalanceAlert(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	value, err := h.store.BalanceAlert(c.Request.Context(), u)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	response.Success(c, value)
}
func (h *ClientBridgeHandler) SaveBalanceAlert(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	var input struct {
		Enabled      *bool `json:"enabled"`
		ThresholdFen int64 `json:"threshold_fen"`
	}
	if !decodeBridge(c, &input, false) {
		return
	}
	if input.Enabled == nil {
		response.BadRequest(c, "enabled is required")
		return
	}
	if err := h.store.SaveBalanceAlert(c.Request.Context(), u, *input.Enabled, input.ThresholdFen); err != nil {
		bridgeFailure(c, err)
		return
	}
	c.Status(204)
}
