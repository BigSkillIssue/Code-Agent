package wire_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// probe is one value for one field of an otherwise valid message (the model's full example), and
// whether Python's schema allows it.
type probe struct {
	name  string
	value any
	ok    bool
}

// leaf is the schema node of a field's value: the non-null branch of an optional field.
func leaf(p object) object {
	if anyOf, ok := p["anyOf"].([]any); ok {
		for _, b := range anyOf {
			if b.(object)["type"] != "null" {
				return b.(object)
			}
		}
	}
	return p
}

func number(p object, key string) (float64, bool) {
	v, ok := p[key].(float64)
	return v, ok
}

// lengthProbes: lengths count Unicode code points, as pydantic does ("é" is two bytes in UTF-8).
func lengthProbes(p object) []probe {
	var out []probe
	if n, ok := number(p, "maxLength"); ok {
		out = append(out,
			probe{fmt.Sprintf("%v code points", n), strings.Repeat("é", int(n)), true},
			probe{fmt.Sprintf("%v code points", n+1), strings.Repeat("é", int(n)+1), false})
	}
	if n, ok := number(p, "minLength"); ok && n > 0 {
		out = append(out,
			probe{fmt.Sprintf("%v code points", n), strings.Repeat("é", int(n)), true},
			probe{fmt.Sprintf("%v code points", n-1), strings.Repeat("é", int(n)-1), false})
	}
	return out
}

func integerProbes(p object) []probe {
	var out []probe
	if n, ok := number(p, "minimum"); ok {
		out = append(out, probe{fmt.Sprintf("%v", int64(n)), int64(n), true},
			probe{fmt.Sprintf("%v", int64(n)-1), int64(n) - 1, false})
	}
	if n, ok := number(p, "maximum"); ok {
		out = append(out, probe{fmt.Sprintf("%v", int64(n)), int64(n), true},
			probe{fmt.Sprintf("%v", int64(n)+1), int64(n) + 1, false})
	}
	return out
}

func floatProbes(p object) []probe {
	var out []probe
	if n, ok := number(p, "minimum"); ok {
		out = append(out, probe{fmt.Sprint(n), n, true}, probe{fmt.Sprint(n - 0.5), n - 0.5, false})
	}
	if n, ok := number(p, "maximum"); ok {
		out = append(out, probe{fmt.Sprint(n), n, true}, probe{fmt.Sprint(n + 0.5), n + 0.5, false})
	}
	if n, ok := number(p, "exclusiveMinimum"); ok {
		out = append(out, probe{fmt.Sprint(n), n, false}, probe{fmt.Sprint(n + 0.25), n + 0.25, true})
	}
	return out
}

func listProbes(p object) []probe {
	items, _ := p["items"].(object)
	if len(items) != 1 || items["type"] != "string" {
		return nil // lists of models or of Literals: covered by the examples
	}
	list := func(n int) []string { return strings.Split(strings.Repeat("x", n), "") }
	var out []probe
	if n, ok := number(p, "maxItems"); ok {
		out = append(out, probe{fmt.Sprintf("%v items", n), list(int(n)), true},
			probe{fmt.Sprintf("%v items", n+1), list(int(n) + 1), false})
	}
	if n, ok := number(p, "minItems"); ok && n > 0 {
		out = append(out, probe{fmt.Sprintf("%v items", n-1), list(int(n) - 1), false})
	}
	return out
}

// probesFor derives the limit probes of one field from its schema. Strings and lists that a Python
// validator checks as well (keys, addresses, names) are left to the examples and the package tests.
func probesFor(p object, checked bool, base any) []probe {
	p = leaf(p)
	switch p["type"] {
	case "string":
		if _, ok := p["pattern"]; ok {
			text, _ := base.(string)
			if text == "" {
				return nil
			}
			// Python's pattern ends in `$`, which in Go matches only at the very end: a final line
			// break must be refused (it would end up in a file or a command line).
			return []probe{{"final line break", text + "\n", false}}
		}
		if checked {
			return nil
		}
		return lengthProbes(p)
	case "integer":
		return integerProbes(p)
	case "number":
		return floatProbes(p)
	case "array":
		if checked {
			return nil
		}
		return listProbes(p)
	}
	return nil
}

// checkedFields are the fields a Python validator looks at besides the schema.
func checkedFields(s object) map[string]bool {
	out := map[string]bool{}
	validators, _ := s["x-validators"].([]any)
	for _, v := range validators {
		for _, f := range v.(object)["fields"].([]any) {
			out[f.(string)] = true
		}
	}
	return out
}

// TestLimitsOfEveryField sets each field of the full example to a value just inside and just outside
// its schema limits: lengths (in code points), ranges, list sizes, and a pattern with a final "\n".
func TestLimitsOfEveryField(t *testing.T) {
	probes := 0
	for _, m := range models {
		s := schemaOf(t, m)
		full := examplesOf(t, m).Valid[0].Input
		checked := checkedFields(s)
		for name, p := range properties(s) {
			for _, pr := range probesFor(p, checked[name], full[name]) {
				probes++
				input := clone(full)
				input[name] = pr.value
				_, err := decode(m.typ, mustJSON(t, input))
				if pr.ok && err != nil {
					t.Errorf("%s.%s = %s: refused, Python allows it: %v", m, name, pr.name, err)
				}
				if !pr.ok && err == nil {
					t.Errorf("%s.%s = %s: accepted, Python refuses it", m, name, pr.name)
				}
			}
		}
	}
	if probes < 100 {
		t.Errorf("only %d probes: the schemas were not read", probes)
	}
}

// TestPatternsCompileInGo: every schema pattern is valid RE2 (no lookahead; DOMAIN's length check is
// a separate check in Go) and matches the value of the full example.
func TestPatternsCompileInGo(t *testing.T) {
	for _, m := range models {
		full := examplesOf(t, m).Valid[0].Input
		for name, p := range properties(schemaOf(t, m)) {
			pattern, ok := leaf(p)["pattern"].(string)
			if !ok {
				continue
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				t.Errorf("%s.%s: %q is not RE2: %v", m, name, pattern, err)
				continue
			}
			if text, ok := full[name].(string); ok && !re.MatchString(text) {
				t.Errorf("%s.%s: example %q does not match %q", m, name, text, pattern)
			}
		}
	}
}
