//go:build !unix

package hostworker

// plainOpen adds nothing here: the host worker runs on Linux, and this file only lets the package build on
// Windows, where CI cross-checks it.
const plainOpen = 0
