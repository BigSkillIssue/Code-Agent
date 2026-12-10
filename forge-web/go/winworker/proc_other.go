//go:build !windows

package winworker

import (
	"os/exec"
	"syscall"
)

// tree is a command's process tree: here its process group, which the command leads.
type tree struct {
	cmd *exec.Cmd
}

// newTree makes the command lead a process group of its own, and lets ctx end the whole group.
func newTree(cmd *exec.Cmd) *tree {
	t := &tree{cmd: cmd}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = t.kill
	return t
}

// started is called right after the command started; the group exists from the start.
func (t *tree) started() {}

// kill ends every process in the group.
func (t *tree) kill() error {
	if err := syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

// end ends what the command left running in its group after it ended.
func (t *tree) end() {
	_ = t.kill()
}

// reparsePoint is Windows' marker for links and junctions; other systems show links in the file mode.
func reparsePoint(string) bool { return false }
