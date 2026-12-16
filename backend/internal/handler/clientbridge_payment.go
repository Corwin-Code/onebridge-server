package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (h *ClientBridgeHandler) Trial(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var req struct {
		Campaign string `json:"campaign_id"`
	}
	if !decodeBridge(c, &req, false) {
		return
	}
	v, e := h.store.GrantTrial(c.Request.Context(), user, req.Campaign, c.GetHeader("Idempotency-Key"))
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, v)
}
func (h *ClientBridgeHandler) Topup(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var req struct {
		Product     string `json:"product_id"`
		Method      string `json:"method"`
		Coupon      string `json:"coupon_code,omitempty"`
		ExpectedFen int64  `json:"expected_fen,omitempty"`
	}
	if !decodeBridge(c, &req, false) {
		return
	}
	ctx := c.Request.Context()
	intent, e := h.store.CreateCouponOrder(ctx, user, c.GetHeader("Idempotency-Key"), req.Product, req.Method, req.Coupon, req.ExpectedFen)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	pending := func(status int, reason string) {
		c.JSON(status, gin.H{"code": status, "reason": reason, "message": strings.ReplaceAll(reason, "_", " "), "metadata": gin.H{"order_id": intent.Order.ID}})
	}
	if intent.Order.State != "waiting_confirmation" {
		pending(409, "order_not_payable")
		return
	}
	if intent.QR != nil {
		response.Success(c, clientbridge.QrOrder{Order: intent.Order, QR: intent.QR, Expires: &intent.Order.Expires})
		return
	}
	acquired, e := h.store.ClaimQR(ctx, intent.Order.ID)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	if !acquired {
		pending(503, "qr_pending")
		return
	}
	prov, e := h.payments.OneBridgeProvider(ctx, intent.Channel.Instance, req.Method, true)
	if e != nil {
		pending(503, "channel_unavailable")
		return
	}
	fen, e := strconv.ParseInt(intent.Order.Fen, 10, 64)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	payType := "alipay"
	if req.Method == "wechat_native" {
		payType = "wxpay"
	}
	result, e := prov.CreatePayment(ctx, payment.CreatePaymentRequest{OrderID: intent.Order.ID, Amount: fmt.Sprintf("%d.%02d", fen/100, fen%100),
		PaymentType: payType, Subject: "OneBridge prepaid API service credits", NotifyURL: fmt.Sprintf("%s/api/v1/onebridge/payments/notify/%s/%d", h.origin, req.Method, intent.Channel.Instance),
		ClientIP: c.ClientIP(), IsMobile: req.Method == "alipay_qr", AlipayMobilePrecreate: req.Method == "alipay_qr"})
	if e != nil || result == nil || result.QRCode == "" {
		pending(503, "channel_unavailable")
		return
	}
	out, e := h.store.SaveQR(ctx, user, intent.Order.ID, result.QRCode)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	if out.QR == nil {
		pending(409, "order_not_payable")
		return
	}
	if intent.Created {
		response.Created(c, out)
	} else {
		response.Success(c, out)
	}
}
func (h *ClientBridgeHandler) GetTopup(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	o, e := h.store.Order(c.Request.Context(), user, c.Param("order_id"))
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, o)
}
func exactFen(amount string) (int64, bool) {
	if len(amount) == 0 || len(amount) > 24 || strings.ContainsAny(amount, "eE+-") {
		return 0, false
	}
	d, e := decimal.NewFromString(amount)
	if e != nil {
		return 0, false
	}
	minor := d.Shift(2)
	if !minor.IsInteger() || !minor.IsPositive() || !minor.BigInt().IsInt64() {
		return 0, false
	}
	return minor.IntPart(), true
}
func (h *ClientBridgeHandler) PaymentNotify(c *gin.Context) {
	method := c.Param("method")
	instance, e := strconv.ParseInt(c.Param("instance"), 10, 64)
	if e != nil || instance <= 0 {
		c.Status(404)
		return
	}
	ctx := c.Request.Context()
	known, e := h.store.KnownChannel(ctx, method, instance)
	if e != nil {
		c.Status(503)
		return
	}
	if !known {
		c.Status(404)
		return
	}
	raw, e := readBounded(c.Request.Body, 1<<20)
	if e != nil {
		c.Status(400)
		return
	}
	headers := map[string]string{}
	for k, values := range c.Request.Header {
		if len(values) == 1 {
			headers[k] = values[0]
		}
	}
	prov, e := h.payments.OneBridgeProvider(ctx, instance, method, false)
	if e != nil {
		c.Status(503)
		return
	}
	n, e := prov.VerifyNotification(ctx, string(raw), headers)
	if e != nil || n == nil || n.Status != payment.NotificationStatusSuccess {
		c.Status(400)
		return
	}
	ch, e := h.store.ChannelForOrder(ctx, n.OrderID)
	if e != nil || ch.Method != method || ch.Instance != instance {
		c.Status(409)
		return
	}
	ev := clientbridge.PaymentEvent{Schema: 1, Issuer: ch.Issuer, ID: "pay/" + n.TradeNo, Kind: "payment.succeeded", Trade: n.TradeNo, OrderID: n.OrderID}
	switch method {
	case "alipay_qr":
		form, e := url.ParseQuery(string(raw))
		if e != nil {
			c.Status(400)
			return
		}
		for _, k := range []string{"seller_id", "total_amount", "gmt_payment", "trade_no", "out_trade_no", "app_id"} {
			if len(form[k]) != 1 {
				c.Status(400)
				return
			}
		}
		for _, k := range []string{"trans_currency", "receipt_currency"} {
			if form.Get(k) != "" && form.Get(k) != "CNY" {
				c.Status(409)
				return
			}
		}
		identity, ok := prov.(payment.MerchantIdentityProvider)
		if !ok || form.Get("app_id") == "" || identity.MerchantIdentityMetadata()["app_id"] != form.Get("app_id") {
			c.Status(409)
			return
		}
		ev.Merchant = form.Get("seller_id")
		ev.Currency = "CNY"
		var valid bool
		ev.Fen, valid = exactFen(form.Get("total_amount"))
		if !valid {
			c.Status(409)
			return
		}
		ev.Occurred, e = time.ParseInLocation("2006-01-02 15:04:05", form.Get("gmt_payment"), time.FixedZone("CST", 8*3600))
		if e != nil {
			c.Status(400)
			return
		}
	case "wechat_native":
		r := n.NativeReceipt
		if r == nil {
			c.Status(400)
			return
		}
		ev.Merchant = r.Merchant
		ev.Fen = r.AmountFen
		ev.Currency = r.Currency
		ev.Occurred, e = time.Parse(time.RFC3339, r.PaidAt)
		if e != nil {
			c.Status(400)
			return
		}
	default:
		c.Status(404)
		return
	}
	if ev.Merchant != ch.Merchant {
		c.Status(409)
		return
	}
	if e = h.store.ReceivePayment(ctx, ev); e != nil {
		bridgeFailure(c, e)
		return
	}
	if method == "alipay_qr" {
		c.String(200, "success")
	} else {
		c.Status(204)
	}
}

func relayKeys(cfg config.OneBridgeConfig) (map[string]clientbridge.RelayKey, error) {
	result := map[string]clientbridge.RelayKey{}
	if !cfg.RelayEnabled {
		return result, nil
	}
	for _, item := range cfg.RelayKeys {
		secret, e := base64.StdEncoding.DecodeString(item.Secret)
		if e != nil || len(secret) < 32 || item.ID == "" || item.Issuer == "" || item.Merchant == "" {
			return nil, errors.New("invalid OneBridge relay configuration")
		}
		if _, ok := result[item.ID]; ok {
			return nil, errors.New("duplicate OneBridge relay key")
		}
		result[item.ID] = clientbridge.RelayKey{ID: item.ID, Issuer: item.Issuer, Merchant: item.Merchant, AllowRefund: item.AllowRefund, Secret: secret}
	}
	if len(result) == 0 {
		return nil, errors.New("OneBridge private relay needs at least one key")
	}
	return result, nil
}
func (h *ClientBridgeHandler) RelayEnabled() bool { return len(h.relay) > 0 }
func (h *ClientBridgeHandler) Relay(c *gin.Context) {
	host, _, e := net.SplitHostPort(c.Request.RemoteAddr)
	ip := net.ParseIP(host)
	if e != nil || c.Request.TLS == nil || (!ip.IsPrivate() && !ip.IsLoopback()) || c.Request.URL.RawQuery != "" || c.Request.URL.EscapedPath() != clientbridge.RelayPath {
		c.Status(403)
		return
	}
	for _, hdr := range []string{"X-OB-Key-Id", "X-OB-Timestamp", "X-OB-Nonce", "X-OB-Signature"} {
		if len(c.Request.Header.Values(hdr)) != 1 {
			c.Status(403)
			return
		}
	}
	k, ok := h.relay[c.GetHeader("X-OB-Key-Id")]
	if !ok {
		c.Status(403)
		return
	}
	raw, e := readBounded(c.Request.Body, 16<<10)
	if e != nil {
		c.Status(413)
		return
	}
	e = h.store.Relay(c.Request.Context(), k, c.GetHeader("X-OB-Timestamp"), c.GetHeader("X-OB-Nonce"), c.GetHeader("X-OB-Signature"), raw)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	c.Status(http.StatusNoContent)
}
func (h *ClientBridgeHandler) StartRecovery() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan struct{})
	go func() {
		defer close(h.done)
		if h.router != nil {
			sub := h.router.redis.Subscribe(ctx, catalogTopic)
			defer sub.Close()
			go func() {
				ch := sub.Channel()
				for {
					select {
					case <-ctx.Done():
						return
					case msg, ok := <-ch:
						if !ok {
							return
						}
						if v, err := strconv.ParseInt(msg.Payload, 10, 64); err == nil {
							h.store.CatalogPublished(v)
						}
					}
				}
			}()
		}
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				job, end := context.WithTimeout(ctx, 20*time.Second)
				if e := h.store.RecoverPayments(job); e != nil && ctx.Err() == nil {
					slog.Error("OneBridge payment recovery failed")
				}
				if e := h.reconcileChannel(job); e != nil && ctx.Err() == nil {
					slog.Warn("OneBridge channel evidence still pending")
				}
				if e := h.store.ReleaseExpired(job, 100); e != nil && ctx.Err() == nil {
					slog.Error("OneBridge reservation recovery failed")
				}
				if e := h.store.ClearOldNonces(job); e != nil && ctx.Err() == nil {
					slog.Error("OneBridge nonce cleanup failed")
				}
				end()
			}
		}
	}()
}
func (h *ClientBridgeHandler) Stop() {
	if h != nil && h.cancel != nil {
		h.cancel()
		<-h.done
	}
}
