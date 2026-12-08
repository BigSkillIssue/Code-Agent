// Contract tests of the wire types (card UW03): the Go types against the JSON Schemas in
// forge-web/contracts/schemas and against the examples Python wrote (forge-web/contracts/examples,
// made by forge-web/scripts/export_wire_examples.py with the Python models).
//
// The interface these tests fix for the porter:
//
//   - Packages: wire/host (groups `host`: wire.py, mesh_wire.py, blob_wire.py, including the struct
//     SealedSecrets), wire/win (group `windows`) and wire/devicewire (group `devices`, one package for
//     both workers). Package wire itself has `type Validator interface{ Validate() error }`,
//     `func Key32(string) bool` (key32: 32 bytes of standard base64 with padding, nothing else, no line
//     break) and `func EndpointOK(string) bool` (endpoint_ok: IPv4:PORT, [IPv6]:PORT or name.domain:PORT).
//   - Every Python model is an exported struct of the same name; every field has a json tag equal to the
//     Python field name, without `omitempty`. Types: str -> string (or a string type), int -> int,
//     float -> float64, bool -> bool, list -> slice, dict[str, str] -> map[string]string, a model -> the
//     struct, `X | None` -> a pointer (`*[]string` or a plain slice for an optional list).
//   - Every Literal is `type X string` with an exported list of its values in the Python order:
//     host.Runtime/Runtimes, host.Environment/Environments, host.Role/Roles, host.JobKind/JobKinds,
//     host.Protocol/Protocols (MeshRule.protocol), win.JobKind/JobKinds, win.Platform/Platforms,
//     devicewire.DevicePlatform/DevicePlatforms, devicewire.ActionKind/ActionKinds, devicewire.Key/Keys,
//     devicewire.Direction/Directions, devicewire.MediaType/MediaTypes (DeviceAnswer.media_type).
//   - Every type has `Validate() error` (value or pointer receiver; the tests call it on a pointer). It
//     checks everything pydantic checks: required fields (a required field that was not sent is an
//     error, also a bool such as `ok`), lengths in Unicode code points, patterns (RE2; `$` must not let
//     a final "\n" through, so `\z` or an explicit check), ranges, enums and the x-validators.
//   - `json.Unmarshal` sets the schema defaults for fields that are not sent (Limits{1, 512, 256},
//     PollAnswer.roles ["apps"], ...). PollAnswer drops roles it does not know while decoding (JoinAnswer
//     does not). JoinRequest, BlobRef, MeshPeer, MeshRule and MeshView (extra="forbid") refuse unknown
//     fields when decoding, also nested ones (HostJob.blob, MeshView.peers, MeshView.rules); every other
//     type ignores them.
//   - `json.Marshal` writes every field, as Python's model_dump_json does: nil slices and maps as [] and
//     {}, optional values as null.
//
// Stricter than Python, on purpose (orchestrator's decision 3): an int field refuses 5.0, true and "5";
// `\d` is [0-9]; an env or secret name, a domain or a version with a final "\n" is refused (Python's
// re.match lets it through); float fields cannot hold 1e400.
package wire_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/win"
)

// contracts is forge-web/contracts, seen from forge-web/go/wire (go test runs in the package folder).
const contracts = "../../contracts"

// groups are the schema groups this card ports (mac and sandbox are not part of the Go workers).
var groups = []string{"host", "windows", "devices"}

type model struct {
	group, name string
	typ         reflect.Type
}

func (m model) String() string { return m.group + "/" + m.name }

var models = []model{
	{"host", "AndroidBuild", reflect.TypeFor[host.AndroidBuild]()},
	{"host", "AppDownloads", reflect.TypeFor[host.AppDownloads]()},
	{"host", "AppUsage", reflect.TypeFor[host.AppUsage]()},
	{"host", "BlobRef", reflect.TypeFor[host.BlobRef]()},
	{"host", "CheckState", reflect.TypeFor[host.CheckState]()},
	{"host", "DeployPlan", reflect.TypeFor[host.DeployPlan]()},
	{"host", "DownloadFile", reflect.TypeFor[host.DownloadFile]()},
	{"host", "DownloadsList", reflect.TypeFor[host.DownloadsList]()},
	{"host", "HostJob", reflect.TypeFor[host.HostJob]()},
	{"host", "HostUsage", reflect.TypeFor[host.HostUsage]()},
	{"host", "JobResult", reflect.TypeFor[host.JobResult]()},
	{"host", "JoinAnswer", reflect.TypeFor[host.JoinAnswer]()},
	{"host", "JoinRequest", reflect.TypeFor[host.JoinRequest]()},
	{"host", "Limits", reflect.TypeFor[host.Limits]()},
	{"host", "MeshPeer", reflect.TypeFor[host.MeshPeer]()},
	{"host", "MeshRule", reflect.TypeFor[host.MeshRule]()},
	{"host", "MeshView", reflect.TypeFor[host.MeshView]()},
	{"host", "PollAnswer", reflect.TypeFor[host.PollAnswer]()},
	{"host", "PollRequest", reflect.TypeFor[host.PollRequest]()},
	{"host", "SealedSecrets", reflect.TypeFor[host.SealedSecrets]()},
	{"host", "ServicePlan", reflect.TypeFor[host.ServicePlan]()},
	{"host", "ServiceState", reflect.TypeFor[host.ServiceState]()},
	{"host", "SqlQuery", reflect.TypeFor[host.SqlQuery]()},
	{"windows", "BuildParams", reflect.TypeFor[win.BuildParams]()},
	{"windows", "JobOffer", reflect.TypeFor[win.JobOffer]()},
	{"windows", "JobResult", reflect.TypeFor[win.JobResult]()},
	{"windows", "PackParams", reflect.TypeFor[win.PackParams]()},
	{"windows", "PollAnswer", reflect.TypeFor[win.PollAnswer]()},
	{"windows", "PollRequest", reflect.TypeFor[win.PollRequest]()},
	{"devices", "DeviceAction", reflect.TypeFor[devicewire.DeviceAction]()},
	{"devices", "DeviceAnswer", reflect.TypeFor[devicewire.DeviceAnswer]()},
	{"devices", "DeviceNext", reflect.TypeFor[devicewire.DeviceNext]()},
	{"devices", "DeviceOffer", reflect.TypeFor[devicewire.DeviceOffer]()},
	{"devices", "DevicePoll", reflect.TypeFor[devicewire.DevicePoll]()},
}

// enumLists maps each Literal's Go type to its exported value list.
var enumLists = map[reflect.Type][]string{
	reflect.TypeFor[host.Runtime]():              strs(host.Runtimes),
	reflect.TypeFor[host.Environment]():          strs(host.Environments),
	reflect.TypeFor[host.Role]():                 strs(host.Roles),
	reflect.TypeFor[host.JobKind]():              strs(host.JobKinds),
	reflect.TypeFor[host.Protocol]():             strs(host.Protocols),
	reflect.TypeFor[win.JobKind]():               strs(win.JobKinds),
	reflect.TypeFor[win.Platform]():              strs(win.Platforms),
	reflect.TypeFor[devicewire.DevicePlatform](): strs(devicewire.DevicePlatforms),
	reflect.TypeFor[devicewire.ActionKind]():     strs(devicewire.ActionKinds),
	reflect.TypeFor[devicewire.Key]():            strs(devicewire.Keys),
	reflect.TypeFor[devicewire.Direction]():      strs(devicewire.Directions),
	reflect.TypeFor[devicewire.MediaType]():      strs(devicewire.MediaTypes),
}

// forbidding are the models with extra="forbid" in Python.
var forbidding = []string{"host/BlobRef", "host/JoinRequest", "host/MeshPeer", "host/MeshRule", "host/MeshView"}

func strs[S ~string](values []S) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

type object = map[string]any

func readJSON(t *testing.T, rel string) object {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(contracts, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	var out object
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}
	return out
}

func schemaOf(t *testing.T, m model) object {
	return readJSON(t, "schemas/"+m.group+"/"+m.name+".json")
}

func properties(s object) map[string]object {
	out := map[string]object{}
	for name, p := range s["properties"].(object) {
		out[name] = p.(object)
	}
	return out
}

func requiredOf(s object) map[string]bool {
	out := map[string]bool{}
	if list, ok := s["required"].([]any); ok {
		for _, name := range list {
			out[name.(string)] = true
		}
	}
	return out
}

// jsonFields are the struct's fields by json name; an exported field without a json name is an error.
func jsonFields(t *testing.T, typ reflect.Type) map[string]reflect.StructField {
	t.Helper()
	out := map[string]reflect.StructField{}
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case name == "-":
			continue
		case name == "":
			t.Errorf("%s.%s has no json name", typ, f.Name)
			continue
		case options != "":
			t.Errorf("%s.%s: json options %q (every field is always written, as Python does)", typ, f.Name, options)
		}
		out[name] = f
	}
	return out
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestEveryWorkerSchemaHasAGoType(t *testing.T) {
	index := readJSON(t, "schemas/index.json")
	perGroup := index["per_group"].(object)
	want := map[string]bool{}
	for _, e := range index["schemas"].([]any) {
		entry := e.(object)
		if slices.Contains(groups, entry["group"].(string)) {
			want[entry["group"].(string)+"/"+entry["name"].(string)] = true
		}
	}
	got := map[string]bool{}
	count := map[string]int{}
	for _, m := range models {
		got[m.String()] = true
		count[m.group]++
		if m.typ.Name() != m.name || m.typ.Kind() != reflect.Struct {
			t.Errorf("%s is the Go type %s, want a struct named %s", m, m.typ, m.name)
		}
	}
	if !reflect.DeepEqual(keys(got), keys(want)) {
		t.Errorf("Go types %v, schemas %v", keys(got), keys(want))
	}
	for _, g := range groups {
		if float64(count[g]) != perGroup[g].(float64) {
			t.Errorf("group %s: %d Go types, index.json says %v", g, count[g], perGroup[g])
		}
	}
}

func TestEveryTypeHasValidate(t *testing.T) {
	for _, m := range models {
		if _, ok := reflect.New(m.typ).Interface().(wire.Validator); !ok {
			t.Errorf("%s has no Validate() error", m)
		}
	}
}

func TestFieldsMatchTheSchemas(t *testing.T) {
	index := map[string][]string{}
	for _, e := range readJSON(t, "schemas/index.json")["schemas"].([]any) {
		entry := e.(object)
		var fields []string
		for _, f := range entry["fields"].([]any) {
			fields = append(fields, f.(string))
		}
		index[entry["group"].(string)+"/"+entry["name"].(string)] = fields
	}
	for _, m := range models {
		s := schemaOf(t, m)
		props, fields := properties(s), jsonFields(t, m.typ)
		if !reflect.DeepEqual(keys(fields), keys(props)) {
			t.Errorf("%s: Go fields %v, schema %v", m, keys(fields), keys(props))
			continue
		}
		if !reflect.DeepEqual(keys(fields), index[m.String()]) {
			t.Errorf("%s: Go fields %v, index.json %v", m, keys(fields), index[m.String()])
		}
		for name, p := range props {
			checkType(t, m.String()+"."+name, p, fields[name].Type)
		}
	}
}

// checkType compares one schema node with a Go type (see the interface notes at the top).
func checkType(t *testing.T, where string, p object, typ reflect.Type) {
	t.Helper()
	if anyOf, ok := p["anyOf"].([]any); ok {
		var branch object
		nullable := false
		for _, b := range anyOf {
			if b.(object)["type"] == "null" {
				nullable = true
			} else {
				branch = b.(object)
			}
		}
		switch {
		case !nullable || len(anyOf) != 2:
			t.Errorf("%s: unexpected anyOf %v", where, anyOf)
		case typ.Kind() == reflect.Pointer:
			checkType(t, where, branch, typ.Elem())
		case typ.Kind() == reflect.Slice && branch["type"] == "array":
			checkType(t, where, branch, typ)
		default:
			t.Errorf("%s: optional in the schema, Go type %s is not a pointer", where, typ)
		}
		return
	}
	if ref, ok := p["$ref"].(string); ok {
		name := ref[strings.LastIndex(ref, "/")+1:]
		if typ.Kind() != reflect.Struct || typ.Name() != name {
			t.Errorf("%s: schema %s, Go type %s", where, name, typ)
		}
		return
	}
	kinds := map[string][]reflect.Kind{
		"string":  {reflect.String},
		"integer": {reflect.Int, reflect.Int64},
		"number":  {reflect.Float64},
		"boolean": {reflect.Bool},
		"array":   {reflect.Slice},
		"object":  {reflect.Map},
	}
	want, _ := p["type"].(string)
	if !slices.Contains(kinds[want], typ.Kind()) {
		t.Errorf("%s: schema type %q, Go type %s", where, want, typ)
		return
	}
	switch want {
	case "array":
		checkType(t, where+"[]", p["items"].(object), typ.Elem())
	case "object":
		if typ.Key().Kind() != reflect.String {
			t.Errorf("%s: map key %s, want string", where, typ.Key())
		}
		checkType(t, where+"{}", p["additionalProperties"].(object), typ.Elem())
	}
}

func TestEnumsMatchTheSchemas(t *testing.T) {
	used := map[reflect.Type]bool{}
	for _, m := range models {
		fields := jsonFields(t, m.typ)
		for name, p := range properties(schemaOf(t, m)) {
			f, ok := fields[name]
			if !ok {
				continue // TestFieldsMatchTheSchemas reports it
			}
			enum, typ := enumOf(p, f.Type)
			if enum == nil {
				continue
			}
			used[typ] = true
			got, ok := enumLists[typ]
			if !ok {
				t.Errorf("%s.%s: Go type %s is not a Literal type with a value list", m, name, typ)
				continue
			}
			if !reflect.DeepEqual(got, enum) {
				t.Errorf("%s.%s: Go values %v, schema %v", m, name, got, enum)
			}
		}
	}
	for typ := range enumLists {
		if !used[typ] {
			t.Errorf("%s is no field's type", typ)
		}
	}
}

// enumOf finds the enum of a schema node (directly, in its non-null anyOf branch or in its items) and
// the Go type that holds one value.
func enumOf(p object, typ reflect.Type) ([]string, reflect.Type) {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
		typ = typ.Elem()
	}
	nodes := []object{p}
	if anyOf, ok := p["anyOf"].([]any); ok {
		for _, b := range anyOf {
			nodes = append(nodes, b.(object))
		}
	}
	for i := 0; i < len(nodes); i++ {
		if items, ok := nodes[i]["items"].(object); ok {
			nodes = append(nodes, items)
		}
		if values, ok := nodes[i]["enum"].([]any); ok {
			out := make([]string, len(values))
			for j, v := range values {
				out[j] = v.(string)
			}
			return out, typ
		}
	}
	return nil, nil
}

func TestUnknownFieldsAreRefusedExactlyByTheForbiddingModels(t *testing.T) {
	var fromSchemas []string
	for _, m := range models {
		if schemaOf(t, m)["additionalProperties"] == false {
			fromSchemas = append(fromSchemas, m.String())
		}
	}
	if !reflect.DeepEqual(fromSchemas, forbidding) {
		t.Errorf("additionalProperties false in %v, want %v", fromSchemas, forbidding)
	}
	for _, m := range models {
		input := clone(examplesOf(t, m).Valid[0].Input)
		input["zz_unknown"] = 1
		out, err := roundTrip(m.typ, mustJSON(t, input))
		switch {
		case slices.Contains(forbidding, m.String()) && err == nil:
			t.Errorf("%s accepts an unknown field", m)
		case !slices.Contains(forbidding, m.String()) && err != nil:
			t.Errorf("%s refuses an unknown field (Python ignores it): %v", m, err)
		case err == nil && out["zz_unknown"] != nil:
			t.Errorf("%s writes the unknown field back", m)
		}
	}
}

// validatorCases names, for every x-validator of a schema (Python's own checks the schema cannot say),
// the examples that exercise it (invalid ones are refused, valid ones accepted: TestInvalidExamples,
// TestValidExamples). A new validator in Python fails this test until it has cases here.
var validatorCases = map[string][]string{
	"host/DeployPlan._app":       {"app staging is reserved", "app www is reserved"},
	"host/DeployPlan.distinct":   {"the same service twice", "two services on one port"},
	"host/HostJob._app":          {"app www is reserved"},
	"host/HostJob.plain_domains": {"a domain with an underscore", "a domain in upper case", "a domains job"},
	"host/HostJob.plan_fits": {"the plan of another app", "the plan of another environment",
		"a stop job with a plan", "a release job without a plan", "an android job without a build",
		"a stop job with an android build", "a blob job without a blob", "a stop job with a blob",
		"an android job", "a blob job"},
	"host/JoinRequest.a_key": {"wg key not base64", "wg key of 31 bytes", "key of 33 bytes",
		"key without padding", "key with a line break"},
	"host/JoinRequest.an_endpoint": {"endpoint without port", "endpoint port 0", "endpoint port 70000",
		"endpoint [not-an-ip]", "endpoint with a space", "endpoint with a line break", "IPv4 in brackets",
		"IPv6 without brackets", "an IPv4 endpoint", "a named endpoint", "all fields"},
	"host/MeshPeer.a_key":       {"short key", "key with a line break"},
	"host/MeshPeer.an_endpoint": {"endpoint with a line break", "endpoint without port"},
	"host/MeshPeer.one_address": {"outside the network", "a whole network", "the network address",
		"the broadcast address", "a leading zero"},
	"host/MeshRule.a_range":        {"from after to", "from Forge Web"},
	"host/MeshRule.in_the_network": {"a source outside"},
	"host/MeshView.a_node_address": {"address 10.89.0.2", "address 10.90.0.1", "address 10.90.0.0",
		"address 300.1.1.1", "address 10.90.0.2/24"},
	"host/PollAnswer.known_roles": {"an unknown role is left out", "a null role is left out", "five roles"},
	"host/ServicePlan.inside": {"root ../x", "root /etc", "root with a drive", "root with backslashes",
		"output absolute"},
	"host/ServicePlan.plain_names":  {"env sets PORT", "env name lower case", "env with 65 names"},
	"host/ServicePlan.secret_names": {"secrets hold values", "secret named HOME"},
	"host/ServicePlan.startable":    {"python without command", "static without command"},
	"windows/JobOffer.params_fit": {"a build job without build parameters", "a build job with pack parameters",
		"a pack job with build parameters", "a pack job without pack parameters", "a pack job"},
}

func TestEveryPythonValidatorHasCases(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range models {
		validators, _ := schemaOf(t, m)["x-validators"].([]any)
		ex := examplesOf(t, m)
		whys := map[string]bool{}
		for _, c := range ex.Valid {
			whys[c.Why] = true
		}
		for _, c := range ex.Invalid {
			whys[c.Why] = true
		}
		for _, v := range validators {
			name := m.String() + "." + v.(object)["name"].(string)
			seen[name] = true
			cases, ok := validatorCases[name]
			if !ok {
				t.Errorf("%s (%q) has no cases in validatorCases", name, v.(object)["check"])
			}
			for _, why := range cases {
				if !whys[why] {
					t.Errorf("%s: no example %q in examples/%s/%s.json", name, why, m.group, m.name)
				}
			}
		}
	}
	for name := range validatorCases {
		if !seen[name] {
			t.Errorf("validatorCases names %s, which no schema has", name)
		}
	}
}
