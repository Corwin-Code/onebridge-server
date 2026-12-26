//go:build unit

package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// The public catalog shows what OneBridgeRetailPrices returns. These prices
// come out of the same engine and the same sample configuration whose charges
// TestOneBridgePricingVectors pins, so a listed price times the tokens of a
// request is what the request is charged.
func TestOneBridgeRetailPrices(t *testing.T) {
	ctx := context.Background()
	vectors := loadOneBridgePricingVectors(t, filepath.FromSlash(oneBridgePricingVectorsSample))
	env := newOneBridgePricingEnv(t, vectors, vectors.Catalogs[0])
	gateway := &GatewayService{billingService: env.billing, resolver: env.resolver, channelService: env.channels}
	perMillion := func(t *testing.T, perToken *float64) float64 {
		t.Helper()
		require.NotNil(t, perToken)
		return *perToken * 1e6
	}

	t.Run("one band with two write prices", func(t *testing.T) {
		schedule, rate, err := gateway.OneBridgeRetailPrices(ctx, env.groups["sample-claude"], "claude-sonnet-5-5")
		require.NoError(t, err)
		require.InDelta(t, 2, rate, 1e-12)
		require.Len(t, schedule.Tiers, 1)
		require.Nil(t, schedule.TimePricing)
		tier := schedule.Tiers[0]
		require.Nil(t, tier.MaxTokens)
		require.InDelta(t, 2, perMillion(t, tier.Input), 1e-9)
		require.InDelta(t, 10, perMillion(t, tier.Output), 1e-9)
		require.InDelta(t, 2.5, perMillion(t, tier.CacheWrite), 1e-9)
		require.InDelta(t, 4, perMillion(t, tier.CacheWrite1h), 1e-9)
		require.InDelta(t, 0.1, perMillion(t, tier.CacheRead), 1e-9)

		// The vector for a million input tokens of this model on this group.
		for _, c := range vectors.Cases {
			if c.Name == "sonnet input" {
				require.InDelta(t, *c.Charge, perMillion(t, tier.Input)*rate, 1e-9)
				return
			}
		}
		t.Fatal("the sample has no 'sonnet input' case")
	})

	t.Run("a long prompt has its own band", func(t *testing.T) {
		schedule, rate, err := gateway.OneBridgeRetailPrices(ctx, env.groups["sample-claude"], "claude-haiku-5-5")
		require.NoError(t, err)
		require.InDelta(t, 2, rate, 1e-12)
		require.Len(t, schedule.Tiers, 2)
		first, long := schedule.Tiers[0], schedule.Tiers[1]
		require.NotNil(t, first.MaxTokens)
		require.Equal(t, 100000, *first.MaxTokens)
		require.Nil(t, long.MaxTokens)
		require.InDelta(t, 0.1, perMillion(t, first.Input), 1e-9)
		require.InDelta(t, 0.2, perMillion(t, first.CacheWrite1h), 1e-9)
		require.InDelta(t, 0.5, perMillion(t, long.Input), 1e-9)
		require.InDelta(t, 2.5, perMillion(t, long.Output), 1e-9)
		require.InDelta(t, 0.625, perMillion(t, long.CacheWrite), 1e-9)
		require.InDelta(t, 1, perMillion(t, long.CacheWrite1h), 1e-9)
		require.InDelta(t, 0.05, perMillion(t, long.CacheRead), 1e-9)
	})

	t.Run("hours are listed apart from the prices", func(t *testing.T) {
		schedule, rate, err := gateway.OneBridgeRetailPrices(ctx, env.groups["sample-openai"], "sample-model-with-time-pricing")
		require.NoError(t, err)
		require.InDelta(t, 0.5, rate, 1e-12)
		require.Len(t, schedule.Tiers, 1)
		// The prices are those outside the listed hours, whenever this runs.
		require.InDelta(t, 4, perMillion(t, schedule.Tiers[0].Input), 1e-9)
		require.InDelta(t, 12, perMillion(t, schedule.Tiers[0].Output), 1e-9)
		require.NotNil(t, schedule.TimePricing)
		require.Equal(t, "Asia/Shanghai", schedule.TimePricing.Timezone)
		require.True(t, schedule.TimePricing.WeekdaysOnly)
		require.Equal(t, []TimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 2}, {StartTime: "14:00", EndTime: "18:00", Multiplier: 2}},
			schedule.TimePricing.Periods)
	})

	// A channel may charge each reasoning effort at its own price. The catalog
	// has one price a model, so such a model is not listed, and admission, which
	// asks here too, does not serve it.
	t.Run("efforts charged apart are not listed", func(t *testing.T) {
		group := &Group{ID: 7, Name: "efforts", Platform: PlatformOpenAI, RateMultiplier: 1.5, Status: StatusActive, Hydrated: true}
		in, out := 2e-6, 8e-6
		with := func(multipliers map[string]float64) *GatewayService {
			channels := NewChannelService(&oneBridgeVectorChannelRepo{
				channels: []Channel{{ID: 1, Name: "efforts", Status: StatusActive, GroupIDs: []int64{group.ID},
					ModelPricing: []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"sample-effort-model"}, BillingMode: BillingModeToken,
						InputPrice: &in, OutputPrice: &out, ReasoningEffortMultipliers: multipliers}}}},
				platforms: map[int64]string{group.ID: PlatformOpenAI},
			}, nil, nil, nil, nil)
			billing := NewBillingService(&config.Config{}, nil)
			return &GatewayService{billingService: billing, resolver: NewModelPricingResolver(channels, billing), channelService: channels}
		}
		_, _, err := with(map[string]float64{"high": 1.5}).OneBridgeRetailPrices(ctx, group, "sample-effort-model")
		require.ErrorIs(t, err, ErrOneBridgePriceUnlisted)

		// A factor of one, or one that billing reads as one, changes no charge.
		for _, same := range []map[string]float64{nil, {"high": 1}, {"low": 0, "high": -2}} {
			schedule, rate, err := with(same).OneBridgeRetailPrices(ctx, group, "sample-effort-model")
			require.NoError(t, err)
			require.InDelta(t, 1.5, rate, 1e-12)
			require.Len(t, schedule.Tiers, 1)
			require.InDelta(t, 2, perMillion(t, schedule.Tiers[0].Input), 1e-9)
			require.InDelta(t, 8, perMillion(t, schedule.Tiers[0].Output), 1e-9)
		}
	})

	t.Run("nothing to price", func(t *testing.T) {
		_, _, err := gateway.OneBridgeRetailPrices(ctx, nil, "claude-sonnet-5-5")
		require.ErrorIs(t, err, ErrModelPricingUnavailable)
		_, _, err = gateway.OneBridgeRetailPrices(ctx, env.groups["sample-claude"], "")
		require.ErrorIs(t, err, ErrModelPricingUnavailable)
		var none *GatewayService
		_, _, err = none.OneBridgeRetailPrices(ctx, env.groups["sample-claude"], "claude-sonnet-5-5")
		require.ErrorIs(t, err, ErrModelPricingUnavailable)
	})
}
