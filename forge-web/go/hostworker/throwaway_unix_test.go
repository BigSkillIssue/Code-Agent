//go:build unix

package hostworker_test

// The parts of the throwaway jobs that need Unix: a named pipe where the Android bundle should be, and the
// owner that a check's and an android build's folders are handed to (checks.py and android.py hand_over).

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestANamedPipeIsNoBundleAndDoesNotHang(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	gradle(t, func(app string) error {
		path := filepath.Join(app, filepath.FromSlash(bundleInApp))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return syscall.Mkfifo(path, 0o644)
	})(d)
	source := tarball(t, filepath.Join(dir, "source.tar.gz"), androidFiles())
	o := waitFor(t, "a build that leaves a named pipe", runAsync(runnerFor(dir, d), t.Context(), bundleJob(7), source))
	if o.err != nil || o.result.OK || o.result.Error != noBundle || len(outgoingFiles(dir)) != 0 {
		t.Errorf("result = %+v, %v; want %q", o.result, o.err, noBundle)
	}
	nothingLeft(t, "a named pipe", d, dir)
}

func TestTheWorkFoldersAreHandedToTheContainersUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("handing over to another user needs root")
	}
	other := hostworker.UserIDs{UID: 1500, GID: 1500}
	for _, tc := range []struct {
		job   host.HostJob
		match func([]string) bool
		mount string // what of the work folder is mounted
	}{
		{shopJob(host.Check, 1, nil), having("forge.role=build", "runtime/python:3.12"), "server"},
		{bundleJob(7), isGradle, "android"},
	} {
		dir := t.TempDir()
		d := newDockerStandIn()
		seen := 0
		d.hook = before(tc.match, func(args []string) {
			work := filepath.Dir(strings.TrimSuffix(argAfter(args, "-v"), ":/app"))
			if filepath.Base(strings.TrimSuffix(argAfter(args, "-v"), ":/app")) != tc.mount {
				t.Errorf("%s mounts %q", tc.job.Kind, argAfter(args, "-v"))
			}
			_ = filepath.WalkDir(work, func(path string, _ fs.DirEntry, err error) error {
				if err == nil {
					seen++
					assertOwner(t, path, other)
				}
				return nil
			})
		})
		r := runnerFor(dir, d)
		r.Owner = &other
		mustRun(t, r, tc.job, tarball(t, filepath.Join(dir, "s.tgz"), androidFiles()), nil)
		if seen < 5 {
			t.Errorf("%s: %d files seen in the work folder", tc.job.Kind, seen)
		}
		nothingLeft(t, string(tc.job.Kind), d, dir)
	}
}
