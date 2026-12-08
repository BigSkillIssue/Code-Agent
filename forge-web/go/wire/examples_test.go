package wire_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// examples is one file of forge-web/contracts/examples: what Python accepts (with its dump) and what
// it refuses. The first valid example names every field.
type examples struct {
	Model   string        `json:"model"`
	Valid   []validCase   `json:"valid"`
	Invalid []invalidCase `json:"invalid"`
}

type validCase struct {
	Why   string `json:"why"`
	Input object `json:"input"`
	Dump  object `json:"dump"`
}

type invalidCase struct {
	Why   string `json:"why"`
	Input object `json:"input"`
}

func examplesOf(t *testing.T, m model) examples {
	t.Helper()
	raw := readJSON(t, "examples/"+m.group+"/"+m.name+".json")
	var out examples
	data, _ := json.Marshal(raw)
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("examples of %s: %v", m, err)
	}
	if out.Model != m.name || len(out.Valid) == 0 || len(out.Invalid) == 0 {
		t.Fatalf("examples of %s: model %q, %d valid, %d invalid", m, out.Model, len(out.Valid), len(out.Invalid))
	}
	return out
}

// decode reads JSON into a new value of the type and validates it, as a worker reads a message.
func decode(typ reflect.Type, raw []byte) (any, error) {
	ptr := reflect.New(typ).Interface()
	if err := json.Unmarshal(raw, ptr); err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}
	v, ok := ptr.(wire.Validator)
	if !ok {
		return nil, errors.New("no Validate() error")
	}
	if err := v.Validate(); err != nil {
		return nil, fmt.Errorf("validate: %w", err)
	}
	return ptr, nil
}

// roundTrip decodes and validates, then writes the value again and reads that back as a JSON object.
func roundTrip(typ reflect.Type, raw []byte) (object, error) {
	ptr, err := decode(typ, raw)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(ptr)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	var out object
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("marshal wrote no object: %s", data)
	}
	return out, nil
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// clone deep-copies a JSON object, so a test can change a field of an example.
func clone(o object) object {
	data, _ := json.Marshal(o)
	var out object
	_ = json.Unmarshal(data, &out)
	return out
}

// TestValidExamples: Go accepts what Python accepts and writes what Python writes (compared as JSON
// values: 1800 and 1800.0 are the same number), from the input and again from Python's own dump.
func TestValidExamples(t *testing.T) {
	for _, m := range models {
		for _, c := range examplesOf(t, m).Valid {
			for _, source := range []struct {
				name string
				data object
			}{{"input", c.Input}, {"dump", c.Dump}} {
				got, err := roundTrip(m.typ, mustJSON(t, source.data))
				if err != nil {
					t.Errorf("%s %q (%s): %v", m, c.Why, source.name, err)
					continue
				}
				if !reflect.DeepEqual(got, c.Dump) {
					t.Errorf("%s %q (%s):\n got %s\nwant %s", m, c.Why, source.name, mustJSON(t, got), mustJSON(t, c.Dump))
				}
			}
		}
	}
}

// TestInvalidExamples: Go refuses (when decoding or validating) what Python refuses.
func TestInvalidExamples(t *testing.T) {
	for _, m := range models {
		for _, c := range examplesOf(t, m).Invalid {
			if _, err := decode(m.typ, mustJSON(t, c.Input)); err == nil {
				t.Errorf("%s accepts %q: %s", m, c.Why, mustJSON(t, c.Input))
			}
		}
	}
}

// TestRequiredFieldsMustBeSent leaves each required field out of the full example in turn.
func TestRequiredFieldsMustBeSent(t *testing.T) {
	for _, m := range models {
		s := schemaOf(t, m)
		full := examplesOf(t, m).Valid[0].Input
		for name := range requiredOf(s) {
			if _, ok := properties(s)[name]["default"]; ok {
				t.Errorf("%s.%s is required and has a default", m, name)
			}
			input := clone(full)
			delete(input, name)
			if _, err := decode(m.typ, mustJSON(t, input)); err == nil {
				t.Errorf("%s accepts a message without the required %s", m, name)
			}
		}
	}
}

// TestDefaultsAreTheSchemas: a field that was not sent has the schema's default after decoding.
func TestDefaultsAreTheSchemas(t *testing.T) {
	for _, m := range models {
		props := properties(schemaOf(t, m))
		for _, c := range examplesOf(t, m).Valid {
			got, err := roundTrip(m.typ, mustJSON(t, c.Input))
			if err != nil {
				continue // TestValidExamples reports it
			}
			for name, p := range props {
				want, hasDefault := p["default"]
				if _, sent := c.Input[name]; sent || !hasDefault {
					continue
				}
				if !reflect.DeepEqual(got[name], want) {
					t.Errorf("%s %q: %s = %s, default %s", m, c.Why, name, mustJSON(t, got[name]), mustJSON(t, want))
				}
			}
		}
	}
}

// TestZeroValuesWriteEveryField: even a zero value writes every field, lists as [], dicts as {}
// and optional values as null (Python never leaves a field out and never sends null for a list).
func TestZeroValuesWriteEveryField(t *testing.T) {
	for _, m := range models {
		data, err := json.Marshal(reflect.New(m.typ).Interface())
		if err != nil {
			t.Errorf("%s: marshal the zero value: %v", m, err)
			continue
		}
		var got object
		if err := json.Unmarshal(data, &got); err != nil {
			t.Errorf("%s: %s is no object", m, data)
			continue
		}
		for name, p := range properties(schemaOf(t, m)) {
			value, present := got[name]
			if !present {
				t.Errorf("%s: the zero value leaves out %s: %s", m, name, data)
				continue
			}
			_, optional := p["anyOf"]
			switch {
			case optional && p["default"] == nil && value != nil:
				t.Errorf("%s.%s: zero value %s, want null", m, name, mustJSON(t, value))
			case p["type"] == "array" && reflect.TypeOf(value) != reflect.TypeFor[[]any]():
				t.Errorf("%s.%s: zero value %s, want []", m, name, mustJSON(t, value))
			case p["type"] == "object" && reflect.TypeOf(value) != reflect.TypeFor[object]():
				t.Errorf("%s.%s: zero value %s, want {}", m, name, mustJSON(t, value))
			}
		}
	}
}
