//go:build windows

package winworker

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tree is a command's process tree: a job object the command is put into right after it started, so its
// children (MSBuild nodes, the compiler server, vpk's helpers) are in it too. A child the command starts
// before it is in the job escapes it; the time between Start and AssignProcessToJobObject is short, and
// os/exec cannot start a process suspended. If the job cannot be made, only the command itself is killed.
type tree struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	job windows.Handle
}

// newTree hides the command's console window, keeps Ctrl+C for the worker away from it (a process group
// of its own), and lets ctx end the whole job.
func newTree(cmd *exec.Cmd) *tree {
	t := &tree{cmd: cmd}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = t.kill
	return t
}

// started puts the command into a job object that ends every process in it once its handle is closed.
func (t *tree) started() {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false,
		uint32(t.cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	err = windows.AssignProcessToJobObject(job, process)
	windows.CloseHandle(process)
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	t.mu.Lock()
	t.job = job
	t.mu.Unlock()
}

// kill ends every process in the job (only the command when there is no job).
func (t *tree) kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		return windows.TerminateJobObject(t.job, 1)
	}
	return t.cmd.Process.Kill()
}

// end closes the job, which ends what the command left running.
func (t *tree) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		windows.CloseHandle(t.job)
		t.job = 0
	}
}

// reparsePoint reports whether path is a reparse point: a symbolic link, a junction or another redirection,
// some of which Go's file modes show as neither link nor irregular.
func reparsePoint(path string) bool {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(name)
	return err == nil && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
