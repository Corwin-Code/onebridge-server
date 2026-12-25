package clientbridge

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The V1 contract lets a Messages request think in three modes. A fixed budget
// raises the floor of the output cap; the other two leave the cap alone.
func TestMessagesThinkingModes(t *testing.T) {
	check := func(protocol, thinking string) (int64, error) {
		obj, err := decodeObject([]byte(`{"model":"demo","max_tokens":4096,"messages":[{"role":"user","content":"hello"}],"thinking":` + thinking + `}`))
		require.NoError(t, err)
		_, budget, _, err := validateInputs(protocol, obj)
		return budget, err
	}
	for thinking, want := range map[string]int64{
		`{"type":"adaptive"}`:                                  0,
		`{"type":"adaptive","display":"summarized"}`:           0,
		`{"type":"disabled"}`:                                  0,
		`{"type":"enabled","budget_tokens":1024}`:              1024,
		`{"type":"enabled","budget_tokens":31999}`:             31999,
		`{"type":"enabled","budget_tokens":2048,"display":""}`: 2048,
	} {
		budget, err := check("messages", thinking)
		require.NoError(t, err, thinking)
		require.Equal(t, want, budget, thinking)
	}
	for _, thinking := range []string{
		`{"type":"adaptive","budget_tokens":4096}`,
		`{"type":"adaptive","budget_tokens":0}`,
		`{"type":"enabled"}`,
		`{"type":"enabled","budget_tokens":null}`,
		`{"type":"enabled","budget_tokens":1023}`,
		`{"type":"Adaptive"}`,
		`{"type":"auto"}`,
		`{"type":""}`,
		`{}`,
	} {
		_, err := check("messages", thinking)
		require.EqualError(t, err, "unsupported_budget_profile", thinking)
	}
	for _, thinking := range []string{`"adaptive"`, `true`, `[{"type":"adaptive"}]`, `{"type":1}`, `{"type":"enabled","budget_tokens":"1024"}`} {
		_, err := check("messages", thinking)
		require.EqualError(t, err, "invalid_thinking", thinking)
	}
	// Responses requests carry their reasoning settings in another field.
	_, err := check("responses", `{"type":"adaptive"}`)
	require.EqualError(t, err, "unsupported_budget_profile")
}
