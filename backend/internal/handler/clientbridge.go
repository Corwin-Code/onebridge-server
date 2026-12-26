package handler

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type ClientBridgeHandler struct {
	router        *modelRouter
	selectAccount func(context.Context, string, *int64, string, string, int64) (*service.AccountSelectionResult, error)
	store         *clientbridge.Store
	http          service.HTTPUpstream
	maxBody       int64
	payments      *service.PaymentService
	relay         map[string]clientbridge.RelayKey
	cancel        context.CancelFunc
	done          chan struct{}
	origin        string
	blockedBetas  []string
	native        *nativeBilling
}

func ProvideClientBridge(db *sql.DB, cfg *config.Config, gateway *service.GatewayService, openai *service.OpenAIGatewayService, upstream service.HTTPUpstream, payments *service.PaymentService, cache service.ModelCatalogCache, slots *service.ConcurrencyService) (*ClientBridgeHandler, error) {
	if !cfg.OneBridge.Enabled {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(cfg.OneBridge.BindingReplayKey)
	if err != nil {
		return nil, errors.New("invalid OneBridge replay key")
	}
	store, err := clientbridge.New(db, cfg.OneBridge.GatewayOrigin, key)
	if err != nil {
		return nil, err
	}
	maxBody := int64(8 << 20)
	if cfg.Gateway.MaxBodySize > 0 {
		maxBody = min(maxBody, cfg.Gateway.MaxBodySize)
	}
	keys, err := relayKeys(cfg.OneBridge)
	if err != nil {
		return nil, err
	}
	h := &ClientBridgeHandler{store: store, http: upstream, maxBody: maxBody, payments: payments, origin: strings.TrimRight(cfg.OneBridge.GatewayOrigin, "/"), relay: keys,
		blockedBetas: betaPrefixes(cfg.OneBridge.BlockedAnthropicBetas)}
	h.router = newModelRouter(cache, slots.AcquireAccountSlot, cfg.OneBridge.BreakerFailures, cfg.OneBridge.BreakerCooldownSeconds)
	h.native = newNativeBilling(cfg.OneBridge, gateway, openai)
	store.OnPublish(cache.PublishCatalog)
	h.selectAccount = func(ctx context.Context, protocol string, group *int64, session, model string, user int64) (*service.AccountSelectionResult, error) {
		if protocol == "messages" {
			return gateway.SelectAccountWithLoadAwareness(ctx, group, session, model, nil, "", user)
		}
		return openai.SelectAccountWithLoadAwareness(ctx, group, session, model, nil)
	}
	return h, nil
}

func bridgeFailure(c *gin.Context, err error) {
	var f *clientbridge.Fault
	if errors.As(err, &f) {
		body := gin.H{"code": f.Status, "message": strings.ReplaceAll(f.Reason, "_", " "), "reason": f.Reason}
		switch f.Reason {
		case "order_not_eligible_for_online_invoice":
			body["message"] = "单笔实付满 ¥200，可在网页控制台申请电子发票。"
		case "minimum_payment_required":
			body["message"] = "优惠后实付不得低于 ¥25。"
		}
		if f.BindingID != "" {
			body["metadata"] = gin.H{"binding_id": f.BindingID}
		}
		c.JSON(f.Status, body)
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "OneBridge request failed", "reason": "internal_error"})
}
func bridgeUser(c *gin.Context) (int64, bool) {
	c.Header("Cache-Control", "private, no-store")
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		bridgeFailure(c, &clientbridge.Fault{Status: 401, Reason: "unauthorized"})
		return 0, false
	}
	return sub.UserID, true
}
func decodeBridge(c *gin.Context, to any, optional bool) bool {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(to)
	if optional && errors.Is(err, io.EOF) {
		return true
	}
	if err != nil || decoder.Decode(new(any)) != io.EOF {
		bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_request"})
		return false
	}
	return true
}

const (
	deviceContract = "0.1.0-draft.5"
	// A released desktop asks for the previous version and checks that the
	// profile echoes it. Both versions read the same answers.
	previousDeviceContract = "0.1.0-draft.4"
	legacyDeviceContract   = "0.1.0-draft.2"
)

// Profile and device listings must agree on the negotiated tool set.
func negotiatedDeviceContract(c *gin.Context) string {
	switch asked := c.GetHeader("OneBridge-Contract"); asked {
	case deviceContract, previousDeviceContract:
		return asked
	}
	return legacyDeviceContract
}

func (h *ClientBridgeHandler) List(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil {
		bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_pagination"})
		return
	}
	page, err := h.store.Devices(c.Request.Context(), user, c.Query("cursor"), limit, negotiatedDeviceContract(c) != legacyDeviceContract)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	response.Success(c, page)
}
func (h *ClientBridgeHandler) ListAPIKeys(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil {
		bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_pagination"})
		return
	}
	page, err := h.store.ListAPIKeys(c.Request.Context(), user, c.Query("cursor"), limit)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	response.Success(c, page)
}
func (h *ClientBridgeHandler) RotateAPIKey(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	result, created, err := h.store.RotateAPIKey(c.Request.Context(), u, c.GetHeader("Idempotency-Key"), c.Param("binding_id"))
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	if created {
		response.Created(c, result)
		return
	}
	response.Success(c, result)
}
func (h *ClientBridgeHandler) IssueAPIKey(c *gin.Context) {
	u, ok := bridgeUser(c)
	if !ok {
		return
	}
	var input struct {
		Label string `json:"label"`
	}
	if !decodeBridge(c, &input, false) {
		return
	}
	result, created, err := h.store.IssueAPIKey(c.Request.Context(), u, c.GetHeader("Idempotency-Key"), input.Label)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	if created {
		response.Created(c, result)
	} else {
		response.Success(c, result)
	}
}
func (h *ClientBridgeHandler) Bind(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var input clientbridge.DeviceBind
	if !decodeBridge(c, &input, false) {
		return
	}
	result, created, err := h.store.Bind(c.Request.Context(), user, c.GetHeader("Idempotency-Key"), input)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	if created {
		response.Created(c, result)
	} else {
		response.Success(c, result)
	}
}
func (h *ClientBridgeHandler) Revoke(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	if err := h.store.Revoke(c.Request.Context(), user, c.Param("binding_id")); err != nil {
		bridgeFailure(c, err)
		return
	}
	c.Status(204)
}
func (h *ClientBridgeHandler) Ping(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	var body *struct {
		ID string `json:"binding_id"`
	}
	if !decodeBridge(c, &body, true) {
		return
	}
	var id string
	if body != nil {
		id = body.ID
		if id == "" {
			bridgeFailure(c, &clientbridge.Fault{Status: 400, Reason: "invalid_binding"})
			return
		}
	}
	key := c.GetHeader("x-api-key")
	if len(c.Request.Header.Values("x-api-key")) > 1 || (len(c.Request.Header.Values("x-api-key")) == 1 && key == "") {
		bridgeFailure(c, &clientbridge.Fault{Status: 403, Reason: "invalid_device_key"})
		return
	}
	check, err := h.store.CheckDevice(c.Request.Context(), user, id, key)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	result := gin.H{"request_id": uuid.NewString(), "edge_reachable": true, "session_header_seen": c.GetHeader("session_id") != "", "upstream_contacted": false}
	if check != nil {
		result["device_check"] = check
	}
	response.Success(c, result)
}
func (h *ClientBridgeHandler) Summary(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	result, err := h.store.Summary(c.Request.Context(), user)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	response.Success(c, result)
}
func (h *ClientBridgeHandler) Profile(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	routes, err := h.store.Routes(c.Request.Context(), user)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	products, err := h.store.Products(c.Request.Context())
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	caps := []string{"device_bind", "device_check", "billing_summary"}
	trial, e := h.store.TrialAvailable(c.Request.Context(), user)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	if trial {
		caps = append(caps, "trial")
	}
	if len(products) > 0 {
		caps = append(caps, "topups")
	}
	version := negotiatedDeviceContract(c)
	if version == legacyDeviceContract {
		routes = slices.DeleteFunc(routes, func(r clientbridge.Route) bool { return r.Tool == "workbuddy" })
	}
	data := gin.H{"contract_version": version, "credit_currency": "CNY", "credit_scale": 8, "routes": routes, "topup_products": products, "capabilities": caps}
	raw, err := json.Marshal(data)
	if err != nil {
		bridgeFailure(c, err)
		return
	}
	sum := sha256.Sum256(append([]byte(strconv.FormatInt(user, 10)+"/"), raw...))
	etag := "\"" + hex.EncodeToString(sum[:]) + "\""
	c.Header("Cache-Control", "private, no-cache")
	c.Header("ETag", etag)
	c.Header("Vary", "Authorization, OneBridge-Contract")
	for _, candidate := range strings.Split(c.GetHeader("If-None-Match"), ",") {
		tag := strings.TrimSpace(candidate)
		if tag == "*" || strings.TrimPrefix(tag, "W/") == etag {
			c.Status(304)
			return
		}
	}
	response.Success(c, data)
}

func (h *ClientBridgeHandler) ConsoleActivity(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	v, e := h.store.ConsoleActivity(c.Request.Context(), user)
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, v)
}

func (h *ClientBridgeHandler) ConsoleOperations(c *gin.Context) {
	v, e := h.store.ConsoleOperations(c.Request.Context())
	if e != nil {
		bridgeFailure(c, e)
		return
	}
	response.Success(c, v)
}
