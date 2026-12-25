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
	// 余额读不出来会计入全局的计费熔断器。客户端断开会取消请求的上下文，直接用它读库的话，
	// 几次断开就能让熔断器打开，别的用户跟着被拒。上游回源读余额时用独立的上下文和超时
	// （GetUserBalance 里的 balanceLoadTimeout），这里照做。
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), balanceLoadTimeout)
	defer cancel()
	balance, err := wallet.read(readCtx)
	return balance, true, err
}

// oneBridgeUncappedOutputTokens 是配置没有设最大输出（max_output_tokens 为 0）时，
// 对没带输出上限的请求所假设的输出 Token 数，与该配置项的默认值相同。
const oneBridgeUncappedOutputTokens = 128000

// forCeiling 把在途预留的估算改成“这笔请求最多花多少”的口径。它与在途预留有两处不同：
//
//   - 输入 Token 数不封顶。预留封顶是为了不让一笔大请求占住全部余额；用来判断上限时，
//     封顶会把大请求估低。
//   - 请求没带输出上限（缺省、0 或负数）时，按配置允许的最大输出算。预留在这种情况下
//     按 default_max_tokens（默认 8192）估，而上游可以输出到模型的上限。Codex 的请求
//     从不带输出上限，按 8192 估就等于没有上限。
func (d inflightEstimateDeps) forCeiling() inflightEstimateDeps {
	cfg := config.Config{}
	if d.cfg != nil {
		cfg = *d.cfg
	}
	reservation := &cfg.Billing.InflightReservation
	reservation.MaxInputTokens = 0
	reservation.DefaultMaxTokens = reservation.MaxOutputTokens
	if reservation.DefaultMaxTokens <= 0 {
		reservation.DefaultMaxTokens = oneBridgeUncappedOutputTokens
	}
	d.cfg = &cfg
	return d
}

// EstimateRequestCeiling 用在途预留的同一个估算给出一笔请求的花费上限，口径见 forCeiling。
// 它仍然是估算：输入按“字节数 ÷ 4”折成 Token、按基础输入价计，不含缓存写入加价。
// 第二个返回值为 false 表示估不出价。
func (s *GatewayService) EstimateRequestCeiling(ctx context.Context, apiKey *APIKey, req InflightEstimateRequest) (float64, bool) {
	if s == nil {
		return 0, false
	}
	return s.inflightEstimateDeps().forCeiling().estimate(ctx, apiKey, req)
}

// EstimateRequestCeiling 同 GatewayService.EstimateRequestCeiling（OpenAI 网关倍率口径）。
func (s *OpenAIGatewayService) EstimateRequestCeiling(ctx context.Context, apiKey *APIKey, req InflightEstimateRequest) (float64, bool) {
	if s == nil {
		return 0, false
	}
	return s.inflightEstimateDeps().forCeiling().estimate(ctx, apiKey, req)
}

// oneBridgeWalletPays 报告这次请求是否由 OneBridge 的钱包付费。
func oneBridgeWalletPays(ctx context.Context) bool {
	_, ok := ctx.Value(oneBridgeWalletKey{}).(oneBridgeWallet)
	return ok
}
