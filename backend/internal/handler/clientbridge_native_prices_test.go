package handler

import (
	"context"
	"math"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func perToken(perMillion float64) *float64 {
	v := perMillion / 1e6
	return &v
}

func TestRetailPrice(t *testing.T) {
	for _, c := range []struct {
		perMillion, rate float64
		want             string
	}{
		{5, 3.3, "16.50"},        // 16.499999999999996 in binary
		{0.5, 3.3, "1.65"},       //
		{6.25, 3.3, "20.625"},    // a third decimal is kept
		{0.275, 1.5, "0.4125"},   //
		{0.01, 3.3, "0.033"},     //
		{15, 2, "30.00"},         // a whole number still has two decimals
		{0.1, 1, "0.10"},         //
		{0, 2, "0.00"},           //
		{1.0 / 3, 1, "0.333333"}, // no more than six
		{0.0000004, 1, "0.00"},   // below the last decimal
	} {
		got, err := retailPrice(perToken(c.perMillion), c.rate)
		require.NoError(t, err)
		require.Equal(t, c.want, got, "%v at %v", c.perMillion, c.rate)
	}
	// What the engine does not charge for costs nothing.
	got, err := retailPrice(nil, 2)
	require.NoError(t, err)
	require.Equal(t, "0.00", got)
	for _, bad := range []float64{math.NaN(), math.Inf(1), -1, 1e10} {
		_, err = retailPrice(&bad, 1)
		require.Error(t, err)
	}
}

// price fills item the way the catalog does for a model the native path
// serves. It leaves item as it was when it returns an error.
func (n *nativeBilling) price(ctx context.Context, group *service.Group, item *clientbridge.Price) error {
	bands, hours, err := n.retail(ctx, group, item.Model)
	if err != nil {
		return err
	}
	nativeOffer{group: group, bands: bands, hours: hours}.state(item)
	return nil
}

func TestNativePriceFillsACatalogItem(t *testing.T) {
	ctx := context.Background()
	limit := 200000
	claude := &service.Group{ID: 901, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, RateMultiplier: 2}
	schedule := &service.ContextPricingSchedule{
		Tiers: []service.ContextPricingTier{
			{MaxTokens: &limit, Input: perToken(3), Output: perToken(15), CacheWrite: perToken(3.75), CacheWrite1h: perToken(6), CacheRead: perToken(0.3)},
			{MinTokens: limit, Input: perToken(6), Output: perToken(22.5), CacheWrite: perToken(7.5), CacheWrite1h: perToken(12), CacheRead: perToken(0.6)},
		},
		TimePricing: &service.TimePricingSchedule{Timezone: "Asia/Shanghai", WeekdaysOnly: true,
			Periods: []service.TimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 2}}},
	}
	var asked []string
	billing := func(schedule *service.ContextPricingSchedule, err error) *nativeBilling {
		return &nativeBilling{prices: func(_ context.Context, group *service.Group, model string) (*service.ContextPricingSchedule, float64, error) {
			asked = append(asked, model)
			return schedule, group.RateMultiplier, err
		}}
	}
	hand := func() clientbridge.Price {
		in, read, out := "1.00", "0.10", "2.00"
		return clientbridge.Price{Model: "listed", Input: &in, Read: &read, Output: &out, Write: "1.25"}
	}

	item := hand()
	require.NoError(t, billing(schedule, nil).price(ctx, claude, &item))
	require.Equal(t, []string{"listed"}, asked)
	require.Equal(t, "6.00", *item.Input)
	require.Equal(t, "0.60", *item.Read)
	require.Equal(t, "30.00", *item.Output)
	require.Equal(t, "7.50", item.Write)
	require.Equal(t, map[string]string{"5m": "7.50", "1h": "12.00"}, item.Writes)
	require.Len(t, item.Bands, 2)
	require.EqualValues(t, 200000, *item.Bands[0].Limit)
	require.Equal(t, "6.00", item.Bands[0].Input)
	require.Nil(t, item.Bands[1].Limit)
	require.Equal(t, clientbridge.PriceBand{Input: "12.00", Read: "1.20", Output: "45.00", Writes: map[string]string{"5m": "15.00", "1h": "24.00"}}, item.Bands[1])
	require.Equal(t, &clientbridge.PriceHours{Timezone: "Asia/Shanghai", Weekdays: true,
		Periods: []clientbridge.PricePeriod{{Start: "09:00", End: "12:00", Factor: "2"}}}, item.Hours)

	// One band is the flat prices and nothing more. A model with no cache-write
	// price of its own lists the shortest lifetime at nothing.
	item = hand()
	require.NoError(t, billing(&service.ContextPricingSchedule{Tiers: []service.ContextPricingTier{
		{Input: perToken(2), Output: perToken(10), CacheRead: perToken(0.1)}}}, nil).price(ctx, claude, &item))
	require.Equal(t, "4.00", *item.Input)
	require.Equal(t, "0.00", item.Write)
	require.Equal(t, map[string]string{"5m": "0.00"}, item.Writes)
	require.Nil(t, item.Bands)
	require.Nil(t, item.Hours)

	// The lifetimes are those of the protocol. A Responses model keeps a cache
	// for thirty minutes or twelve hours; the engine's one-hour price is the
	// other protocol's and is not listed.
	gpt := &service.Group{ID: 902, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, RateMultiplier: 0.5}
	both := []service.ContextPricingTier{{Input: perToken(2), Output: perToken(8), CacheRead: perToken(0.2),
		CacheWrite: perToken(2.5), CacheWrite1h: perToken(2.5), CacheWrite12h: perToken(4)}}
	item = hand()
	require.NoError(t, billing(&service.ContextPricingSchedule{Tiers: both}, nil).price(ctx, gpt, &item))
	require.Equal(t, "1.25", item.Write)
	require.Equal(t, map[string]string{"30m": "1.25", "12h": "2.00"}, item.Writes)
	item = hand()
	require.NoError(t, billing(&service.ContextPricingSchedule{Tiers: both}, nil).price(ctx, claude, &item))
	require.Equal(t, map[string]string{"5m": "5.00", "1h": "5.00"}, item.Writes)

	// Whatever goes wrong, the item keeps the prices it came with, and the
	// request path is told the same thing.
	unusable := &service.Group{ID: 903}
	negative := &service.Group{ID: 904, Platform: service.PlatformAnthropic, Status: service.StatusActive, Hydrated: true, RateMultiplier: -1}
	for name, broken := range map[string]struct {
		group    *service.Group
		schedule *service.ContextPricingSchedule
		err      error
		want     string
	}{
		"the engine has no price":    {group: claude, err: service.ErrModelPricingUnavailable, want: service.ErrModelPricingUnavailable.Error()},
		"efforts are priced apart":   {group: claude, err: service.ErrOneBridgePriceUnlisted, want: service.ErrOneBridgePriceUnlisted.Error()},
		"the engine lists no band":   {group: claude, schedule: &service.ContextPricingSchedule{}, want: service.ErrModelPricingUnavailable.Error()},
		"a later band has no output": {group: claude, want: "a band has no input or output price", schedule: &service.ContextPricingSchedule{Tiers: []service.ContextPricingTier{{Input: perToken(1), Output: perToken(2)}, {Input: perToken(1)}}}},
		"a negative multiplier":      {group: negative, want: "a price is out of range", schedule: &service.ContextPricingSchedule{Tiers: []service.ContextPricingTier{{Input: perToken(1), Output: perToken(2)}}}},
		"a time factor out of range": {group: claude, want: "a time factor is out of range", schedule: &service.ContextPricingSchedule{Tiers: []service.ContextPricingTier{{Input: perToken(1), Output: perToken(2)}},
			TimePricing: &service.TimePricingSchedule{Periods: []service.TimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: -2}}}}},
		"the group is gone":       {group: nil, schedule: schedule, want: "the retail group is not usable"},
		"the group is not usable": {group: unusable, schedule: schedule, want: "the retail group is not usable"},
	} {
		n := billing(broken.schedule, broken.err)
		item = hand()
		require.EqualError(t, n.price(ctx, broken.group, &item), broken.want, name)
		require.Equal(t, hand(), item, name)
		_, _, err := n.retail(ctx, broken.group, "listed")
		require.EqualError(t, err, broken.want, name)
	}
}
