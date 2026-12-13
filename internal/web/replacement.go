package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

// A saved snapshot has no optional fields. Check presence before decoding
// into Go values, where missing or null scalars would look like zeroes.
// Preview requests continue to use the ordinary plan decoder.
func replacementPlan(raw json.RawMessage) (finance.Plan, error) {
	var p finance.Plan
	dec := json.NewDecoder(bytes.NewReader(raw))
	if !completeValue(dec, reflect.TypeFor[finance.Plan]()) || json.Unmarshal(raw, &p) != nil {
		return finance.Plan{}, fmt.Errorf("%w: send a complete plan with every field present exactly once and no null values", storage.ErrInvalid)
	}
	return p, nil
}

// Plan and its children use their exported Go field names as JSON keys.
// Walk only the expected shape. The typed decode checks scalar types and ranges.
func completeValue(dec *json.Decoder, typ reflect.Type) bool {
	tok, err := dec.Token()
	if err != nil || tok == nil {
		return false
	}
	switch typ.Kind() {
	case reflect.Struct:
		if tok != json.Delim('{') {
			return false
		}
		seen := make(map[string]bool, typ.NumField())
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			field, ok := typ.FieldByName(name)
			if !ok || !field.IsExported() || !completeValue(dec, field.Type) {
				return false
			}
			seen[name] = true
		}
		end, err := dec.Token()
		return err == nil && end == json.Delim('}') && len(seen) == typ.NumField()
	case reflect.Slice:
		if tok != json.Delim('[') {
			return false
		}
		for dec.More() {
			if !completeValue(dec, typ.Elem()) {
				return false
			}
		}
		end, err := dec.Token()
		return err == nil && end == json.Delim(']')
	default:
		_, delim := tok.(json.Delim)
		return !delim
	}
}
