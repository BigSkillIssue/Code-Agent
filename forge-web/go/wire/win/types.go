package win

import (
	"errors"
	"regexp"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// TokenPrefix starts a Windows worker's token.
const TokenPrefix = "fww"

// MaxLogChars is how much of a job's log a result carries, in characters.
const MaxLogChars = 100_000

// JobKind is what a job does: build (test and publish the app) or pack (pack and sign it).
type JobKind string

// The job kinds, in Python's order.
const (
	Build JobKind = "build"
	Pack  JobKind = "pack"
)

// JobKinds are all values of JobKind.
var JobKinds = []JobKind{Build, Pack}

// Platform is the processor an app is built for.
type Platform string

// The platforms, in Python's order.
const (
	X64   Platform = "x64"
	Arm64 Platform = "arm64"
)

// Platforms are all values of Platform.
var Platforms = []Platform{X64, Arm64}

// The patterns of forge_winworker.wire. VERSION's `\d` is [0-9] here: Python's takes any Unicode digit,
// which Velopack would not take. Go's `$` matches only at the very end, so no final line break passes.
var (
	version   = regexp.MustCompile(`^[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}$`)
	packID    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,39}$`)
	resultID  = regexp.MustCompile(`^(|[A-Za-z][A-Za-z0-9]{0,39})$`)
	title     = regexp.MustCompile(`^[^\x00-\x1f"]{1,100}$`)
	hex32     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	projectID = regexp.MustCompile(`^[0-9a-f]{16,64}$`)
)

// BuildParams say: test and publish the app with this version, for this processor.
type BuildParams struct {
	Version  string   `json:"version" wire:"required"`
	Platform Platform `json:"platform"`
	Title    string   `json:"title" wire:"required"`
	Pack     bool     `json:"pack"` // pack it here, unsigned (no signing machine takes over)
}

// UnmarshalJSON reads the parameters with Python's defaults for what is not sent.
func (b *BuildParams) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, b, BuildParams{Platform: X64, Pack: true}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (b BuildParams) MarshalJSON() ([]byte, error) { return wire.Encode(b) }

// Validate checks the parameters as the Python model does.
func (b *BuildParams) Validate() error {
	return errors.Join(
		wire.Match("version", b.Version, version),
		wire.OneOf("platform", b.Platform, Platforms),
		wire.Match("title", b.Title, title),
	)
}

// PackParams say: pack a published app into its installer, its ZIP and its update files, and sign them.
type PackParams struct {
	Version  string   `json:"version" wire:"required"`
	Platform Platform `json:"platform"`
	Title    string   `json:"title" wire:"required"`
	PackID   string   `json:"pack_id" wire:"required"` // the app's assembly name
}

// UnmarshalJSON reads the parameters with Python's defaults for what is not sent.
func (p *PackParams) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, p, PackParams{Platform: X64}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (p PackParams) MarshalJSON() ([]byte, error) { return wire.Encode(p) }

// Validate checks the parameters as the Python model does.
func (p *PackParams) Validate() error {
	return errors.Join(
		wire.Match("version", p.Version, version),
		wire.OneOf("platform", p.Platform, Platforms),
		wire.Match("title", p.Title, title),
		wire.Match("pack_id", p.PackID, packID),
	)
}

// JobOffer is one job for the worker.
type JobOffer struct {
	ID      string       `json:"id" wire:"required"`
	Kind    JobKind      `json:"kind" wire:"required"`
	Project string       `json:"project" wire:"required"` // a key per project, not its id
	Build   *BuildParams `json:"build"`
	Pack    *PackParams  `json:"pack"`
	// TimeoutS is in seconds, a float as in Python; no time.Duration, which would travel as nanoseconds.
	TimeoutS float64 `json:"timeout_s" wire:"required"`
}

// UnmarshalJSON reads the offer with Python's defaults for what is not sent.
func (o *JobOffer) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, o, JobOffer{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (o JobOffer) MarshalJSON() ([]byte, error) { return wire.Encode(o) }

// Validate checks the offer and its parameters as the Python model does, params_fit included: a build
// job, and only a build job, has build parameters; the same for pack.
func (o *JobOffer) Validate() error {
	errs := []error{
		wire.Match("id", o.ID, hex32),
		wire.OneOf("kind", o.Kind, JobKinds),
		wire.Match("project", o.Project, projectID),
		wire.Positive("timeout_s", o.TimeoutS, 6*3600),
	}
	if (o.Kind == Build) != (o.Build != nil) {
		errs = append(errs, errors.New("a build job, and only a build job, has build parameters"))
	}
	if (o.Kind == Pack) != (o.Pack != nil) {
		errs = append(errs, errors.New("a pack job, and only a pack job, has pack parameters"))
	}
	if o.Build != nil {
		errs = append(errs, wire.Field("build", o.Build.Validate()))
	}
	if o.Pack != nil {
		errs = append(errs, wire.Field("pack", o.Pack.Validate()))
	}
	return errors.Join(errs...)
}

// PollRequest says the worker has room for more jobs.
type PollRequest struct {
	FreeSlots int    `json:"free_slots" wire:"required"`
	Version   string `json:"version"`
}

// UnmarshalJSON reads the request with Python's defaults for what is not sent.
func (r *PollRequest) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, r, PollRequest{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (r PollRequest) MarshalJSON() ([]byte, error) { return wire.Encode(r) }

// Validate checks the request as the Python model does.
func (r *PollRequest) Validate() error {
	return errors.Join(wire.Between("free_slots", r.FreeSlots, 1, 8), wire.MaxLen("version", r.Version, 40))
}

// PollAnswer is a job, or nothing yet (ask again).
type PollAnswer struct {
	Job *JobOffer `json:"job"`
}

// UnmarshalJSON reads the answer with Python's defaults for what is not sent.
func (a *PollAnswer) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, a, PollAnswer{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (a PollAnswer) MarshalJSON() ([]byte, error) { return wire.Encode(a) }

// Validate checks the job, if any, as the Python model does.
func (a *PollAnswer) Validate() error {
	if a.Job == nil {
		return nil
	}
	return wire.Field("job", a.Job.Validate())
}

// JobResult is how a job ended: its tests, the app's assembly name, and what it sent (Size bytes).
type JobResult struct {
	// OK must be sent: a false that was never said is not an answer.
	OK          bool    `json:"ok" wire:"required"`
	Error       string  `json:"error"`
	Hint        string  `json:"hint"`
	TestsPassed int64   `json:"tests_passed"`
	TestsFailed int64   `json:"tests_failed"`
	PackID      string  `json:"pack_id"`
	Signed      bool    `json:"signed"` // a signing machine signed what it sent
	Size        int64   `json:"size"`   // int64: a package can pass 2 GiB
	LogTail     string  `json:"log_tail"`
	Seconds     float64 `json:"seconds"`
}

// UnmarshalJSON reads the result with Python's defaults for what is not sent.
func (r *JobResult) UnmarshalJSON(data []byte) error {
	return wire.Decode(data, r, JobResult{}, wire.IgnoreExtra)
}

// MarshalJSON writes every field.
func (r JobResult) MarshalJSON() ([]byte, error) { return wire.Encode(r) }

// Validate checks the result as the Python model does.
func (r *JobResult) Validate() error {
	return errors.Join(
		wire.MaxLen("error", r.Error, 2_000),
		wire.MaxLen("hint", r.Hint, 2_000),
		wire.AtLeast("tests_passed", r.TestsPassed, 0),
		wire.AtLeast("tests_failed", r.TestsFailed, 0),
		wire.Match("pack_id", r.PackID, resultID),
		wire.AtLeast("size", r.Size, 0),
		wire.MaxLen("log_tail", r.LogTail, MaxLogChars),
		wire.AtLeast("seconds", r.Seconds, 0),
	)
}
