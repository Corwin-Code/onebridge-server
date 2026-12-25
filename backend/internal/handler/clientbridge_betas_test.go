package handler

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSuppliedBetas(t *testing.T) {
	blocked := betaPrefixes([]string{" Context-1M- ", "", "fast-mode-"})
	require.Equal(t, []string{"context-1m-", "fast-mode-"}, blocked)
	for _, tc := range []struct {
		name string
		sent []string
		want string
	}{
		{"nothing sent", nil, ""},
		{"kept as sent", []string{"claude-code-20250219,interleaved-thinking-2025-05-14"}, "claude-code-20250219,interleaved-thinking-2025-05-14"},
		{"blocked name between others", []string{"claude-code-20250219, context-1m-2025-08-07 ,fine-grained-tool-streaming-2025-05-14"}, "claude-code-20250219,fine-grained-tool-streaming-2025-05-14"},
		{"blocked name on a later line", []string{"claude-code-20250219", "fast-mode-2026-02-01", "oauth-2025-04-20"}, "claude-code-20250219,oauth-2025-04-20"},
		{"letter case", []string{"CONTEXT-1M-2025-08-07,Fast-Mode-2026-02-01"}, ""},
		{"prefix inside a longer name", []string{"not-context-1m-2025,prefast-mode-1"}, "not-context-1m-2025,prefast-mode-1"},
		{"empty names", []string{" , ,", ""}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, suppliedBetas(tc.sent, blocked))
		})
	}
	// An operator who clears the list sends every name on. An empty entry is
	// not a prefix of everything.
	for _, none := range [][]string{nil, {}, {"", "  "}} {
		require.Equal(t, "context-1m-2025-08-07,claude-code-20250219",
			suppliedBetas([]string{"context-1m-2025-08-07", "claude-code-20250219"}, betaPrefixes(none)))
	}
}
