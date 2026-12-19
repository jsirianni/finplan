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
	if !decodeReplacement(raw, &p) {
		return finance.Plan{}, fmt.Errorf("%w: send a complete plan with every field present exactly once and no null values", storage.ErrInvalid)
	}
	return p, nil
}

// Check the original keys before Unmarshal can fold case or merge duplicates.
func decodeReplacement[T any](raw json.RawMessage, dst *T) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	return completeValue(dec, reflect.TypeFor[T]()) && json.Unmarshal(raw, dst) == nil
}

// All keys must match exported field names exactly. Only pointer fields in
// partial edits can be omitted. Plans and preferences have no such fields.
// The typed decode checks scalar types and ranges.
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
		for field := range typ.Fields() {
			if !seen[field.Name] && field.Type.Kind() != reflect.Pointer {
				return false
			}
		}
		end, err := dec.Token()
		return err == nil && end == json.Delim('}')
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
