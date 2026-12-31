package handler

import (
	"log/slog"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

func (h *ClientBridgeHandler) IssueConsoleCodes(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var body clientbridge.CodeBatch
	if !decodeBridge(c, &body, false) {
		return
	}
	codes, err := h.store.IssueCodes(c.Request.Context(), user, c.GetHeader("Idempotency-Key"), body)
	portalReply(c, gin.H{"codes": codes}, err)
}
func (h *ClientBridgeHandler) ListConsoleCodes(c *gin.Context) {
	offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
	if err != nil {
		bridgeFailure(c, &clientbridge.Fault{Status: 422, Reason: "invalid_offset"})
		return
	}
	rows, err := h.store.ListCodes(c.Request.Context(), c.Query("kind"), c.Query("state"), offset)
	portalReply(c, rows, err)
}
func (h *ClientBridgeHandler) SearchConsoleCodes(c *gin.Context) {
	var body clientbridge.CodeFilter
	if decodeBridge(c, &body, false) {
		rows, err := h.store.SearchCodes(c.Request.Context(), body)
		portalReply(c, rows, err)
	}
}
func (h *ClientBridgeHandler) CopyConsoleCodes(c *gin.Context) {
	var body struct {
		clientbridge.CodeFilter
		ID int64 `json:"id"`
	}
	if decodeBridge(c, &body, false) {
		codes, err := h.store.CopyCodes(c.Request.Context(), body.CodeFilter, body.ID)
		portalReply(c, gin.H{"codes": codes}, err)
	}
}
func (h *ClientBridgeHandler) VoidConsoleCode(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		bridgeFailure(c, &clientbridge.Fault{Status: 422, Reason: "invalid_code"})
		return
	}
	portalReply(c, gin.H{}, h.store.VoidCode(c.Request.Context(), c.Param("kind"), id))
}
func topupOfferReply(c *gin.Context, offers []clientbridge.TopupOffer, err error) {
	portalReply(c, gin.H{"offers": offers, "max_bonus_bps": clientbridge.MaxBonusBPS}, err)
}
func (h *ClientBridgeHandler) ListTopupOffers(c *gin.Context) {
	offers, err := h.store.TopupOffers(c.Request.Context())
	topupOfferReply(c, offers, err)
}
func (h *ClientBridgeHandler) SaveTopupBonus(c *gin.Context) {
	var body struct {
		Offers []clientbridge.TopupBonus `json:"offers"`
	}
	if decodeBridge(c, &body, false) {
		offers, err := h.store.SetTopupBonus(c.Request.Context(), body.Offers)
		topupOfferReply(c, offers, err)
	}
}
func signupGiftReply(c *gin.Context, gift clientbridge.SignupGift, err error) {
	portalReply(c, gin.H{"gift": gift, "max_daily_budget_units": strconv.FormatInt(clientbridge.MaxSignupDailyBudget, 10)}, err)
}
func (h *ClientBridgeHandler) ShowSignupGift(c *gin.Context) {
	gift, err := h.store.SignupGift(c.Request.Context())
	signupGiftReply(c, gift, err)
}
func (h *ClientBridgeHandler) SaveSignupGift(c *gin.Context) {
	var body clientbridge.SignupGiftChange
	if decodeBridge(c, &body, false) {
		gift, err := h.store.SetSignupGift(c.Request.Context(), body)
		signupGiftReply(c, gift, err)
	}
}

// GiveSignupGift credits a new account with the sign-up gift before the
// request reads anything. The console loads the balance, the ledger and the
// profile side by side, and each of them has to see the credit. A failure
// leaves the request as it was: the next one tries again.
func (h *ClientBridgeHandler) GiveSignupGift(c *gin.Context) {
	if sub, ok := middleware.GetAuthSubjectFromContext(c); ok {
		if err := h.store.GiveSignupGift(c.Request.Context(), sub.UserID); err != nil {
			slog.Error("OneBridge sign-up gift not credited", "error", err, "user_id", sub.UserID)
		}
	}
	c.Next()
}
func (h *ClientBridgeHandler) RedeemConsoleCode(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if !decodeBridge(c, &in, false) {
		return
	}
	out, err := h.store.RedeemCNY(c.Request.Context(), u, in.Code)
	portalReply(c, out, err)
}
func (h *ClientBridgeHandler) RedemptionHistory(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	before, err := strconv.ParseInt(c.DefaultQuery("before", "0"), 10, 64)
	if err != nil {
		bridgeFailure(c, &clientbridge.Fault{Status: 422, Reason: "invalid_cursor"})
		return
	}
	out, err := h.store.RedemptionHistory(c.Request.Context(), u, before)
	portalReply(c, out, err)
}
func (h *ClientBridgeHandler) CouponQuote(c *gin.Context) {
	var in struct {
		Product string `json:"product_id"`
		Code    string `json:"coupon_code"`
	}
	if !decodeBridge(c, &in, false) {
		return
	}
	out, err := h.store.QuoteCoupon(c.Request.Context(), in.Product, in.Code)
	portalReply(c, out, err)
}
