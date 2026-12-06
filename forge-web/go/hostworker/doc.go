// Package hostworker is the Linux host worker: it joins a Forge Web server, long-polls for jobs and runs
// them in gVisor containers, next to Postgres, the Caddy edge and the WireGuard mesh.
package hostworker
