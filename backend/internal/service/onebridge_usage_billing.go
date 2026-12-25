package service

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// 请求结束之后才扣款，扣款失败时请求已经服务完。上游的处理是把这笔用量按 0 元记账，
// 一次数据库抖动就是一次免费调用。扣款按请求号去重，重做不会重复扣，所以失败后先重试；
// 仍然失败的记一条错误日志，对账时凭“用量日志有、扣款没有”补扣。

// usageBillingAttempts 是一笔扣款最多执行的次数。
const usageBillingAttempts = 3

// usageBillingRetryDelay 是第一次重试前的等待，之后每次加倍。
var usageBillingRetryDelay = 200 * time.Millisecond

// applyUsageBillingWithRetry 执行一笔扣款，失败后重试。每次执行各用一个独立的超时。
// 第一次其实已提交、只是没收到结果时，重试会得到“已处理”，不会再扣一次。
func applyUsageBillingWithRetry(ctx context.Context, repo UsageBillingRepository, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	delay := usageBillingRetryDelay
	for attempt := 1; ; attempt++ {
		applyCtx, cancel := detachedBillingContext(ctx)
		result, err := repo.Apply(applyCtx, cmd)
		cancel()
		if err == nil {
			return result, nil
		}
		// 请求号缺失或指纹冲突是这笔命令自己的问题，重做结果一样。
		if attempt == usageBillingAttempts || errors.Is(err, ErrUsageBillingRequestIDRequired) || errors.Is(err, ErrUsageBillingRequestConflict) {
			slog.Error("usage billing failed, usage recorded without a charge",
				"user_id", cmd.UserID,
				"api_key_id", cmd.APIKeyID,
				"request_id", cmd.RequestID,
				"model", cmd.Model,
				"balance_cost", cmd.BalanceCost,
				"attempts", attempt,
				"error", err,
			)
			return nil, err
		}
		time.Sleep(delay)
		delay *= 2
	}
}
