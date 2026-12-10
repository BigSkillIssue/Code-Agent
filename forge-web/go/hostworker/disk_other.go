//go:build !linux

package hostworker

import "errors"

// DiskUsage is the real DiskFunc. The host worker runs on Linux only; this stub lets the program build on
// darwin and windows (CI cross-builds it there), and every caller treats its error as "not known".
func DiskUsage(string) (free, total uint64, err error) {
	return 0, 0, errors.New("disk space is known on Linux only")
}
