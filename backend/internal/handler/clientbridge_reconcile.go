package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (h *ClientBridgeHandler) AdminRefund(c *gin.Context) {
	op := c.GetHeader("Idempotency-Key")
	if _, e := uuid.Parse(op); e != nil {
		bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_idempotency_key"})
		return
	}
	var input struct {
		Fen string `json:"amount_cny_fen"`
	}
	if !decodeBridge(c, &input, false) {
		return
	}
	fen, e := strconv.ParseInt(input.Fen, 10, 64)
	if e != nil || fen <= 0 || strconv.FormatInt(fen, 10) != input.Fen {
		bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_refund"})
		return
	}
	order := c.Param("order_id")
	sum := sha256.Sum256([]byte(op))
	id := order + "-refund-" + hex.EncodeToString(sum[:12])
	if e := h.store.ReserveRefund(c.Request.Context(), order, id, fen); e != nil {
		bridgeFailure(c, e)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"code": 0, "message": "accepted", "data": gin.H{"refund_id": id}})
}
func (h *ClientBridgeHandler) AdminSummary(c *gin.Context) {
	user, e := strconv.ParseInt(c.Param("user_id"), 10, 64)
	if e != nil || user <= 0 {
		c.Status(400)
		return
	}
	s, e := h.store.Summary(c.Request.Context(), user)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	response.Success(c, s)
}
func (h *ClientBridgeHandler) PublicPrices(c *gin.Context) {
	routes, e := h.store.Routes(c.Request.Context(), 0)
	if e == nil {
		routes, e = h.offered(c.Request.Context(), 0, routes)
	}
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, gin.H{"credit_currency": "CNY", "credit_scale": 8, "routes": routes})
}
func (h *ClientBridgeHandler) reconcileChannel(ctx context.Context) error {
	order, e := h.store.NextOrderQuery(ctx)
	if e != nil {
		return e
	}
	var first error
	if order.Order != "" {
		first = h.queryEvidence(ctx, order)
	}
	refund, e := h.store.NextRefund(ctx)
	if e != nil {
		return errors.Join(first, e)
	}
	if refund.Order != "" {
		e = h.queryEvidence(ctx, refund)
	}
	return errors.Join(first, e)
}
func (h *ClientBridgeHandler) queryEvidence(ctx context.Context, w clientbridge.ChannelWork) error {
	ch, e := h.store.ChannelForOrder(ctx, w.Order)
	if e != nil {
		return e
	}
	prov, e := h.payments.OneBridgeProvider(ctx, ch.Instance, ch.Method, false)
	if e != nil {
		return e
	}
	return h.channelEvidence(ctx, prov, ch, w)
}

// channelEvidence asks the channel about one order or refund and records what
// it proves. A refund keeps its hold until the channel gives a final answer:
// proof of payment settles it, and the channel's word that the request is over
// frees it. A refund the channel reports as paid is settled even after the
// channel has refused the request.
func (h *ClientBridgeHandler) channelEvidence(ctx context.Context, prov payment.Provider, ch clientbridge.PaymentChannel, w clientbridge.ChannelWork) error {
	amount := fmt.Sprintf("%d.%02d", w.Fen/100, w.Fen%100)
	var proof *payment.NativeQRReceipt
	trade := w.Trade
	id := ""
	kind := "payment.succeeded"
	if w.Refund == "" {
		result, e := prov.QueryOrder(ctx, w.Order)
		if e != nil {
			return e
		}
		if result == nil || result.Status != payment.ProviderStatusPaid {
			return nil
		}
		proof = result.NativeReceipt
		trade = result.TradeNo
		id = "pay/" + trade
	} else {
		over := false
		if !w.Accepted {
			res, e := prov.Refund(ctx, payment.RefundRequest{ExternalRefundID: w.Refund, TradeNo: trade, OrderID: w.Order, Amount: amount, Reason: "OneBridge order refund"})
			switch {
			case e != nil && res != nil && res.Closed && res.RefundID == w.Refund:
				over = true
			case e != nil:
				return e
			case res == nil || res.RefundID == "":
				return errors.New("missing refund acceptance")
			default:
				if e = h.store.RefundAccepted(ctx, w.Refund); e != nil {
					return e
				}
			}
		}
		q, ok := prov.(payment.RefundQueryProvider)
		if !ok {
			return errors.New("refund query unavailable")
		}
		result, e := q.QueryRefund(ctx, payment.RefundQueryRequest{TradeNo: trade, OrderID: w.Order, RefundID: w.Refund, Amount: amount})
		if e != nil {
			return e
		}
		if result == nil {
			return nil
		}
		if result.Status != payment.ProviderStatusSuccess {
			if result.RefundID != w.Refund || (!over && !result.Closed) {
				return nil
			}
			if e = h.store.ReleaseFailedRefund(ctx, w.Order, w.Refund); e != nil {
				return e
			}
			slog.Warn("OneBridge refund closed by the channel")
			return nil
		}
		if result.RefundID != w.Refund || result.OriginalTrade != trade {
			return errors.New("refund identity mismatch")
		}
		proof = result.NativeReceipt
		kind = "refund.succeeded"
		id = "refund/" + w.Refund
	}
	if proof == nil || proof.OrderID != w.Order || proof.Merchant != ch.Merchant || proof.Currency != "CNY" || proof.AmountFen != w.Fen || strings.TrimSpace(trade) == "" {
		return errors.New("incomplete channel evidence")
	}
	at, e := time.Parse(time.RFC3339, proof.PaidAt)
	if e != nil {
		return errors.New("invalid channel payment time")
	}
	return h.store.ReceivePayment(ctx, clientbridge.PaymentEvent{Schema: 1, Issuer: ch.Issuer, ID: id, Kind: kind, Merchant: ch.Merchant, OrderID: w.Order, Trade: trade, Fen: w.Fen, Currency: "CNY", Occurred: at, RefundID: w.Refund})
}
