package service

import (
	"context"
	"errors"
	"math"
)

// ErrOneBridgePriceUnlisted 表示计费引擎能给模型计价，但收费方式超出公开价目能写明的范围。
var ErrOneBridgePriceUnlisted = errors.New("the channel charges reasoning efforts at different prices, which the public catalog cannot state")

// OneBridgeRetailPrices 返回零售分组对一个上架模型的收费表：计费引擎按牌价算出的分档单价
// 和时段，以及把牌价折成零售价的分组倍率。公开价目用它展示，与扣款走同一套解析。
//
// 计费模型的取法与在途预留的估算相同：渠道把模型映射到别的名字、又按映射后的名字计费时，
// 先按映射后的名字取价，取不到再按请求里的名字。这里不看单个账号的专属倍率，公开价目
// 只有一份。
//
// 取不到价时返回 ErrModelPricingUnavailable。渠道给推理强度配了系数时返回
// ErrOneBridgePriceUnlisted：同一个模型会按请求里的强度收不同的钱，公开价目写不出来。
// 原生路径的准入用同一个函数，返回错误的模型不放行，公开价与扣款因此不会各说各的。
func (s *GatewayService) OneBridgeRetailPrices(ctx context.Context, group *Group, model string) (*ContextPricingSchedule, float64, error) {
	if s == nil || s.billingService == nil || s.resolver == nil || group == nil || model == "" {
		return nil, 0, ErrModelPricingUnavailable
	}
	key := &APIKey{GroupID: &group.ID, Group: group}
	primary, fallbacks, _ := inflightBillingModelCandidates(ctx, s.inflightEstimateDeps(), key, model)
	for _, name := range append(primary, fallbacks...) {
		schedule, err := s.billingService.ResolveContextPricingSchedule(ctx, s.resolver, ContextPricingScheduleInput{
			Model:    name,
			Group:    group,
			Platform: group.Platform,
		})
		if err != nil || schedule == nil || len(schedule.Tiers) == 0 {
			continue
		}
		if first := schedule.Tiers[0]; first.Input == nil || first.Output == nil {
			continue
		}
		resolved := s.resolver.Resolve(WithResolvedTargetPlatform(ctx, group.Platform), PricingInput{Model: name, GroupID: &group.ID, Group: group})
		if resolved != nil && resolved.BasePricing != nil && chargesEffortsApart(resolved.BasePricing.ReasoningEffortMultipliers) {
			return nil, 0, ErrOneBridgePriceUnlisted
		}
		return schedule, group.RateMultiplier, nil
	}
	return nil, 0, ErrModelPricingUnavailable
}

// chargesEffortsApart 判断推理强度系数里有没有真正改变收费的一项。计费把非正数和非有限值当作 1。
func chargesEffortsApart(multipliers map[string]float64) bool {
	for _, multiplier := range multipliers {
		if multiplier > 0 && !math.IsNaN(multiplier) && !math.IsInf(multiplier, 0) && multiplier != 1 {
			return true
		}
	}
	return false
}
