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

//
// 重试对网关的每一笔扣款都生效，不只是钱包扣款，也不看原生计费的开关：扣款命令里
// 看不出这个账号有没有钱包，而“失败就按 0 元记”对谁都是免费调用。

// usageBillingAttempts 是一笔扣款最多执行的次数。
const usageBillingAttempts = 3

// usageBillingRetryDelay 是第一次重试前的等待，之后每次加倍。
var usageBillingRetryDelay = 200 * time.Millisecond

// usageBillingBudget 是一笔扣款连同重试一共可用的时间，就是上游给单次扣款的超时。
// 数据库挂住时第一次执行就会用完它，于是不再重试：记账任务被一笔扣款占住的时间不比
// 上游更长。重试只留给很快就失败的情况，比如连接被重置、死锁、序列化冲突。
var usageBillingBudget = postUsageBillingTimeout

// ErrUsageBillingRejected 标记重做结果一样的扣款失败：金额不是可扣的数，或者流水被
// 数据库约束拒绝（同一笔已经在流水里、账号已不存在）。这类失败不重试。
var ErrUsageBillingRejected = errors.New("usage billing rejected")

// applyUsageBillingWithRetry 执行一笔扣款，失败后重试。每次执行各用一个上下文，
// 它们共用 usageBillingBudget 这一个期限，不随请求的上下文取消。
// 第一次其实已提交、只是没收到结果时，重试会得到“已处理”，不会再扣一次。
func applyUsageBillingWithRetry(ctx context.Context, repo UsageBillingRepository, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	deadline := time.Now().Add(usageBillingBudget)
	delay := usageBillingRetryDelay
	for attempt := 1; ; attempt++ {
		applyCtx, cancel := context.WithDeadline(base, deadline)
		result, err := repo.Apply(applyCtx, cmd)
		cancel()
		if err == nil {
			return result, nil
		}
		// 请求号缺失、指纹冲突、被约束拒绝是这笔命令自己的问题，重做结果一样。
		permanent := errors.Is(err, ErrUsageBillingRequestIDRequired) || errors.Is(err, ErrUsageBillingRequestConflict) || errors.Is(err, ErrUsageBillingRejected)
		if attempt == usageBillingAttempts || permanent || time.Until(deadline) <= delay {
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
