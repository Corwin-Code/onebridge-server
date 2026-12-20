package clientbridge

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func chatMeter(t *testing.T, stream, include bool) *Meter {
	t.Helper()
	tariff, err := ParseTariff([]byte(`[{"max_context_tokens_inclusive":null,"input_units_per_million":"320000000","output_units_per_million":"1600000000","cache_read_units_per_million":"32000000"}]`))
	require.NoError(t, err)
	return NewMeter(NativeRequest{Model: "target", PublicModel: "public", Protocol: "responses", Stream: stream, IncludeUsage: include, Tariff: tariff, Rules: NativeRules{ChatCompletions: true, CatalogVersion: 1}}, time.Now())
}

func TestChatCompletionsMeter(t *testing.T) {
	const prefix = `{"object":"chat.completion","id":"one","model":"target","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"target"}}],"usage":`
	for _, usage := range []string{
		`{"prompt_tokens":10,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":4}}`,
		`{"prompt_tokens":10,"completion_tokens":1,"prompt_cache_hit_tokens":4,"prompt_cache_miss_tokens":6,"total_tokens":11}`,
		`{"prompt_tokens":10,"completion_tokens":1,"prompt_cache_miss_tokens":6,"cache_read_input_tokens":4}`,
	} {
		m := chatMeter(t, false, false)
		data := []byte(prefix + usage + "}")
		require.NoError(t, m.JSON(data))
		r, err := m.Receipt()
		require.NoError(t, err)
		require.EqualValues(t, 3648, r.RetailUnits)
		public, err := m.PublicPayload(data)
		require.NoError(t, err)
		require.Contains(t, string(public), `"model":"public"`)
		require.Contains(t, string(public), `"content":"target"`)
	}
	for _, usage := range []string{
		`null`, `{}`, `{"prompt_tokens":10}`,
		`{"prompt_tokens":10,"completion_tokens":-1}`,
		`{"prompt_tokens":10,"completion_tokens":1,"total_tokens":10}`,
		`{"prompt_tokens":10,"prompt_tokens":1,"completion_tokens":1}`,
		`{"prompt_tokens":10,"completion_tokens":1,"prompt_cache_hit_tokens":11}`,
		`{"prompt_tokens":10,"completion_tokens":1,"prompt_cache_miss_tokens":-1}`,
		`{"prompt_tokens":10,"completion_tokens":1,"prompt_cache_hit_tokens":3,"prompt_cache_miss_tokens":6}`,
		`{"prompt_tokens":10,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":4},"cache_read_input_tokens":3}`,
	} {
		m := chatMeter(t, false, false)
		require.Error(t, m.JSON([]byte(prefix+usage+"}")), usage)
		_, err := m.Receipt()
		require.Error(t, err)
	}
}

func TestChatCompletionsStream(t *testing.T) {
	const prefix = `{"object":"chat.completion.chunk","id":"one","model":"target",`
	finish := []byte(prefix + `"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
	usage := []byte(prefix + `"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":1}}`)
	done := []byte("[DONE]")
	for _, include := range []bool{false, true} {
		m := chatMeter(t, true, include)
		require.NoError(t, m.Event(finish))
		require.NoError(t, m.Event(usage))
		_, err := m.Receipt()
		require.Error(t, err, "a truncated stream is not final")
		payload, err := m.PublicPayload(usage)
		require.NoError(t, err)
		require.Equal(t, include, len(payload) > 0)
		require.NoError(t, m.Event(done))
		r, err := m.Receipt()
		require.NoError(t, err)
		require.EqualValues(t, 4800, r.RetailUnits)
		require.Error(t, m.Event(done))
	}
	for _, events := range [][][]byte{
		{usage}, {finish, done}, {finish, finish}, {finish, usage, usage},
		{finish, []byte(`{"object":"chat.completion.chunk","id":"two","model":"target","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":1}}`)},
		{[]byte(`{"object":"chat.completion.chunk","id":"one","model":"other","choices":[{"finish_reason":"stop"}]}`)},
	} {
		m := chatMeter(t, true, false)
		for _, event := range events[:len(events)-1] {
			require.NoError(t, m.Event(event))
		}
		require.Error(t, m.Event(events[len(events)-1]))
	}
}
