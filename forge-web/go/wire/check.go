package wire

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Validator is a wire type that checks everything Python's pydantic model checks, so a worker can refuse
// a message before acting on it and check its own answer before sending it (the server would answer 422).
type Validator interface {
	Validate() error
}

// Extra says what decoding does with a field the type does not have, as pydantic's `extra` setting.
type Extra int

const (
	// IgnoreExtra drops unknown fields (pydantic's default), so an older worker reads a newer server.
	IgnoreExtra Extra = iota
	// ForbidExtra refuses them (extra="forbid"): used where a value ends up in a root-owned file.
	ForbidExtra
)

// Decode reads a JSON object into dst the way pydantic reads a model: fields not sent keep the value in
// defaults, a field tagged `wire:"required"` must be sent, and null is refused unless the field is a
// pointer (Python's `X | None`). Names are matched exactly, because encoding/json would also take "OK"
// for "ok", which Python ignores. Types with their own UnmarshalJSON call it with their defaults.
func Decode[T any](data []byte, dst *T, defaults T, extra Extra) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return errors.New("not a JSON object")
	}
	value := defaults
	rv := reflect.ValueOf(&value).Elem()
	if rv.Kind() != reflect.Struct {
		return fmt.Errorf("decode into %s: not a struct", rv.Type())
	}
	known := map[string]bool{}
	for i := range rv.NumField() {
		f := rv.Type().Field(i)
		name := jsonName(f)
		if name == "" {
			continue
		}
		known[name] = true
		raw, sent := fields[name]
		if !sent {
			if f.Tag.Get("wire") == "required" {
				return fmt.Errorf("%s is required", name)
			}
			continue
		}
		if err := nullFree(raw, f.Type); err != nil {
			return fmt.Errorf("%s%w", name, err)
		}
		if err := json.Unmarshal(raw, rv.Field(i).Addr().Interface()); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if extra == ForbidExtra {
		for name := range fields {
			if !known[name] {
				return fmt.Errorf("unknown field %q", name)
			}
		}
	}
	*dst = value
	return nil
}

// errNull is a null where the Go type has no room for one.
var errNull = errors.New(" must not be null")

// nullFree finds a null that Python refuses but encoding/json would take silently: in a field that is no
// pointer (`X | None`), and in the elements of a list or the values of a dict (Python's list[str] refuses
// [null], encoding/json makes it ""). It looks into lists and dicts at any depth; a nested model checks
// its own fields when it decodes. A value of the wrong type is left for the decoder to refuse.
func nullFree(raw json.RawMessage, t reflect.Type) error {
	if string(bytes.TrimSpace(raw)) == "null" {
		if t.Kind() == reflect.Pointer {
			return nil
		}
		return errNull
	}
	switch t.Kind() {
	case reflect.Pointer:
		return nullFree(raw, t.Elem())
	case reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return nil
		}
		for i, item := range items {
			if err := nullFree(item, t.Elem()); err != nil {
				return fmt.Errorf("[%d]%w", i, err)
			}
		}
	case reflect.Map:
		var items map[string]json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return nil
		}
		for _, item := range items {
			// The key is left out of the message: it may be a value sent in the wrong place.
			if err := nullFree(item, t.Elem()); err != nil {
				return fmt.Errorf("{}%w", err)
			}
		}
	}
	return nil
}

// Encode writes a struct as a JSON object with every field, as pydantic's model_dump_json does: nil
// slices as [] and nil maps as {} (Python never sends null for a list), nil pointers as null.
func Encode(v any) ([]byte, error) {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return []byte("null"), nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return nil, fmt.Errorf("encode %s: not a struct", rv.Type())
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	for i := range rv.NumField() {
		name := jsonName(rv.Type().Field(i))
		if name == "" {
			continue
		}
		data, err := json.Marshal(present(rv.Field(i)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		key, _ := json.Marshal(name)
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(data)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// present is the value to write for a field: an empty list or dict instead of a nil one.
func present(v reflect.Value) any {
	switch {
	case v.Kind() == reflect.Slice && v.IsNil():
		return reflect.MakeSlice(v.Type(), 0, 0).Interface()
	case v.Kind() == reflect.Map && v.IsNil():
		return reflect.MakeMap(v.Type()).Interface()
	case v.Kind() == reflect.Pointer && !v.IsNil() && v.Elem().Kind() == reflect.Slice && v.Elem().IsNil():
		// A set optional list (`check_build=[]`) means something else than None: keep it a list.
		return reflect.MakeSlice(v.Elem().Type(), 0, 0).Interface()
	}
	return v.Interface()
}

// jsonName is a struct field's name on the wire ("" for a field that is not sent).
func jsonName(f reflect.StructField) string {
	if !f.IsExported() {
		return ""
	}
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "-" {
		return ""
	}
	return name
}

// Field prefixes the error of a nested value with the field it sits in (nil stays nil).
func Field(name string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", name, err)
}

// Match checks a value against a schema pattern. Go's `$` matches only at the very end, so a final line
// break is refused (pydantic's pattern engine refuses it too, Python's re.match would not).
func Match(field, value string, re *regexp.Regexp) error {
	if !re.MatchString(value) {
		return fmt.Errorf("%s does not match %s", field, re)
	}
	return nil
}

// MaxLen checks a string's length in Unicode code points, as pydantic counts (not in UTF-8 bytes).
func MaxLen(field, value string, most int) error {
	return LenBetween(field, value, 0, most)
}

// LenBetween checks that a string has least..most code points.
func LenBetween(field, value string, least, most int) error {
	if n := utf8.RuneCountInString(value); n < least || n > most {
		return fmt.Errorf("%s has %d characters, allowed are %d to %d", field, n, least, most)
	}
	return nil
}

// Items checks that a list (or dict) has least..most entries.
func Items(field string, n, least, most int) error {
	if n < least || n > most {
		return fmt.Errorf("%s has %d entries, allowed are %d to %d", field, n, least, most)
	}
	return nil
}

// Between checks least <= v <= most (pydantic's ge and le); a NaN is never between.
func Between[N int | int64 | float64](field string, v, least, most N) error {
	if !(v >= least && v <= most) {
		return fmt.Errorf("%s is %v, allowed are %v to %v", field, v, least, most)
	}
	return nil
}

// AtLeast checks v >= least (pydantic's ge without le); floats must also be finite, since JSON cannot
// carry an infinity.
func AtLeast[N int | int64 | float64](field string, v, least N) error {
	if !(v >= least) || math.IsInf(float64(v), 1) {
		return fmt.Errorf("%s is %v, it must be at least %v", field, v, least)
	}
	return nil
}

// Positive checks 0 < v <= most (pydantic's gt=0 and le), as for time limits in seconds.
func Positive(field string, v, most float64) error {
	if !(v > 0 && v <= most) {
		return fmt.Errorf("%s is %v, it must be above 0 and at most %v", field, v, most)
	}
	return nil
}

// OneOf checks that a value is one of a Literal's values.
func OneOf[T ~string](field string, v T, values []T) error {
	if !slices.Contains(values, v) {
		return fmt.Errorf("%s %q is not one of %v", field, string(v), values)
	}
	return nil
}

// domain is DOMAIN of forge_hostworker.wire without its lookahead `(?=.{4,253}$)`, which RE2 does not
// have: PlainDomain checks the length on its own.
var domain = regexp.MustCompile(`^([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?:[a-z]{2,63}|xn--[a-z0-9-]{1,59})$`)

// PlainDomain says whether a value is a customer's domain in its plain form (lower case, no final dot).
// Stricter than Python's DOMAIN.match, which lets a final line break through.
func PlainDomain(value string) bool {
	return len(value) >= 4 && len(value) <= 253 && domain.MatchString(value)
}

// Key32 says whether a key is 32 bytes of standard base64 with padding (X25519, and WireGuard's own).
// Go's decoder skips line breaks, Python's b64decode(validate=True) refuses them, so every character is
// checked first. Strict() also refuses non-zero padding bits, which Python lets through: stricter, and
// harmless, since `wg pubkey` and the server write canonical keys.
func Key32(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '+' || c == '/' || c == '=') {
			return false
		}
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(value)
	return err == nil && len(raw) == 32
}

// EndpointOK says whether a value is `IPv4:PORT`, `[IPv6]:PORT` or `name.domain:PORT`, with a port of
// 1..65535 and only printable ASCII without spaces: it ends up in a file wg-quick reads as root.
func EndpointOK(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	colon := strings.LastIndexByte(value, ':')
	if colon < 0 {
		return false
	}
	host, port := value[:colon], value[colon+1:]
	if !asciiDigits(port) {
		return false
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return false
	}
	bracketed := strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]")
	if strings.Contains(host, ":") && !bracketed {
		return false
	}
	// strings.Trim as Python's str.strip("[]"): every bracket at either end goes.
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return !bracketed && PlainDomain(host)
	}
	if addr.Zone() != "" {
		// Stricter than Python, on purpose: ipaddress takes `[fe80::1%eth0]` (also `%25eth0`), but a
		// zone names an interface of the sender's machine, which means nothing to a peer elsewhere.
		return false
	}
	if bracketed {
		return addr.Is6()
	}
	return addr.Is4()
}

// asciiDigits is Python's str.isdigit for the ASCII text EndpointOK has already made sure of.
func asciiDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
