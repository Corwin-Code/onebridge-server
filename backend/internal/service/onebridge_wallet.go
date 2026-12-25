package service

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// OneBridge 的设备 Key 请求走原生网关时，账号的钱在 ob_wallets 里，不在 users.balance。
// 入口把钱包余额的读取方法挂在请求上下文上，余额检查和在途预留就按钱包余额判断。

// OneBridgeWalletBalance 返回账号此刻可花的金额（实付加赠额，单位元；欠费时为负）。
type OneBridgeWalletBalance func(ctx context.Context) (float64, error)

type oneBridgeWalletKey struct{}

type oneBridgeWallet struct {
	userID int64
	read   OneBridgeWalletBalance
}

// WithOneBridgeWallet 标记这次请求由 userID 的钱包付费。
func WithOneBridgeWallet(ctx context.Context, userID int64, read OneBridgeWalletBalance) context.Context {
	return context.WithValue(ctx, oneBridgeWalletKey{}, oneBridgeWallet{userID: userID, read: read})
}

// oneBridgeWalletBalance 在请求由 userID 的钱包付费时返回钱包余额。钱包随每笔扣款、
// 充值和退款变化，这些操作都不刷新余额缓存，所以每次直接读库，不经过缓存。
func oneBridgeWalletBalance(ctx context.Context, userID int64) (float64, bool, error) {
	wallet, ok := ctx.Value(oneBridgeWalletKey{}).(oneBridgeWallet)
	if !ok || wallet.userID != userID || wallet.read == nil {
		return 0, false, nil
	}
	balance, err := wallet.read(ctx)
	return balance, true, err
}

// withoutInputCap 让估算不再把输入 Token 数封顶。在途预留的封顶是为了不让一笔大请求
// 占住全部余额；用来判断“这笔请求最多花多少”时，封顶会把大请求估低。
func (d inflightEstimateDeps) withoutInputCap() inflightEstimateDeps {
	cfg := config.Config{}
	if d.cfg != nil {
		cfg = *d.cfg
	}
	cfg.Billing.InflightReservation.MaxInputTokens = 0
	d.cfg = &cfg
	return d
}

// EstimateRequestCeiling 用在途预留的同一个估算给出一笔请求的花费上限，输入不封顶。
// 第二个返回值为 false 表示估不出价。
func (s *GatewayService) EstimateRequestCeiling(ctx context.Context, apiKey *APIKey, req InflightEstimateRequest) (float64, bool) {
	if s == nil {
		return 0, false
	}
	return s.inflightEstimateDeps().withoutInputCap().estimate(ctx, apiKey, req)
}

// EstimateRequestCeiling 同 GatewayService.EstimateRequestCeiling（OpenAI 网关倍率口径）。
func (s *OpenAIGatewayService) EstimateRequestCeiling(ctx context.Context, apiKey *APIKey, req InflightEstimateRequest) (float64, bool) {
	if s == nil {
		return 0, false
	}
	return s.inflightEstimateDeps().withoutInputCap().estimate(ctx, apiKey, req)
}
