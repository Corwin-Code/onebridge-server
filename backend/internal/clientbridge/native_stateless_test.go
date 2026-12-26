package clientbridge

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The hold is sized from the bytes of the request. History has to travel in
// the request for that bound to mean anything, so a reference to an item the
// supplier keeps is refused in every form the protocol allows.
func TestResponsesHistoryTravelsInTheRequest(t *testing.T) {
	check := func(input string) error {
		obj, err := decodeObject([]byte(`{"model":"demo","input":` + input + `}`))
		require.NoError(t, err)
		_, _, err = validateInputs(obj)
		return err
	}
	for _, input := range []string{
		`"hello"`,
		`[]`,
		`[{"role":"user","content":"hello"}]`,
		`[{"role":"assistant","id":"msg_1","content":[{"type":"output_text","text":"kept"}]}]`,
		`[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"kept"}]}]`,
		`[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"opaque"}]`,
		`[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"run","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"done"}]`,
	} {
		require.NoError(t, check(input), input)
	}
	for _, input := range []string{
		`[{"type":"item_reference","id":"msg_1"}]`,
		`[{"id":"msg_1"}]`,
		`[{"type":null,"id":"msg_1"}]`,
		`[{"type":"","id":"msg_1"}]`,
		`[{"id":"msg_1","role":"assistant"}]`,
		`[{"id":"msg_1","role":"assistant","content":null}]`,
		`[{"id":"msg_1","role":null,"content":"hello"}]`,
		`[{"role":"user","content":"hello"},{"id":"msg_1"}]`,
		`[{"role":"user","content":[{"type":"item_reference","id":"msg_1"}]}]`,
		`["hello"]`,
		`[null]`,
		`[["nested"]]`,
	} {
		require.EqualError(t, check(input), "unsupported_budget_profile", input)
	}
}

// The prepaid path speaks the Responses protocol only. A field of the messages
// protocol is one it has no rule for.
func TestPrepaidRequestsAreResponses(t *testing.T) {
	for _, body := range []string{
		`{"model":"demo","max_tokens":8,"messages":[{"role":"user","content":"hello"}]}`,
		`{"model":"demo","input":"hello","thinking":{"type":"adaptive"}}`,
		`{"model":"demo","input":"hello","system":"be brief"}`,
		`{"model":"demo","input":"hello","tools":[{"name":"run","input_schema":{}}]}`,
	} {
		obj, err := decodeObject([]byte(body))
		require.NoError(t, err)
		_, _, err = validateInputs(obj)
		require.EqualError(t, err, "unsupported_budget_profile", body)
	}
}
