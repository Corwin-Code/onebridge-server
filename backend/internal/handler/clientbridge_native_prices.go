package handler

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// publicCatalog is the published catalog with the prices an account pays.
//
// A model on the prepaid path costs what the operator set when publishing it.
// A model listed for the native path costs what the billing engine charges on
// its retail group, so its hand-set prices are replaced with the engine's: the
// same resolution a charge goes through, read when the catalog is.
//
// A model the engine cannot price keeps its hand-set prices, and the log says
// why. Admission asks the same price list, so such a model is not served on the
// native path: what is served there is charged what the catalog states.
//
// Not reaching a group is not the same as its model having no price. The read
// fails then, and a client keeps the catalog it has.
func (h *ClientBridgeHandler) publicCatalog(ctx context.Context) (clientbridge.Catalog[clientbridge.Price], error) {
	page, err := h.store.PublicCatalog(ctx)
	if err != nil || h.native == nil || len(page.Items) == 0 {
		return page, err
	}
	routes, err := h.store.NativeRoutes(ctx)
	if err != nil {
		return page, err
	}
	for i := range page.Items {
		id, listed := routes[page.Items[i].Model]
		if !listed {
			continue
		}
		group, err := h.native.group(ctx, id)
		if err != nil && !errors.Is(err, service.ErrGroupNotFound) {
			return page, err
		}
		if err := h.native.price(ctx, group, &page.Items[i]); err != nil {
			slog.Warn("OneBridge native price unavailable", "model", page.Items[i].Model, "error", err.Error())
		}
	}
	return page, nil
}

// price fills item with the retail prices of its model on its retail group. It
// leaves item as it was when it returns an error.
func (n *nativeBilling) price(ctx context.Context, group *service.Group, item *clientbridge.Price) error {
	bands, hours, err := n.retail(ctx, group, item.Model)
	if err != nil {
		return err
	}
	first := bands[0]
	item.Input, item.Read, item.Output = &first.Input, &first.Read, &first.Output
	item.Write, item.Writes = first.Writes[shortestWrite(group)], first.Writes
	item.Bands = nil
	if len(bands) > 1 {
		item.Bands = bands
	}
	item.Hours = hours
	return nil
}

// retail is what a model costs on its retail group, as the public catalog
// states it: at least one band, and the hours with a price factor.
func (n *nativeBilling) retail(ctx context.Context, group *service.Group, model string) ([]clientbridge.PriceBand, *clientbridge.PriceHours, error) {
	if !service.IsGroupContextValid(group) {
		return nil, nil, errors.New("the retail group is not usable")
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
