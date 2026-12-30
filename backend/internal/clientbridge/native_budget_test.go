package clientbridge

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The message of a refusal for want of balance is what the person at the tool
// reads. A balance is stated rounded down and a cost rounded up.
func TestBelowMinimumSaysWhatTheBalanceIs(t *testing.T) {
	const yuan = UnitsPerYuan
	for _, tc := range []struct {
		balance, minimum int64
		want             string
	}{
		{62 * yuan / 100, yuan, "余额不足：当前余额 ¥0.62，低于开始请求所需的最低余额 ¥1.00，请充值后重试。"},
		{yuan - 1, yuan, "余额不足：当前余额 ¥0.99，低于开始请求所需的最低余额 ¥1.00，请充值后重试。"},
		{0, yuan, "余额不足：当前余额 ¥0.00，低于开始请求所需的最低余额 ¥1.00，请充值后重试。"},
		{12 * yuan, 1505 * yuan / 100, "余额不足：当前余额 ¥12.00，低于开始请求所需的最低余额 ¥15.05，请充值后重试。"},
		{yuan, yuan + 1, "余额不足：当前余额 ¥1.00，低于开始请求所需的最低余额 ¥1.01，请充值后重试。"},
		// A debt is named as one, and rounds to the larger debt.
		{-35 * yuan / 100, yuan, "余额不足：当前欠费 ¥0.35，开始请求需要余额不低于 ¥1.00，请充值后重试。"},
		{-35*yuan/100 - 1, yuan, "余额不足：当前欠费 ¥0.36，开始请求需要余额不低于 ¥1.00，请充值后重试。"},
		{-1, yuan, "余额不足：当前欠费 ¥0.01，开始请求需要余额不低于 ¥1.00，请充值后重试。"},
		{-1234 * yuan / 100, yuan, "余额不足：当前欠费 ¥12.34，开始请求需要余额不低于 ¥1.00，请充值后重试。"},
	} {
		f := belowMinimum(tc.balance, tc.minimum)
		require.Equal(t, 402, f.Status)
		require.Equal(t, "insufficient_budget", f.Reason)
		require.Equal(t, tc.want, f.Detail)
	}
}

func TestOverWorstCaseSaysWhatWouldLetTheRequestStart(t *testing.T) {
	const (
		head = "余额不足，无法开始这笔请求："
		rule = "尚未充值的账号，余额须够付单笔请求的最高花费；充值到账后不再有此限制。"
		tail = "也可以换用单价更低的模型，或缩短上下文后重试。"
	)
	for _, tc := range []struct {
		name                       string
		ceiling, balance, standard int64
		want                       string
	}{
		{"no price level asked for", 240_120_000, 213_790_000, 0,
			head + "按最高花费估算约 ¥2.41，当前余额 ¥2.13。" + rule + tail},
		{"cheaper at the standard price", 240_120_000, 213_790_000, 120_060_000,
			head + "按最高花费估算约 ¥2.41，当前余额 ¥2.13。" + rule + "关闭快速模式（优先档）后，这笔请求的最高花费约 ¥1.21。" + tail},
		{"cheaper, and still over the balance", 900_000_000, 213_790_000, 450_000_000,
			head + "按最高花费估算约 ¥9.00，当前余额 ¥2.13。" + rule + "关闭快速模式（优先档）后，这笔请求的最高花费约 ¥4.50。" + tail},
		{"the same price at either level", 240_120_000, 213_790_000, 240_120_000,
			head + "按最高花费估算约 ¥2.41，当前余额 ¥2.13。" + rule + tail},
		{"cheaper by less than can be stated", 240_120_000, 213_790_000, 240_000_001,
			head + "按最高花费估算约 ¥2.41，当前余额 ¥2.13。" + rule + tail},
		{"dearer at the standard price", 240_120_000, 213_790_000, 300_000_000,
			head + "按最高花费估算约 ¥2.41，当前余额 ¥2.13。" + rule + tail},
		{"whole amounts", 301_000_000, 300_000_000, 0,
			head + "按最高花费估算约 ¥3.01，当前余额 ¥3.00。" + rule + tail},
		// The two amounts are never stated as the same.
		{"an estimate that rounds to the balance", 300_000_000, 300_000_000, 0,
			head + "按最高花费估算约 ¥3.01，当前余额 ¥3.00。" + rule + tail},
	} {
		f := OverWorstCase(tc.ceiling, tc.balance, tc.standard)
		require.Equal(t, 402, f.Status, tc.name)
		require.Equal(t, "insufficient_budget", f.Reason, tc.name)
		require.Equal(t, tc.want, f.Detail, tc.name)
	}
}
