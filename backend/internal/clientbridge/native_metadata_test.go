package clientbridge

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponsesClientMetadata(t *testing.T) {
	const prompt = `"input":[{"role":"user", "content":"preserve  spaces"}],"prompt_cache_key":"same"`
	for _, item := range []string{`{"x-codex-session-id":"synthetic","client":"cli"}`, `{}`} {
		raw := []byte(`{"model":"demo","client_metadata":` + item + `,` + prompt + `}`)
		obj, err := decodeObject(raw)
		require.NoError(t, err)
		_, err = consumeClientMetadata("messages", obj, raw)
		require.Error(t, err)
		clean, err := consumeClientMetadata("responses", obj, raw)
		require.NoError(t, err)
		require.Equal(t, `{"model":"demo",`+prompt+`}`, string(clean))
		_, _, _, err = validateInputs("responses", obj)
		require.NoError(t, err)
	}
	for _, invalid := range []string{`null`, `123`, `"not a map"`, `[]`, `{"x":null}`, `{"x":{"a":1}}`, `{"a":"first","a":"again"}`, `{},"client_metadata":{}`} {
		raw := []byte(`{"client_metadata":` + invalid + `}`)
		obj, err := decodeObject(raw)
		if err == nil {
			_, err = consumeClientMetadata("responses", obj, raw)
		}
		require.Error(t, err, invalid)
	}
}
