//go:build !unix

package hostworker

import "os"

// plainOpen adds nothing here: the host worker runs on Linux, and this file only lets the package build on
// Windows, where CI cross-checks it.
const plainOpen = 0

// fileGroup is "0": files have no group here.
func fileGroup(os.FileInfo) string { return "0" }
