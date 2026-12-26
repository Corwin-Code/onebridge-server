package clientbridge

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAuthorizedOutputExactRounding(t *testing.T) {
	// A rounded gross minus a separately rounded delta would charge one
	// unit too much. Account for the cache writes in the original input band.
	tariff, err := ParseTariff([]byte(`[
		{"max_context_tokens_inclusive":4,"input_units_per_million":"1000000","output_units_per_million":"1000000"},
		{"input_units_per_million":"600000","output_units_per_million":"400000","cache_read_units_per_million":"100000","cache_write_units_per_million_by_ttl":{"5m":"700000","1h":"800000"}}
	]`))
	require.NoError(t, err)
	m := NewMeter(NativeRequest{Protocol: "responses", Model: "fixture", Tariff: tariff, Rules: NativeRules{CatalogVersion: 1}}, time.Now())
	require.NoError(t, m.JSON([]byte(`{"object":"response","id":"valid","model":"fixture","status":"completed",
	"usage":{"input_tokens":6,"output_tokens":2,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":2}}}`)))
	r, err := m.Receipt()
	require.NoError(t, err)
	// (1.2 + .2 + 1.4) + .8 = 3.6, vs 2.8 + .4 = 3.2.
	require.EqualValues(t, 4, r.RetailUnits)
	limited, saved, ok := r.authorized(tariff, 1)
	require.True(t, ok)
	require.EqualValues(t, 3, limited)
	// Without the cache the limited request costs 3.6 + .4 = 4.
	require.EqualValues(t, 1, saved)
	require.EqualValues(t, 2, *r.Metering.Output)
	require.EqualValues(t, 4, r.RetailUnits)
	delete(r.writes, "5m")
	_, _, ok = r.authorized(tariff, 1)
	require.False(t, ok)
}

func TestResponsesUnknownWritePrice(t *testing.T) {
	tariff, err := ParseTariff([]byte(`[{"input_units_per_million":"100000000","output_units_per_million":"200000000","cache_read_units_per_million":"10000000"}]`))
	require.NoError(t, err)
	for _, extra := range []string{
		`"cache_write_tokens":1`, `"cache_creation_tokens":1`, `"cache_write_input_tokens":1`, `"cache_creation_input_tokens":2`,
		`"cache_creation":{"ephemeral_5m_input_tokens":1}`,
		`"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":1}`,
	} {
		m := NewMeter(NativeRequest{Protocol: "responses", Model: "fixture", Tariff: tariff, Rules: NativeRules{NoCache: true}}, time.Now())
		require.NoError(t, m.JSON([]byte(`{"object":"response","id":"valid","model":"fixture","status":"completed","usage":{"input_tokens":8,"output_tokens":2,`+extra+`}}`)))
		_, err = m.Receipt()
		require.Error(t, err)
	}
}

func TestPrivateResponseQueueSequence(t *testing.T) {
	const queued = `{"type":"response.created","response":{"id":"one","model":"fixture","status":"queued","text":{"format":{"type":"text"}}}}`
	const begun = `{"type":"response.created","response":{"id":"one","model":"fixture","status":"in_progress"}}`
	const done = `{"type":"response.completed","response":{"object":"response","id":"one","model":"fixture","status":"completed","usage":{"input_tokens":8,"output_tokens":65,"input_tokens_details":{"cached_tokens":1}}}}`
	const audio = `{"type":"response.audio.done"}`
	const pending = `{"type":"response.queued","response":{"id":"one","model":"fixture","status":"queued"}}`
	tariff, err := ParseTariff([]byte(`[{"input_units_per_million":"100000000","output_units_per_million":"200000000","cache_read_units_per_million":"10000000"}]`))
	require.NoError(t, err)
	parse := func(events ...string) (*Receipt, error) {
		m := NewMeter(NativeRequest{Protocol: "responses", Model: "fixture", Tariff: tariff, Rules: NativeRules{PilotBinding: "fixture"}}, time.Now())
		for _, f := range events {
			if e := m.Event([]byte(f)); e != nil {
				return nil, e
			}
		}
		return m.Receipt()
	}
	r, err := parse(queued, pending, audio, begun, done, "[DONE]")
	require.NoError(t, err)
	require.EqualValues(t, 65, *r.Metering.Output)
	require.EqualValues(t, 13710, r.RetailUnits)
	for _, events := range [][]string{
		{begun, begun, done}, {queued, begun, begun, done}, {queued, begun, done, done},
		{queued, `{"type":"response.created","response":{"id":"two","model":"fixture","status":"in_progress"}}`, done},
		{queued, `{"type":"response.created","response":{"id":"one","model":"fixture","status":"in_progress","usage":{"input_tokens":1}}}`, done},
		{queued, `{"type":"response.queued","response_id":"two"}`, begun, done},
		{queued, `{"type":"response.queued","output":[{}]}`, begun, done},
		{queued, `{"type":"response.audio.done","delta":"event"}`, begun, done},
		{queued, `{"type":"response.function_call_arguments.delta","delta":"{}"}`, begun, done},
		{queued, `{"type":"response.output_text.delta","delta":"hello"}`, begun, done},
	} {
		_, err = parse(events...)
		require.Error(t, err)
	}
}
