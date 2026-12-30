package handler

import (
	"context"
	"log/slog"
	"math"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const managedNativeKey = "onebridge_native"

// ManagedNative reports whether ManagedGateway handed the request to the native
// gateway with the device's identity in place, so key authentication is skipped.
func ManagedNative(c *gin.Context) bool {
	return c.GetBool(managedNativeKey)
}

// nativeBilling serves device keys through the native gateway: those of Claude
// Code, Codex and WorkBuddy, for the models listed for the path.
type nativeBilling struct {
	minimum     int64 // wallet units
	concurrency int
	// unpaidConcurrency and unpaidOutput take the place of concurrency and of
	// the client's max_tokens for an account that has never paid.
	unpaidConcurrency int
	unpaidOutput      int64
	// gate is what the path refuses, as the configuration lists it.
	gate  *clientbridge.Gate
	group func(context.Context, int64) (*service.Group, error)
	// ceiling estimates the most a request can cost on the given key.
	ceiling func(context.Context, *service.APIKey, service.InflightEstimateRequest) (float64, bool)
	// prices is what the billing engine charges for a model on a retail group,
	// at list prices, with the multiplier that makes them retail prices.
	prices func(context.Context, *service.Group, string) (*service.ContextPricingSchedule, float64, error)
}

func newNativeBilling(cfg config.OneBridgeConfig, gateway *service.GatewayService, openai *service.OpenAIGatewayService) *nativeBilling {
	return &nativeBilling{
		minimum:           walletUnits(cfg.NativeMinimumBalance),
		concurrency:       cfg.NativeConcurrency,
		unpaidConcurrency: cfg.NativeUnpaidConcurrency,
		unpaidOutput:      int64(cfg.NativeUnpaidOutputTokens),
		gate:              clientbridge.NewGate(clientbridge.GateRules(cfg.NativeGate.Messages), clientbridge.GateRules(cfg.NativeGate.Responses), clientbridge.GateRules(cfg.NativeGate.Chat)),
		group:             gateway.ResolveGroupByID,
		prices:            gateway.OneBridgeRetailPrices,
		ceiling: func(ctx context.Context, key *service.APIKey, req service.InflightEstimateRequest) (float64, bool) {
			// The same split the routes make when they pick a handler.
			if domain.UsesOpenAIGateway(key.Group.Platform) {
				return openai.EstimateRequestCeiling(ctx, key, req)
			}
			return gateway.EstimateRequestCeiling(ctx, key, req)
		},
	}
}

func walletYuan(units int64) float64 {
	return float64(units) / float64(clientbridge.UnitsPerYuan)
}

func walletUnits(yuan float64) int64 {
	return int64(math.Round(yuan * float64(clientbridge.UnitsPerYuan)))
}

// pricedTier names the price level a request asks for. Fast output and the
// priority tier are charged above the standard price, and the estimate of what
// the request may cost has to cover that. The estimate reads the levels it
// knows and takes any other for the standard one.
func pricedTier(protocol string, body []byte) string {
	if protocol == "messages" && gjson.GetBytes(body, "speed").String() == "fast" {
		return "fast"
	}
	return gjson.GetBytes(body, "service_tier").String()
}

// outputLimit is the most output a request asks for, and zero when it names no
// limit. A chat completion can name it in either of two fields, and a request
// that fills both is taken at the larger.
func outputLimit(protocol string, body []byte) int {
	switch protocol {
	case "responses":
		return int(gjson.GetBytes(body, "max_output_tokens").Int())
	case "chat":
		return int(max(gjson.GetBytes(body, "max_completion_tokens").Int(), gjson.GetBytes(body, "max_tokens").Int()))
	}
	return int(gjson.GetBytes(body, "max_tokens").Int())
}

// admit hands a device key request to the native gateway, or refuses it with
// an error and leaves the request untouched.
//
// The native handlers find the same things in the request that key
// authentication leaves there: an APIKey with its user and group. The key is
// built here for one request. Its group is the one the model is served to the
// account from, so one device reaches every listed model: the retail group, or
// an exclusive group the account was granted. Admission has read that grant.
// Key authentication, which checks it for the gateway's own keys, is not run
// for a device key. The user carries only what the gateway reads; the
// account's money is in the wallet, read through the context.
//
// counting marks a count_tokens request. It is admitted by the same rules and
// then costs nothing, so no worst case is estimated for it.
//
// after is set for a request of an ungated account. It is to run once the
// native gateway has answered, and keeps what the response said of its usage.
func (n *nativeBilling) admit(c *gin.Context, store *clientbridge.Store, d clientbridge.DeviceIdentity, protocol string, raw []byte, counting bool) (after func(), err error) {
	// A handler built without the path has nowhere to send a request.
	if n == nil {
		return nil, &clientbridge.Fault{Status: 503, Reason: "route_unavailable"}
	}
	ctx := c.Request.Context()
	admission, err := store.AdmitNative(ctx, d, protocol, raw, clientbridge.NativeLimits{Minimum: n.minimum, UnpaidOutput: n.unpaidOutput, Counting: counting, Gate: n.gate})
	if err != nil {
		return nil, err
	}
	group, err := n.group(ctx, admission.GroupID)
	if err != nil {
		return nil, err
	}
	if !service.IsGroupContextValid(group) {
		return nil, &clientbridge.Fault{Status: 503, Reason: "route_unavailable"}
	}
	// The estimate below is per request, and what is set aside for a request
	// in flight follows the output limit it names. A request that names none,
	// as those of Codex do, is set aside for far less than it may cost, so an
	// account that has never paid runs only a few at once.
	concurrency := n.concurrency
	if !admission.Paying {
		concurrency = n.unpaidConcurrency
	}
	user := &service.User{
		ID:          d.User,
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		Concurrency: concurrency,
		Balance:     walletYuan(admission.Balance),
		// The gateway mails its own low-balance notice from this flag. OneBridge
		// sends the wallet's notice itself, so the gateway's stays off.
		BalanceNotifyEnabled: false,
	}
	key := &service.APIKey{
		ID:      admission.KeyID,
		UserID:  d.User,
		Name:    "OneBridge " + d.Tool,
		Status:  service.StatusActive,
		GroupID: &group.ID,
		Group:   group,
		User:    user,
	}
	// The public catalog states what this path charges on a retail group, by
	// this reading of the engine's prices. A model whose prices cannot be
	// stated for the group of the request is not served from it, so the two
	// cannot differ. Counting costs nothing and is refused all the same: a
	// model is offered or it is not.
	if _, _, err := n.retail(ctx, group, admission.Model); err != nil {
		slog.Warn("OneBridge native price unavailable", "model", admission.Model, "error", err.Error())
		return nil, &clientbridge.Fault{Status: 503, Reason: "route_unavailable"}
	}
	if !counting {
		limit := outputLimit(protocol, admission.Body)
		// The native gateway sends a compaction on without the output limit
		// it names. An account that has never paid cannot lower its worst case
		// by naming one there, so its compaction is estimated as a request
		// that names none.
		if protocol == "responses" && !admission.Paying &&
			(strings.HasSuffix(c.Request.URL.Path, "/compact") || service.HasCompactionTriggerInInput(admission.Body)) {
			limit = 0
		}
		estimate := service.InflightEstimateRequest{
			Model:       admission.Model,
			BodyBytes:   len(admission.Body),
			MaxTokens:   limit,
			ServiceTier: pricedTier(protocol, admission.Body),
		}
		ceiling, priced := n.ceiling(ctx, key, estimate)
		// A model the gateway cannot price would be served and then charged
		// nothing. That is a fault in the route, whoever is asking.
		if !priced {
			return nil, &clientbridge.Fault{Status: 503, Reason: "route_unavailable"}
		}
		// An account that has never paid can lose nothing by running up a debt,
		// so it may only start a request whose worst case its balance covers. A
		// messages body carries the lowered output limit by now, which keeps
		// that worst case small enough for a trial grant to cover.
		if !admission.Paying && ceiling > user.Balance {
			// The answer says what the request may cost and what would let it
			// start. For a request that names a price level, that includes
			// what it may cost without one.
			var standard int64
			if estimate.ServiceTier != "" {
				estimate.ServiceTier = ""
				if most, ok := n.ceiling(ctx, key, estimate); ok {
					standard = walletUnits(most)
				}
			}
			return nil, clientbridge.OverWorstCase(walletUnits(ceiling), admission.Balance, standard)
		}
	}
	c.Request = c.Request.WithContext(service.WithOneBridgeWallet(ctx, d.User, func(ctx context.Context) (float64, error) {
		units, err := store.WalletBalance(ctx, d.User)
		return walletYuan(units), err
	}))
	requestmodel.ResetRequestBody(c.Request, admission.Body)
	middleware.AdmitManagedAPIKey(c, key)
	c.Set(managedNativeKey, true)
	// The wallet is charged from the token totals of the usage. What the
	// response says it used beside those is read as it goes by and kept, so
	// that it can be held against the bill of the supplier. Counting generates
	// nothing and has nothing to read.
	if !counting {
		tap := &nativeTap{ResponseWriter: c.Writer, protocol: protocol}
		c.Writer = tap
		extras := clientbridge.NativeExtras{User: d.User, Protocol: protocol, Model: admission.Model}
		extras.RequestID, _ = ctx.Value(ctxkey.ClientRequestID).(string)
		var ungated *clientbridge.UngatedRequest
		if admission.Ungated {
			ungated = &clientbridge.UngatedRequest{User: d.User, Protocol: protocol, Model: admission.Model, Refused: admission.Refused}
		}
		after = func() { tap.finish(ctx, store, extras, ungated) }
	}
	return after, nil
}
