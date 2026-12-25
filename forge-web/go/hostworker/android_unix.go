//go:build unix

package hostworker

import "syscall"

// plainOpen are the flags that open a file a build left: a link at its end is refused, and a named pipe
// does not wait for a writer.
const plainOpen = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
