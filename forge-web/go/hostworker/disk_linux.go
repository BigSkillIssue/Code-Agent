//go:build linux

package hostworker

import "golang.org/x/sys/unix"

// DiskUsage is the real DiskFunc: the free bytes an unprivileged writer may use (f_bavail, as Python's
// shutil.disk_usage counts) and the file system's size, for the file system that holds path.
func DiskUsage(path string) (free, total uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	block := uint64(st.Frsize)
	if block == 0 {
		block = uint64(st.Bsize)
	}
	return st.Bavail * block, st.Blocks * block, nil
}
