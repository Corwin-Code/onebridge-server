package clientbridge

import (
	"bytes"
	"encoding/json"
	"io"
)

// Walk every object before re-encoding the top-level request. Conflicting nested
// keys can otherwise have different meanings to the admission and upstream decoders.
func uniqueKeys(d *json.Decoder, depth int) error {
	if depth > 128 {
		return fault(422, "unsupported_budget_profile")
	}
	token, e := d.Token()
	if e != nil {
		return fault(422, "invalid_request")
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	if delimiter != '{' && delimiter != '[' {
		return fault(422, "invalid_request")
	}
	keys := map[string]struct{}{}
	for d.More() {
		if delimiter == '{' {
			k, e := d.Token()
			if e != nil {
				return fault(422, "invalid_request")
			}
			name, ok := k.(string)
			if !ok {
				return fault(422, "invalid_request")
			}
			if _, exists := keys[name]; exists {
				return fault(422, "ambiguous_request")
			}
			keys[name] = struct{}{}
		}
		if e := uniqueKeys(d, depth+1); e != nil {
			return e
		}
	}
	_, e = d.Token()
	if e != nil {
		return fault(422, "invalid_request")
	}
	return nil
}
func decodeObject(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := uniqueKeys(d, 0); e != nil {
		return nil, e
	}
	var obj map[string]json.RawMessage
	if d.Decode(new(any)) != io.EOF || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, fault(422, "invalid_request")
	}
	return obj, nil
}
