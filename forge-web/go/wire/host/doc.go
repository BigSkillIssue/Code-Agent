// Package host holds what Forge Web and a host worker send each other: jobs and their plans, poll
// requests and answers, results, the join, usage reports, downloads, the WireGuard mesh and blobs
// (Python: forge_hostworker.wire, mesh_wire and blob_wire). Every type has Validate, which checks what
// the Python model checks; json.Unmarshal fills in the Python defaults and json.Marshal writes every
// field.
package host
