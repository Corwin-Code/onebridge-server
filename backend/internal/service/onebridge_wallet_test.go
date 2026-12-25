//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func walletContext(userID int64, balance *float64, err error) context.Context {
	return WithOneBridgeWallet(context.Background(), userID, func(context.Context) (float64, error) {
		return *balance, err
	})
}

// 由钱包付费的请求，余额只看钱包：缓存里的 users.balance 再多也不算数，每次都现读。
func TestGetUserBalance_ReadsOneBridgeWallet(t *testing.T) {
	cache := newMemInflightCache(100)
	svc := newInflightSvc(t, cache, 60)
	wallet := 2.5
	ctx := walletContext(7, &wallet, nil)

	got, err := svc.GetUserBalance(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, 2.5, got)

	wallet = -0.75
	got, err = svc.GetUserBalance(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, -0.75, got, "钱包变了，下一次读到的就是新值")

	// 标记只对钱包的主人生效，其他用户和没有标记的请求照旧读缓存。
	got, err = svc.GetUserBalance(ctx, 8)
	require.NoError(t, err)
	require.Equal(t, 100.0, got)
	got, err = svc.GetUserBalance(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, 100.0, got)
}

// 钱包读不出来时不放行；读出来不够时按余额不足拒绝。
func TestCheckBillingEligibility_OneBridgeWallet(t *testing.T) {
	svc := newInflightSvc(t, newMemInflightCache(100), 60)
	user := &User{ID: 7}
	group := &Group{ID: 1, Platform: PlatformAnthropic}
	wallet := 1.0

	require.NoError(t, svc.CheckBillingEligibility(walletContext(7, &wallet, nil), user, &APIKey{ID: 1}, group, nil, PlatformAnthropic))

	for _, balance := range []float64{0, -3} {
		wallet = balance
		err := svc.CheckBillingEligibility(walletContext(7, &wallet, nil), user, &APIKey{ID: 1}, group, nil, PlatformAnthropic)
		require.ErrorIs(t, err, ErrInsufficientBalance)
	}

	wallet = 50
	err := svc.CheckBillingEligibility(walletContext(7, &wallet, errors.New("database is down")), user, &APIKey{ID: 1}, group, nil, PlatformAnthropic)
	require.ErrorIs(t, err, ErrBillingServiceUnavailable)
}

// 在途预留按钱包余额判断：钱包只够一笔时，第二笔并发请求被拒绝。
func TestReserveInflightBalance_OneBridgeWallet(t *testing.T) {
	svc := newInflightSvc(t, newMemInflightCache(100), 60)
	user := &User{ID: 7}
	wallet := 1.0
	ctx := walletContext(7, &wallet, nil)

	release, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 0.8)
	require.NoError(t, err)
	_, err = svc.ReserveInflightBalance(ctx, user, nil, nil, 0.8)
	require.ErrorIs(t, err, ErrInsufficientBalance)

	// 同样两笔，不带钱包标记时看的是缓存里的 100，都能预留。
	other := &User{ID: 8}
	releaseA, err := svc.ReserveInflightBalance(context.Background(), other, nil, nil, 0.8)
	require.NoError(t, err)
	releaseB, err := svc.ReserveInflightBalance(context.Background(), other, nil, nil, 0.8)
	require.NoError(t, err)
	release()
	releaseA()
	releaseB()
}

// 花费上限用在途预留的同一个估算，只是输入不封顶。
func TestEstimateRequestCeiling_InputIsNotCapped(t *testing.T) {
	svc := newInflightEstimateGateway(t, nil)
	groupID := int64(10)
	apiKey := &APIKey{User: &User{ID: 1}, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformAnthropic, RateMultiplier: 2}}
	pricing, err := svc.billingService.GetModelPricing("claude-sonnet-4-5")
	require.NoError(t, err)
	limit := svc.cfg.Billing.InflightReservation.MaxInputTokens
	require.Equal(t, 200000, limit)

	small := InflightEstimateRequest{Model: "claude-sonnet-4-5", BodyBytes: 4000, MaxTokens: 1000}
	reserved, priced := svc.EstimateInflightReservation(context.Background(), apiKey, small)
	require.True(t, priced)
	ceiling, priced := svc.EstimateRequestCeiling(context.Background(), apiKey, small)
	require.True(t, priced)
	require.InDelta(t, reserved, ceiling, 1e-12, "封顶以内两个估算相同")
	require.InDelta(t, 2*(1000*pricing.InputPricePerToken+1000*pricing.OutputPricePerToken), ceiling, 1e-12)

	// 400 万字节约合 100 万输入 Token，是封顶值的 5 倍。
	large := InflightEstimateRequest{Model: "claude-sonnet-4-5", BodyBytes: 4_000_000, MaxTokens: 1000}
	reserved, _ = svc.EstimateInflightReservation(context.Background(), apiKey, large)
	ceiling, priced = svc.EstimateRequestCeiling(context.Background(), apiKey, large)
	require.True(t, priced)
	require.InDelta(t, 2*(float64(limit)*pricing.InputPricePerToken+1000*pricing.OutputPricePerToken), reserved, 1e-9)
	require.InDelta(t, 2*(1_000_000*pricing.InputPricePerToken+1000*pricing.OutputPricePerToken), ceiling, 1e-9)
	require.Greater(t, ceiling, reserved)
	require.Equal(t, 200000, svc.cfg.Billing.InflightReservation.MaxInputTokens, "不改动共用的配置")

	// 估不出价要报出来，由调用方拒绝。
	_, priced = svc.EstimateRequestCeiling(context.Background(), apiKey, InflightEstimateRequest{Model: "totally-unknown-model-xyz", BodyBytes: 100})
	require.False(t, priced)
	var missing *GatewayService
	_, priced = missing.EstimateRequestCeiling(context.Background(), apiKey, small)
	require.False(t, priced)
	var missingOpenAI *OpenAIGatewayService
	_, priced = missingOpenAI.EstimateRequestCeiling(context.Background(), apiKey, small)
	require.False(t, priced)
}

type flakyBillingRepo struct {
	UsageBillingRepository
	errs    []error // 第 n 次调用返回 errs[n-1]，用完之后返回成功
	result  *UsageBillingApplyResult
	calls   int
	ctxErrs []error
	ctxs    []context.Context
}

func (r *flakyBillingRepo) Apply(ctx context.Context, _ *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	r.calls++
	r.ctxErrs = append(r.ctxErrs, ctx.Err())
	r.ctxs = append(r.ctxs, ctx)
	if r.calls <= len(r.errs) && r.errs[r.calls-1] != nil {
		return nil, r.errs[r.calls-1]
	}
	return r.result, nil
}

func TestApplyUsageBillingWithRetry(t *testing.T) {
	previous := usageBillingRetryDelay
	usageBillingRetryDelay = time.Millisecond
	t.Cleanup(func() { usageBillingRetryDelay = previous })
	down := errors.New("connection refused")
	cmd := &UsageBillingCommand{RequestID: "req-1", APIKeyID: 9, UserID: 7, BalanceCost: 0.5}
	applied := &UsageBillingApplyResult{Applied: true}

	t.Run("第一次就成功不重试", func(t *testing.T) {
		repo := &flakyBillingRepo{result: applied}
		got, err := applyUsageBillingWithRetry(context.Background(), repo, cmd)
		require.NoError(t, err)
		require.Same(t, applied, got)
		require.Equal(t, 1, repo.calls)
	})

	t.Run("失败后重试到成功", func(t *testing.T) {
		repo := &flakyBillingRepo{errs: []error{down, down}, result: applied}
		// 请求的上下文已经取消，扣款仍要做完；每次执行各用一个还活着的上下文。
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		got, err := applyUsageBillingWithRetry(ctx, repo, cmd)
		require.NoError(t, err)
		require.Same(t, applied, got)
		require.Equal(t, 3, repo.calls)
		require.Equal(t, []error{nil, nil, nil}, repo.ctxErrs)
		require.NotSame(t, repo.ctxs[0], repo.ctxs[1])
		for _, used := range repo.ctxs {
			require.ErrorIs(t, used.Err(), context.Canceled, "每次执行的超时在执行后释放")
		}
	})

	t.Run("一直失败则报错", func(t *testing.T) {
		repo := &flakyBillingRepo{errs: []error{down, down, down, down}, result: applied}
		got, err := applyUsageBillingWithRetry(context.Background(), repo, cmd)
		require.ErrorIs(t, err, down)
		require.Nil(t, got)
		require.Equal(t, usageBillingAttempts, repo.calls)
	})

	t.Run("第一次已提交只是没收到结果", func(t *testing.T) {
		// 重试时请求号已被占用，仓储返回“已处理”，不会再扣一次。
		repo := &flakyBillingRepo{errs: []error{down}, result: &UsageBillingApplyResult{Applied: false}}
		got, err := applyUsageBillingWithRetry(context.Background(), repo, cmd)
		require.NoError(t, err)
		require.False(t, got.Applied)
		require.Equal(t, 2, repo.calls)
	})

	for _, permanent := range []error{ErrUsageBillingRequestConflict, ErrUsageBillingRequestIDRequired} {
		t.Run("重做结果一样的错误不重试/"+permanent.Error(), func(t *testing.T) {
			repo := &flakyBillingRepo{errs: []error{permanent, nil}, result: applied}
			_, err := applyUsageBillingWithRetry(context.Background(), repo, cmd)
			require.ErrorIs(t, err, permanent)
			require.Equal(t, 1, repo.calls)
		})
	}
}
