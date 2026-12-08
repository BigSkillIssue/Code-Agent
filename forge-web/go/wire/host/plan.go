package host

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// Limits is what one app may use on the host, for each of its containers.
type Limits struct {
	CPUs     float64 `json:"cpus"`
	MemoryMB int     `json:"memory_mb"`
	PIDs     int     `json:"pids"`
}

// DefaultLimits are the limits of a plan that names none.
func DefaultLimits() Limits { return Limits{CPUs: 1.0, MemoryMB: 512, PIDs: 256} }

// UnmarshalJSON reads the limits with Python's defaults for what is not sent.
func (l *Limits) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, l, DefaultLimits(), wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (l Limits) MarshalJSON() ([]byte, error) { return wire.Encode(l) }

// Validate checks the limits as the Python model does.
func (l *Limits) Validate() error {
	return errors.Join(
		wire.Positive("cpus", l.CPUs, 16),
		wire.Between("memory_mb", l.MemoryMB, 64, 65536),
		wire.Between("pids", l.PIDs, 16, 4096),
	)
}

// ServicePlan is one service of a release, resolved by the server from the product's forge.app.toml.
type ServicePlan struct {
	Name    string            `json:"name" wire:"required"`
	Runtime Runtime           `json:"runtime" wire:"required"`
	Image   string            `json:"image" wire:"required"`
	Root    string            `json:"root"`
	Build   []string          `json:"build"`
	Command []string          `json:"command"`
	Output  string            `json:"output"`
	Port    int               `json:"port" wire:"required"`
	Health  string            `json:"health"`
	Route   *string           `json:"route"` // for the edge
	Env     map[string]string `json:"env"`
	Secrets []string          `json:"secrets"` // names, never values
	// CheckBuild nil means "use Build"; an empty list builds nothing for the checks, hence a pointer.
	CheckBuild *[]string `json:"check_build"`
	Test       []string  `json:"test"`
	Migrate    []string  `json:"migrate"`
}

// defaultServicePlan holds Python's defaults of the fields that are not required.
func defaultServicePlan() ServicePlan {
	return ServicePlan{Root: ".", Output: "dist", Health: "/healthz"}
}

// UnmarshalJSON reads the service with Python's defaults for what is not sent.
func (s *ServicePlan) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, s, defaultServicePlan(), wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (s ServicePlan) MarshalJSON() ([]byte, error) { return wire.Encode(s) }

// Validate checks the service as the Python model does, its validators included.
func (s *ServicePlan) Validate() error {
	errs := []error{
		wire.Match("name", s.Name, slug),
		wire.OneOf("runtime", s.Runtime, Runtimes),
		wire.Match("image", s.Image, image),
		wire.MaxLen("root", s.Root, 200), inside("root", s.Root),
		wire.Items("build", len(s.Build), 0, 50),
		wire.Items("command", len(s.Command), 0, 50),
		wire.MaxLen("output", s.Output, 200), inside("output", s.Output),
		wire.Between("port", s.Port, 1024, 65535),
		wire.Match("health", s.Health, health),
		wire.Items("env", len(s.Env), 0, 64),
		wire.Items("secrets", len(s.Secrets), 0, 64),
		wire.Items("test", len(s.Test), 0, 50),
		wire.Items("migrate", len(s.Migrate), 0, 50),
	}
	if s.Route != nil {
		errs = append(errs, wire.Match("route", *s.Route, route))
	}
	if s.CheckBuild != nil {
		errs = append(errs, wire.Items("check_build", len(*s.CheckBuild), 0, 50))
	}
	for name := range s.Env {
		errs = append(errs, plainName("env", name))
	}
	for _, name := range s.Secrets {
		errs = append(errs, plainName("secrets", name))
	}
	if s.Runtime != Static && len(s.Command) == 0 {
		errs = append(errs, fmt.Errorf("a %s service needs a command", s.Runtime))
	}
	return errors.Join(errs...)
}

// inside checks that a folder stays inside the release: relative, without a `..` segment, no drive.
func inside(field, value string) error {
	parts := strings.Split(strings.ReplaceAll(value, `\`, "/"), "/")
	drive := len(value) >= 2 && value[1] == ':' &&
		('A' <= value[0] && value[0] <= 'Z' || 'a' <= value[0] && value[0] <= 'z')
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, `\`) || slices.Contains(parts, "..") || drive {
		return fmt.Errorf("%s must be a folder inside the product", field)
	}
	return nil
}

// plainName checks a setting's or a secret's name: ENV_NAME, and not one hosting sets itself. The value
// is left out of the message: a misplaced secret value must not end up in a log. Stricter than Python's
// re.match, which lets a final line break through.
func plainName(field, name string) error {
	if !envName.MatchString(name) || slices.Contains(reservedEnv, name) {
		return fmt.Errorf("%s: a name cannot be set (it must match %s and not be one of %v)",
			field, envName, reservedEnv)
	}
	return nil
}

// DeployPlan is one release of an app in one environment.
type DeployPlan struct {
	App               string        `json:"app" wire:"required"`
	Environment       Environment   `json:"environment" wire:"required"`
	Release           int           `json:"release" wire:"required"`
	Services          []ServicePlan `json:"services" wire:"required"`
	Database          bool          `json:"database"`
	StorageGB         int           `json:"storage_gb"` // files of the app's own (0: none)
	Limits            Limits        `json:"limits"`
	BuildImageNetwork string        `json:"build_image_network"`
}

// UnmarshalJSON reads the plan with Python's defaults for what is not sent.
func (p *DeployPlan) UnmarshalJSON(data []byte) error {
	defaults := DeployPlan{Limits: DefaultLimits(), BuildImageNetwork: "forge-build"}
	return wire.Decode(data, p, defaults, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (p DeployPlan) MarshalJSON() ([]byte, error) { return wire.Encode(p) }

// Validate checks the plan and its services as the Python model does.
func (p *DeployPlan) Validate() error {
	errs := []error{
		appName("app", p.App),
		wire.OneOf("environment", p.Environment, Environments),
		wire.Between("release", p.Release, 1, 1_000_000_000),
		wire.Items("services", len(p.Services), 1, 8),
		wire.Between("storage_gb", p.StorageGB, 0, 100),
		wire.Field("limits", p.Limits.Validate()),
		wire.Match("build_image_network", p.BuildImageNetwork, network),
	}
	names, ports := map[string]bool{}, map[int]bool{}
	for i := range p.Services {
		s := &p.Services[i]
		errs = append(errs, wire.Field(fmt.Sprintf("services[%d]", i), s.Validate()))
		if names[s.Name] {
			errs = append(errs, errors.New("service names must be distinct"))
		}
		if ports[s.Port] {
			errs = append(errs, errors.New("service ports must be distinct"))
		}
		names[s.Name], ports[s.Port] = true, true
	}
	return errors.Join(errs...)
}

// AndroidBuild is what an `android` job builds with: the admin's build image and the upload's version.
type AndroidBuild struct {
	Image       string `json:"image" wire:"required"` // JDK 17 and the Android SDK
	VersionCode int    `json:"version_code" wire:"required"`
	VersionName string `json:"version_name" wire:"required"`
}

// UnmarshalJSON reads the build; every field is required.
func (a *AndroidBuild) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, a, AndroidBuild{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (a AndroidBuild) MarshalJSON() ([]byte, error) { return wire.Encode(a) }

// Validate checks the build as the Python model does.
func (a *AndroidBuild) Validate() error {
	return errors.Join(
		wire.Match("image", a.Image, image),
		wire.Between("version_code", a.VersionCode, 1, 2_100_000_000),
		wire.Match("version_name", a.VersionName, version),
	)
}

// SqlQuery is what a `sql` job runs on the app's own database: read-only unless Write.
type SqlQuery struct { // the Python name, kept as it is for the schema check
	Query    string `json:"query" wire:"required"`
	Write    bool   `json:"write"`
	TimeoutS int    `json:"timeout_s"`
}

// UnmarshalJSON reads the query with Python's defaults for what is not sent.
func (q *SqlQuery) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, q, SqlQuery{TimeoutS: 15}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (q SqlQuery) MarshalJSON() ([]byte, error) { return wire.Encode(q) }

// Validate checks the query as the Python model does.
func (q *SqlQuery) Validate() error {
	return errors.Join(
		wire.LenBetween("query", q.Query, 1, 20_000),
		wire.Between("timeout_s", q.TimeoutS, 1, 120),
	)
}
