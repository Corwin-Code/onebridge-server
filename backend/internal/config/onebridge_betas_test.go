package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Catalog routes hold back the betas that carry their own price unless the
// operator says otherwise.
func TestLoadOneBridgeBlockedAnthropicBetas(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, []string{"context-1m-", "fast-mode-"}, cfg.OneBridge.BlockedAnthropicBetas)

	resetViperWithJWTSecret(t)
	t.Setenv("ONEBRIDGE_BLOCKED_ANTHROPIC_BETAS", "fast-mode-,example-")
	cfg, err = Load()
	require.NoError(t, err)
	require.Equal(t, []string{"fast-mode-", "example-"}, cfg.OneBridge.BlockedAnthropicBetas)
}
