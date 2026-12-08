package host

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// TokenPrefix starts a host worker's token; JoinPrefix a one-time join code traded for it.
const (
	TokenPrefix = "fhw"
	JoinPrefix  = "fjn"
)

// MaxLogChars is how much of a job's log a result carries, in characters.
const MaxLogChars = 20_000

// Runtime is what a service runs on.
type Runtime string

// The runtimes, in Python's order.
const (
	Python312 Runtime = "python3.12"
	Node22    Runtime = "node22"
	Static    Runtime = "static"
)

// Runtimes are all values of Runtime.
var Runtimes = []Runtime{Python312, Node22, Static}

// Environment is where an app runs.
type Environment string

// The environments, in Python's order.
const (
	Staging    Environment = "staging"
	Production Environment = "production"
)

// Environments are all values of Environment.
var Environments = []Environment{Staging, Production}

// Role is what a host does.
type Role string

// The roles, in Python's order.
const (
	RoleApps    Role = "apps"
	RoleDB      Role = "db"
	RoleAI      Role = "ai"
	RoleStorage Role = "storage"
)

// Roles are all values of Role.
var Roles = []Role{RoleApps, RoleDB, RoleAI, RoleStorage}

// JobKind is what a job does (see forge_hostworker.wire's module notes).
type JobKind string

// The job kinds, in Python's order.
const (
	Check        JobKind = "check"
	Backup       JobKind = "backup"
	Migrate      JobKind = "migrate"
	Release      JobKind = "release"
	Rollback     JobKind = "rollback"
	Stop         JobKind = "stop"
	Start        JobKind = "start"
	Logs         JobKind = "logs"
	Archive      JobKind = "archive"
	RestoreDrill JobKind = "restore_drill"
	Delete       JobKind = "delete"
	Domains      JobKind = "domains"
	Android      JobKind = "android"
	SQL          JobKind = "sql"
	BlobPut      JobKind = "blob_put"
	BlobGet      JobKind = "blob_get"
	BlobDelete   JobKind = "blob_delete"
)

// JobKinds are all values of JobKind.
var JobKinds = []JobKind{Check, Backup, Migrate, Release, Rollback, Stop, Start, Logs, Archive,
	RestoreDrill, Delete, Domains, Android, SQL, BlobPut, BlobGet, BlobDelete}

// Planned says whether a job of this kind carries a plan (Python's PLANNED).
func (k JobKind) Planned() bool { return k == Check || k == Migrate || k == Release }

// Blob says whether a job of this kind names a blob (Python's BLOB_KINDS).
func (k JobKind) Blob() bool { return k == BlobPut || k == BlobGet || k == BlobDelete }

// WithSource says whether the worker fetches the job's packed source (Python's WITH_SOURCE).
func (k JobKind) WithSource() bool {
	return k.Planned() || k == RestoreDrill || k == Android
}

// WithSecrets says whether the worker fetches the job's sealed secrets (Python's WITH_SECRETS).
func (k JobKind) WithSecrets() bool { return k == Release || k == Archive || k == RestoreDrill }

// Protocol is what a mesh rule lets in.
type Protocol string

// The protocols, in Python's order.
const (
	TCP Protocol = "tcp"
	UDP Protocol = "udp"
)

// Protocols are all values of Protocol.
var Protocols = []Protocol{TCP, UDP}

// The patterns of forge_hostworker.wire. Go's `$` matches only at the very end of the text, so none of
// them lets a final line break through.
var (
	slug    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	envName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	image   = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,199}(:[A-Za-z0-9._-]{1,128})?(@sha256:[0-9a-f]{64})?$`)
	hex32   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	health  = regexp.MustCompile(`^/[\x21-\x7e]{0,199}$`)
	route   = regexp.MustCompile(`^/[A-Za-z0-9/_-]{0,99}$`)
	network = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	version = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.-]{0,39}$`)
	hostID  = regexp.MustCompile(`^[0-9a-f]{16}$`)
	file    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,120}$`)
	upper64 = regexp.MustCompile(`^[0-9A-F]{64}$`)
	lower64 = regexp.MustCompile(`^[0-9a-f]{64}$`)
	owner   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	label   = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
)

// reservedEnv are settings hosting sets itself; reservedApps host names the edge needs.
var (
	reservedEnv  = []string{"PORT", "DATABASE_URL", "PATH", "HOME"}
	reservedApps = []string{"staging", "www"}
)

// appName checks an app's name, which is also its host name (Python's SLUG and app_name).
func appName(field, value string) error {
	if slices.Contains(reservedApps, value) {
		return fmt.Errorf("%s %q is reserved for the edge", field, value)
	}
	return wire.Match(field, value, slug)
}
