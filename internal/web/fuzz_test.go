package web

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"finplan/internal/finance"
)

func FuzzReplacementJSON(f *testing.F) {
	seed, err := json.Marshal(finance.Default(2026))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add([]byte("null"))
	f.Add([]byte("{}"))
	f.Add(seed[:len(seed)-1])
	f.Add(bytes.Replace(seed, []byte(`"Age":32`), []byte(`"Age":null`), 1))
	f.Add(bytes.Replace(seed, []byte(`"Age":32`), []byte(`"Age":32,"Age":33`), 1))
	f.Fuzz(func(t *testing.T, raw []byte) {
		p, err := replacementPlan(raw)
		if err != nil {
			if bytes.Equal(raw, seed) {
				t.Fatal(err)
			}
			return
		}
		if !json.Valid(raw) {
			t.Fatal("accepted malformed JSON")
		}
		encoded, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		again, err := replacementPlan(encoded)
		if err != nil || !reflect.DeepEqual(p, again) {
			t.Fatalf("replacement changed on round trip: %v", err)
		}
		p.People = nil // A null list cannot replace a required array.
		nullList, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, invalid := range [][]byte{
			nullList,
			bytes.Replace(encoded, []byte(`"Name":`), []byte(`"Name":"duplicate","Name":`), 1),
			bytes.Replace(encoded, []byte(`"Name":`), []byte(`"Unknown":`), 1),
			append(encoded, ' ', '{', '}'),
		} {
			if _, err := replacementPlan(invalid); err == nil {
				t.Fatalf("accepted malformed replacement: %s", invalid)
			}
		}
	})
}
