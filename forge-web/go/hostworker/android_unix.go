//go:build unix

package hostworker

import (
	"os"
	"strconv"
	"syscall"
)

// plainOpen are the flags that open a file a build left: a link at its end is refused, and a named pipe
// does not wait for a writer.
const plainOpen = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// fileGroup is the id of a file's group: the emulator's user joins /dev/kvm's to use it.
func fileGroup(info os.FileInfo) string {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return strconv.FormatUint(uint64(stat.Gid), 10)
	}
	return "0"
}
