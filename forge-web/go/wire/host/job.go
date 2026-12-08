package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// HostJob is one job for the worker (see forge_hostworker.wire's module notes for the kinds).
type HostJob struct {
	ID          string        `json:"id" wire:"required"`
	Kind        JobKind       `json:"kind" wire:"required"`
	App         string        `json:"app" wire:"required"`
	Environment Environment   `json:"environment" wire:"required"`
	Plan        *DeployPlan   `json:"plan"`    // check, migrate and release jobs
	Domains     []string      `json:"domains"` // a domains job: all of them
	Android     *AndroidBuild `json:"android"` // an android job
	SQL         *SqlQuery     `json:"sql"`     // a sql job
	Blob        *BlobRef      `json:"blob"`    // a blob job
	// TimeoutS is in seconds, a float as in Python; no time.Duration, which would travel as nanoseconds.
	TimeoutS float64 `json:"timeout_s"`
}

// UnmarshalJSON reads the job with Python's defaults for what is not sent.
func (j *HostJob) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, j, HostJob{TimeoutS: 1800}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (j HostJob) MarshalJSON() ([]byte, error) { return wire.Encode(j) }

// Validate checks the job and what it carries as the Python model does, plan_fits included.
func (j *HostJob) Validate() error {
	errs := []error{
		wire.Match("id", j.ID, hex32),
		wire.OneOf("kind", j.Kind, JobKinds),
		appName("app", j.App),
		wire.OneOf("environment", j.Environment, Environments),
		wire.Items("domains", len(j.Domains), 0, 20),
		wire.Positive("timeout_s", j.TimeoutS, 6*3600),
		j.payloadFits(),
	}
	for i, d := range j.Domains {
		// Plain host names only: they go into the edge's configuration.
		if !wire.PlainDomain(d) {
			errs = append(errs, fmt.Errorf("domains[%d] is not a domain name", i))
		}
	}
	if j.Plan != nil {
		errs = append(errs, wire.Field("plan", j.Plan.Validate()))
	}
	if j.Android != nil {
		errs = append(errs, wire.Field("android", j.Android.Validate()))
	}
	if j.SQL != nil {
		errs = append(errs, wire.Field("sql", j.SQL.Validate()))
	}
	if j.Blob != nil {
		errs = append(errs, wire.Field("blob", j.Blob.Validate()))
	}
	return errors.Join(errs...)
}

// payloadFits is Python's plan_fits: planned jobs carry the plan of the same app and environment, an
// android job its build, a blob job its blob, and no other job any of them.
func (j *HostJob) payloadFits() error {
	switch {
	case j.Kind.Planned() != (j.Plan != nil):
		if j.Kind.Planned() {
			return fmt.Errorf("a %s job needs a plan", j.Kind)
		}
		return fmt.Errorf("a %s job carries no plan", j.Kind)
	case (j.Kind == Android) != (j.Android != nil):
		return errors.New("an android job, and only one, says what to build with")
	case j.Kind.Blob() != (j.Blob != nil):
		return errors.New("a blob job, and only one, names its blob")
	case j.Plan != nil && (j.Plan.App != j.App || j.Plan.Environment != j.Environment):
		return errors.New("the plan belongs to another app or environment")
	}
	return nil
}

// PollRequest says the worker has room for more jobs.
type PollRequest struct {
	FreeSlots int    `json:"free_slots" wire:"required"`
	Version   string `json:"version"`
	// Running names the jobs the worker works on, so the server can offer again a job whose answer never
	// reached it. nil (null) is a worker too old to say, an empty list one that runs nothing.
	Running *[]string `json:"running"`
}

// UnmarshalJSON reads the request with Python's defaults for what is not sent.
func (r *PollRequest) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, r, PollRequest{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (r PollRequest) MarshalJSON() ([]byte, error) { return wire.Encode(r) }

// Validate checks the request as the Python model does.
func (r *PollRequest) Validate() error {
	errs := []error{
		wire.Between("free_slots", r.FreeSlots, 1, 8),
		wire.MaxLen("version", r.Version, 40),
	}
	if r.Running != nil {
		errs = append(errs, wire.Items("running", len(*r.Running), 0, 16))
	}
	return errors.Join(errs...)
}

// PollAnswer is a job or nothing yet (ask again), the host's roles and the mesh's revision.
type PollAnswer struct {
	Job *HostJob `json:"job"`
	// Roles defaults to apps: a server from before roles names none, and its hosts run apps.
	Roles []Role `json:"roles"`
	// MeshRevision changes when the host's mesh view does (then fetch GET /api/host/mesh). An int64,
	// since a revision has up to 60 bits and int has 32 on a 32-bit platform.
	MeshRevision int64 `json:"mesh_revision"`
}

// UnmarshalJSON reads the answer with Python's defaults for what is not sent, and leaves out roles this
// worker does not know yet (it has nothing to run for them), as Python's known_roles does.
func (a *PollAnswer) UnmarshalJSON(data []byte) error {
	defaults := PollAnswer{Roles: []Role{RoleApps}}
	return wire.Decode(knownRoles(data), a, defaults, wire.IgnoreExtra)
}

// knownRoles drops the unknown entries of a `roles` list from a message. Anything else (no object, no
// list, null) is left for Decode to refuse, as Python passes a value that is no list on to its check.
func knownRoles(data []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields["roles"] == nil {
		return data
	}
	var items []json.RawMessage
	if json.Unmarshal(fields["roles"], &items) != nil || items == nil {
		return data
	}
	kept := []Role{}
	for _, item := range items {
		var role Role
		if json.Unmarshal(item, &role) == nil && slices.Contains(Roles, role) {
			kept = append(kept, role)
		}
	}
	fields["roles"], _ = json.Marshal(kept)
	out, err := json.Marshal(fields)
	if err != nil {
		return data
	}
	return out
}

// MarshalJSON writes every field.
func (a PollAnswer) MarshalJSON() ([]byte, error) { return wire.Encode(a) }

// Validate checks the answer and its job as the Python model does.
func (a *PollAnswer) Validate() error {
	errs := []error{
		wire.Items("roles", len(a.Roles), 0, len(Roles)),
		wire.AtLeast("mesh_revision", a.MeshRevision, 0),
	}
	for i, r := range a.Roles {
		errs = append(errs, wire.OneOf(fmt.Sprintf("roles[%d]", i), r, Roles))
	}
	if a.Job != nil {
		errs = append(errs, wire.Field("job", a.Job.Validate()))
	}
	return errors.Join(errs...)
}

// ServiceState is a running service after a job.
type ServiceState struct {
	Name      string `json:"name" wire:"required"`
	Container string `json:"container" wire:"required"`
	Healthy   bool   `json:"healthy" wire:"required"`
}

// UnmarshalJSON reads the state; every field is required.
func (s *ServiceState) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, s, ServiceState{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (s ServiceState) MarshalJSON() ([]byte, error) { return wire.Encode(s) }

// Validate checks the state as the Python model does.
func (s *ServiceState) Validate() error {
	return errors.Join(wire.Match("name", s.Name, slug), wire.MaxLen("container", s.Container, 200))
}

// CheckState is one of the host's own checks of a release (a service's tests or its migrations).
type CheckState struct {
	Name   string `json:"name" wire:"required"` // e.g. "api: tests"
	OK     bool   `json:"ok" wire:"required"`
	Detail string `json:"detail"`
}

// UnmarshalJSON reads the check with Python's defaults for what is not sent.
func (c *CheckState) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, c, CheckState{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (c CheckState) MarshalJSON() ([]byte, error) { return wire.Encode(c) }

// Validate checks the check as the Python model does.
func (c *CheckState) Validate() error {
	return errors.Join(wire.MaxLen("name", c.Name, 80), wire.MaxLen("detail", c.Detail, 2_000))
}

// JobResult is how a job ended. OK is false when the release is not live: it could not be built, did
// not get healthy (then the previous release keeps running: RolledBack), or the job could not run.
type JobResult struct {
	// OK must be sent: a false that was never said is not an answer.
	OK         bool           `json:"ok" wire:"required"`
	Release    int64          `json:"release"` // the release now live (0: none)
	Services   []ServiceState `json:"services"`
	RolledBack bool           `json:"rolled_back"`
	Error      string         `json:"error"`
	Hint       string         `json:"hint"`
	LogTail    string         `json:"log_tail"`
	Seconds    float64        `json:"seconds"`
	Checks     []CheckState   `json:"checks"` // check jobs
}

// UnmarshalJSON reads the result with Python's defaults for what is not sent.
func (r *JobResult) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, r, JobResult{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (r JobResult) MarshalJSON() ([]byte, error) { return wire.Encode(r) }

// Validate checks the result as the Python model does.
func (r *JobResult) Validate() error {
	errs := []error{
		wire.AtLeast("release", r.Release, 0),
		wire.Items("services", len(r.Services), 0, 8),
		wire.MaxLen("error", r.Error, 2_000),
		wire.MaxLen("hint", r.Hint, 2_000),
		wire.MaxLen("log_tail", r.LogTail, MaxLogChars),
		wire.AtLeast("seconds", r.Seconds, 0),
		wire.Items("checks", len(r.Checks), 0, 32),
	}
	for i := range r.Services {
		errs = append(errs, wire.Field(fmt.Sprintf("services[%d]", i), r.Services[i].Validate()))
	}
	for i := range r.Checks {
		errs = append(errs, wire.Field(fmt.Sprintf("checks[%d]", i), r.Checks[i].Validate()))
	}
	return errors.Join(errs...)
}
