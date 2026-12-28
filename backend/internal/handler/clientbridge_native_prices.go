package handler

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// nativeOnly reports whether tool is served by the native gateway alone.
// WorkBuddy is served there for the models listed for the path, and on the
// prepaid path for the others.
func nativeOnly(tool string) bool {
	return tool == "claude_code" || tool == "codex_cli"
}

// nativeOffer is a model the native path serves: the group it is served from
// and what it costs there.
type nativeOffer struct {
	group *service.Group
	bands []clientbridge.PriceBand
	hours *clientbridge.PriceHours
}

// served returns those of models that are listed for the native path, each
// with its offer: on a group in use, at prices the catalog can state. A model
// that is listed and cannot be priced has no offer. Admission asks the same of
// a request, so what is listed is what is served. The log says why a listed
// model has no offer.
//
// The offer is the one made to user: on an exclusive group the account was
// granted for the model, where there is one, and on the retail group
// otherwise. User zero is nobody in particular and gets what every account
// does.
//
// Not reaching a group is not the same as its model having no price. The read
// fails then, and a client keeps what it has.
func (h *ClientBridgeHandler) served(ctx context.Context, user int64, models []string) (map[string]*nativeOffer, error) {
	out := map[string]*nativeOffer{}
	if h.native == nil || len(models) == 0 {
		return out, nil
	}
	routes, err := h.store.NativeRoutes(ctx, user)
	if err != nil {
		return nil, err
	}
	// A model offered to several tools is named once for each, and models
	// share groups: each model and each group is looked up once per read.
	groups := map[int64]*service.Group{}
	for _, model := range models {
		id, listed := routes[model]
		if _, asked := out[model]; asked || !listed {
			continue
		}
		out[model] = nil
		group, known := groups[id]
		if !known {
			if group, err = h.native.group(ctx, id); err != nil && !errors.Is(err, service.ErrGroupNotFound) {
				return nil, err
			}
			groups[id] = group
		}
		bands, hours, err := h.native.retail(ctx, group, model)
		if err != nil {
			slog.Warn("OneBridge native price unavailable", "model", model, "error", err.Error())
			continue
		}
		out[model] = &nativeOffer{group: group, bands: bands, hours: hours}
	}
	return out, nil
}

// publicCatalog is the published catalog with the prices an account pays.
//
// A model listed for the native path is charged by the native gateway, for
// every tool it is offered to. It costs what the billing engine charges on its
// retail group, so its hand-set prices are replaced with the engine's: the
// same resolution a charge goes through, read when the catalog is. One that
// cannot be priced there is served to no tool and is left out.
//
// A model that is not listed for the path is not offered to Claude Code or
// Codex, whatever it was published with. WorkBuddy is served it on the prepaid
// path, at the prices the operator set when publishing the model, and the
// catalog shows those.
func (h *ClientBridgeHandler) publicCatalog(ctx context.Context) (clientbridge.Catalog[clientbridge.Price], error) {
	page, err := h.store.PublicCatalog(ctx)
	if err != nil || len(page.Items) == 0 {
		return page, err
	}
	models := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		models = append(models, item.Model)
	}
	// The catalog is read without signing in. It states the prices of the
	// retail groups, which are what an account pays unless it was granted a
	// group of its own.
	served, err := h.served(ctx, 0, models)
	if err != nil {
		return page, err
	}
	kept := page.Items[:0]
	for _, item := range page.Items {
		offer, listed := served[item.Model]
		switch {
		case offer != nil:
			offer.state(&item)
		case listed:
			continue
		default:
			if item.Tools = slices.DeleteFunc(item.Tools, nativeOnly); len(item.Tools) == 0 {
				continue
			}
		}
		kept = append(kept, item)
	}
	page.Items = kept
	return page, nil
}

// offered returns the routes an account can use. A route to a model the
// native path serves is kept without the prepaid prices it was published
// with: the path charges what the model catalog states. A route of Claude Code
// or Codex to any other model is left out, and so is one of WorkBuddy to a
// model that is listed for the path and cannot be priced there. What is left
// are the routes of WorkBuddy that the prepaid path serves, with their prices.
//
// The routes are those of user, who is also served the models of the exclusive
// groups the account was granted. User zero is nobody in particular.
func (h *ClientBridgeHandler) offered(ctx context.Context, user int64, routes []clientbridge.Route) ([]clientbridge.Route, error) {
	models := make([]string, 0, len(routes))
	for _, route := range routes {
		models = append(models, route.Model)
	}
	served, err := h.served(ctx, user, models)
	if err != nil {
		return nil, err
	}
	kept := routes[:0]
	for _, route := range routes {
		offer, listed := served[route.Model]
		switch {
		case offer != nil:
			route.Bands = nil
		case listed || nativeOnly(route.Tool):
			continue
		}
		kept = append(kept, route)
	}
	return kept, nil
}

// state writes the offer's prices into item.
func (o nativeOffer) state(item *clientbridge.Price) {
	first := o.bands[0]
	item.Input, item.Read, item.Output = &first.Input, &first.Read, &first.Output
	item.Write, item.Writes = first.Writes[shortestWrite(o.group)], first.Writes
	item.Bands = nil
	if len(o.bands) > 1 {
		item.Bands = o.bands
	}
	item.Hours = o.hours
}

// retail is what a model costs on a group, as the public catalog states it
// for a retail group: at least one band, and the hours with a price factor.
func (n *nativeBilling) retail(ctx context.Context, group *service.Group, model string) ([]clientbridge.PriceBand, *clientbridge.PriceHours, error) {
	if !service.IsGroupContextValid(group) {
		return nil, nil, errors.New("the group is not usable")
	}
	schedule, rate, err := n.prices(ctx, group, model)
	if err != nil {
		return nil, nil, err
	}
	bands := make([]clientbridge.PriceBand, 0, len(schedule.Tiers))
	for _, tier := range schedule.Tiers {
		band, err := retailBand(tier, rate, shortestWrite(group))
		if err != nil {
			return nil, nil, err
		}
		bands = append(bands, band)
	}
	if len(bands) == 0 {
		return nil, nil, service.ErrModelPricingUnavailable
	}
	hours, err := retailHours(schedule.TimePricing)
	if err != nil {
		return nil, nil, err
	}
	return bands, hours, nil
}

// shortestWrite names the cache lifetime the plain cache-write price is for:
// thirty minutes on a group the Responses gateway serves, five minutes
// elsewhere. The split is the one the routes make when they pick a handler.
func shortestWrite(group *service.Group) string {
	if domain.UsesOpenAIGateway(group.Platform) {
		return "30m"
	}
	return "5m"
}

// retailBand turns the list prices of one band, in dollars per token, into
// retail prices in yuan per million tokens. The group's multiplier carries
// both the markup and the exchange rate. A component the engine does not
// charge for costs nothing.
//
// The engine holds a cache-write price for each lifetime either protocol has.
// A band lists those of its own protocol: shortest names the plain price, and
// decides which longer lifetime goes with it.
func retailBand(tier service.ContextPricingTier, rate float64, shortest string) (clientbridge.PriceBand, error) {
	band := clientbridge.PriceBand{Writes: map[string]string{}}
	if tier.Input == nil || tier.Output == nil {
		return band, errors.New("a band has no input or output price")
	}
	if tier.MaxTokens != nil {
		limit := int64(*tier.MaxTokens)
		band.Limit = &limit
	}
	var err error
	set := func(out *string, perToken *float64) {
		if err == nil {
			*out, err = retailPrice(perToken, rate)
		}
	}
	var plain, longer string
	set(&band.Input, tier.Input)
	set(&band.Output, tier.Output)
	set(&band.Read, tier.CacheRead)
	set(&plain, tier.CacheWrite)
	band.Writes[shortest] = plain
	ttl, perToken := "1h", tier.CacheWrite1h
	if shortest == "30m" {
		ttl, perToken = "12h", tier.CacheWrite12h
	}
	if perToken != nil {
		set(&longer, perToken)
		band.Writes[ttl] = longer
	}
	return band, err
}

// retailPrice prints a price with two to six decimals.
func retailPrice(perToken *float64, rate float64) (string, error) {
	if perToken == nil {
		return "0.00", nil
	}
	price := *perToken * 1e6 * rate
	if math.IsNaN(price) || math.IsInf(price, 0) || price < 0 || price >= 1e10 {
		return "", errors.New("a price is out of range")
	}
	text := strconv.FormatFloat(math.Round(price*1e6)/1e6, 'f', -1, 64)
	switch dot := strings.IndexByte(text, '.'); {
	case dot < 0:
		text += ".00"
	case len(text)-dot == 2:
		text += "0"
	}
	return text, nil
}

func retailHours(schedule *service.TimePricingSchedule) (*clientbridge.PriceHours, error) {
	if schedule == nil || len(schedule.Periods) == 0 {
		return nil, nil
	}
	hours := &clientbridge.PriceHours{Timezone: schedule.Timezone, Weekdays: schedule.WeekdaysOnly}
	for _, period := range schedule.Periods {
		if math.IsNaN(period.Multiplier) || math.IsInf(period.Multiplier, 0) || period.Multiplier < 0 {
			return nil, errors.New("a time factor is out of range")
		}
		hours.Periods = append(hours.Periods, clientbridge.PricePeriod{
			Start:  period.StartTime,
			End:    period.EndTime,
			Factor: strconv.FormatFloat(math.Round(period.Multiplier*1e6)/1e6, 'f', -1, 64),
		})
	}
	return hours, nil
}
