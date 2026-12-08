package host_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"testing"
)

const jobID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type object = map[string]any

// absent leaves a field out in with().
var absent = &struct{}{}

// check reads a message as a worker does: decode, then validate. nil means Python would accept it.
func check[T any, P interface {
	*T
	Validate() error
}](raw string) error {
	var v T
	if err := json.Unmarshal([]byte(raw), P(&v)); err != nil {
		return err
	}
	return P(&v).Validate()
}

// dump decodes and validates a message and returns what Go writes back, as a JSON object.
func dump[T any, P interface {
	*T
	Validate() error
}](t *testing.T, raw string) object {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(raw), P(&v)); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if err := P(&v).Validate(); err != nil {
		t.Fatalf("validate %s: %v", raw, err)
	}
	data, err := json.Marshal(P(&v))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out object
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("marshal wrote %s: %v", data, err)
	}
	return out
}

// with is the JSON of base with fields changed (name, value, name, value, ...); absent removes one.
func with(base object, changes ...any) string {
	merged := object{}
	for k, v := range base {
		merged[k] = v
	}
	for i := 0; i < len(changes); i += 2 {
		name := changes[i].(string)
		if changes[i+1] == absent {
			delete(merged, name)
		} else {
			merged[name] = changes[i+1]
		}
	}
	data, err := json.Marshal(merged)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func list(values ...any) []any { return append([]any{}, values...) } // never nil: Python writes [] for an empty list

// key32 is the tests' key helper (tests/mesh_standin.py): a base64 key of 32 bytes.
func key32(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func jsonEqual(t *testing.T, where string, got, want any) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	var gv, wv any
	_ = json.Unmarshal(g, &gv)
	_ = json.Unmarshal(w, &wv)
	if !reflect.DeepEqual(gv, wv) {
		t.Errorf("%s = %s, want %s", where, g, w)
	}
}
