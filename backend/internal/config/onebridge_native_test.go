package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The native path is off unless the operator turns it on, and its limits have
// the values the billing rules name: CNY 1 to start a request, ten at once,
// and for an account that has never paid two at once and 16000 output tokens.
func TestLoadOneBridgeNativeBilling(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	require.False(t, cfg.OneBridge.NativeBilling)
	require.Equal(t, 1.0, cfg.OneBridge.NativeMinimumBalance)
	require.Equal(t, 10, cfg.OneBridge.NativeConcurrency)
	require.Equal(t, 2, cfg.OneBridge.NativeUnpaidConcurrency)
	require.Equal(t, 16000, cfg.OneBridge.NativeUnpaidOutputTokens)

	resetViperWithJWTSecret(t)
	t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
	t.Setenv("ONEBRIDGE_NATIVE_MINIMUM_BALANCE", "2.5")
	t.Setenv("ONEBRIDGE_NATIVE_CONCURRENCY", "4")
	t.Setenv("ONEBRIDGE_NATIVE_UNPAID_CONCURRENCY", "3")
	t.Setenv("ONEBRIDGE_NATIVE_UNPAID_OUTPUT_TOKENS", "32000")
	cfg, err = Load()
	require.NoError(t, err)
	require.True(t, cfg.OneBridge.NativeBilling)
	require.Equal(t, 2.5, cfg.OneBridge.NativeMinimumBalance)
	require.Equal(t, 4, cfg.OneBridge.NativeConcurrency)
	require.Equal(t, 3, cfg.OneBridge.NativeUnpaidConcurrency)
	require.Equal(t, 32000, cfg.OneBridge.NativeUnpaidOutputTokens)
}

// An account that has never paid runs at least one request at once and no more
// than an account that has.
func TestLoadOneBridgeNativeBillingBoundsUnpaidConcurrency(t *testing.T) {
	for name, env := range map[string][2]string{
		"zero":                        {"0", "10"},
		"negative":                    {"-1", "10"},
		"more than a paying account":  {"11", "10"},
		"more than a lowered ceiling": {"2", "1"},
	} {
		t.Run(name, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
			t.Setenv("ONEBRIDGE_NATIVE_UNPAID_CONCURRENCY", env[0])
			t.Setenv("ONEBRIDGE_NATIVE_CONCURRENCY", env[1])
			_, err := Load()
			require.ErrorContains(t, err, "onebridge.native_unpaid_concurrency")

			// The same values are inert while the path is off.
			resetViperWithJWTSecret(t)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "false")
			t.Setenv("ONEBRIDGE_NATIVE_UNPAID_CONCURRENCY", env[0])
			t.Setenv("ONEBRIDGE_NATIVE_CONCURRENCY", env[1])
			_, err = Load()
			require.NoError(t, err)
		})
	}
	resetViperWithJWTSecret(t)
	t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
	t.Setenv("ONEBRIDGE_NATIVE_UNPAID_CONCURRENCY", "4")
	t.Setenv("ONEBRIDGE_NATIVE_CONCURRENCY", "4")
	_, err := Load()
	require.NoError(t, err)
}

// Without a limit an account that never paid could ask for the most a model
// produces, and a limit of a few tokens leaves it with no usable reply.
func TestLoadOneBridgeNativeBillingNeedsAnUnpaidOutputLimit(t *testing.T) {
	for _, value := range []string{"0", "-1", "1023"} {
		t.Run(value, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
			t.Setenv("ONEBRIDGE_NATIVE_UNPAID_OUTPUT_TOKENS", value)
			_, err := Load()
			require.ErrorContains(t, err, "onebridge.native_unpaid_output_tokens")

			// The same value is inert while the path is off.
			resetViperWithJWTSecret(t)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "false")
			t.Setenv("ONEBRIDGE_NATIVE_UNPAID_OUTPUT_TOKENS", value)
			_, err = Load()
			require.NoError(t, err)
		})
	}
	resetViperWithJWTSecret(t)
	t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
	t.Setenv("ONEBRIDGE_NATIVE_UNPAID_OUTPUT_TOKENS", "1024")
	_, err := Load()
	require.NoError(t, err)
}

// A minimum of zero would admit an empty wallet, and a concurrency of zero is
// no limit at all to the gateway. Neither is accepted once the path is on.
func TestLoadOneBridgeNativeBillingRejectsOpenLimits(t *testing.T) {
	for name, env := range map[string][2]string{
		"zero minimum":     {"ONEBRIDGE_NATIVE_MINIMUM_BALANCE", "0"},
		"negative minimum": {"ONEBRIDGE_NATIVE_MINIMUM_BALANCE", "-1"},
		"absurd minimum":   {"ONEBRIDGE_NATIVE_MINIMUM_BALANCE", "1000001"},
		"zero concurrency": {"ONEBRIDGE_NATIVE_CONCURRENCY", "0"},
	} {
		t.Run(name, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
			t.Setenv(env[0], env[1])
			_, err := Load()
			require.ErrorContains(t, err, "onebridge.native_minimum_balance")

			// The same values are inert while the path is off.
			resetViperWithJWTSecret(t)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "false")
			t.Setenv(env[0], env[1])
			_, err = Load()
			require.NoError(t, err)
		})
	}
}

// The wallet is charged from a usage record task after the response. A queue
// that may discard tasks would let requests through unpaid.
func TestLoadOneBridgeNativeBillingNeedsEveryUsageRecord(t *testing.T) {
	for _, policy := range []string{UsageRecordOverflowPolicyDrop, UsageRecordOverflowPolicySample} {
		t.Run(policy, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv("GATEWAY_USAGE_RECORD_OVERFLOW_POLICY", policy)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
			_, err := Load()
			require.ErrorContains(t, err, "gateway.usage_record.overflow_policy")

			resetViperWithJWTSecret(t)
			t.Setenv("GATEWAY_USAGE_RECORD_OVERFLOW_POLICY", policy)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "false")
			_, err = Load()
			require.NoError(t, err)
		})
	}
	resetViperWithJWTSecret(t)
	t.Setenv("GATEWAY_USAGE_RECORD_OVERFLOW_POLICY", "Sync")
	t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
	_, err := Load()
	require.NoError(t, err)
}

// Simple mode never bills, and without the reservation nothing bounds what
// requests in flight together may cost. Neither goes with the native path.
func TestLoadOneBridgeNativeBillingNeedsBilling(t *testing.T) {
	for name, tc := range map[string]struct{ key, value, message string }{
		"simple mode":    {"RUN_MODE", "simple", "run_mode"},
		"no reservation": {"BILLING_INFLIGHT_RESERVATION_ENABLED", "false", "billing.inflight_reservation.enabled"},
	} {
		t.Run(name, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			t.Setenv(tc.key, tc.value)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "true")
			_, err := Load()
			require.ErrorContains(t, err, tc.message)

			resetViperWithJWTSecret(t)
			t.Setenv(tc.key, tc.value)
			t.Setenv("ONEBRIDGE_NATIVE_BILLING", "false")
			_, err = Load()
			require.NoError(t, err)
		})
	}
}
