//go:build unix

package hostworker_test

// File modes and owners on Unix (decision 11 and the fixed rules: 0600 files, 0700 folders, env files with
// O_EXCL, atomic writes that replace a link instead of following it, Lchown, Python's filter="data" modes).
//
// Ported from tests/test_host_edge.py:
//   - test_the_runner_hands_the_release_over -> TestTheRunnerHandsTheReleaseOver
// Ported from tests/test_hostworker.py, the mode checks (skipped on win32 there too):
//   - test_one_network_and_one_database_per_app (db.json 0600) and test_a_backup_dumps_the_database (the dump
//     0600) are also in runner_release_test.go and postgres_test.go; here every file of an app is checked.

import (
	"archive/tar"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestTheFilesOfAnAppAreTheWorkersOnly(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	domains := shopJob(host.Domains, 0, nil)
	domains.Domains = []string{"shop.example.org"}
	mustRun(t, r, domains, "", nil)
	if res := mustRun(t, r, shopJob(host.Backup, 0, nil), "", nil); !res.OK {
		t.Fatalf("backup = %+v", res)
	}
	app := filepath.Join(dir, "host", "apps", "shop-staging")
	for _, folder := range []string{app, filepath.Join(app, "plans"), filepath.Join(app, "backups"), filepath.Join(dir, "host", "tmp")} {
		assertMode(t, folder, 0o700)
	}
	for _, f := range []string{"state.json", "plans/1.json", "plans/1.built", "domains.json", "db.json"} {
		assertMode(t, filepath.Join(app, filepath.FromSlash(f)), 0o600)
	}
	for _, dump := range backupsOf(t, dir) {
		assertMode(t, filepath.Join(app, "backups", dump), 0o600)
	}
}

func TestEnvFilesAreMadeForTheWorkerOnlyAndRemoved(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	mustRun(t, runnerFor(dir, d), shopJob(host.Migrate, 1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), map[string]string{"MAPS_KEY": "s3cr3t"})
	d.mu.Lock()
	seen := append([]sawEnv(nil), d.envSeen...)
	d.mu.Unlock()
	if len(seen) != 4 { // the database, the migration, api and web
		t.Errorf("env files seen = %d, want 4", len(seen))
	}
	for _, s := range seen {
		if !s.mode.IsRegular() || s.mode.Perm() != 0o600 {
			t.Errorf("%s was %v when docker read it, want a regular file 0600", s.path, s.mode)
		}
		if filepath.Dir(s.path) != filepath.Join(dir, "host", "tmp") {
			t.Errorf("%s is not in <data>/tmp", s.path)
		}
		if _, err := os.Lstat(s.path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left", s.path)
		}
	}
}

func TestWriteEnvFileNeverWritesThroughWhatIsThere(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.env")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := hostworker.WriteEnvFile(link, map[string]string{"A": "1"}); err == nil {
		t.Errorf("WriteEnvFile through a link = nil")
	}
	if err := hostworker.WriteEnvFile(outside, map[string]string{"A": "1"}); err == nil {
		t.Errorf("WriteEnvFile over a file = nil (O_EXCL)")
	}
	if data, _ := os.ReadFile(outside); string(data) != "keep" {
		t.Errorf("the file behind was changed: %q", data)
	}
	fresh := filepath.Join(dir, "fresh.env")
	if err := hostworker.WriteEnvFile(fresh, map[string]string{"B": "2", "A": "x=y"}); err != nil {
		t.Fatalf("WriteEnvFile = %v", err)
	}
	if data, _ := os.ReadFile(fresh); string(data) != "A=x=y\nB=2\n" {
		t.Errorf("env file = %q, want sorted KEY=VALUE lines", data)
	}
	assertMode(t, fresh, 0o600)
	bad := filepath.Join(dir, "bad.env")
	err := hostworker.WriteEnvFile(bad, map[string]string{"A": "1", "TOKEN": "abc\ndef"})
	if err == nil || err.Error() != "the value of TOKEN holds a line break or a NUL" || strings.Contains(err.Error(), "abc") {
		t.Errorf("WriteEnvFile of a bad value = %v", err)
	}
	if _, err := os.Lstat(bad); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused env file was written")
	}
}

func TestWriteAtomicReplacesInsteadOfFollowing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new", "state.json")
	if err := hostworker.WriteAtomic(path, []byte(`{"live":1}`)); err != nil {
		t.Fatalf("WriteAtomic = %v", err)
	}
	assertMode(t, filepath.Dir(path), 0o700)
	assertMode(t, path, 0o600)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := hostworker.WriteAtomic(path, []byte(`{"live":2}`)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != `{"live":2}` {
		t.Errorf("content = %q", data)
	}
	assertMode(t, path, 0o600)
	outside := filepath.Join(dir, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "new", "domains.json")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := hostworker.WriteAtomic(link, []byte(`["a.example"]`)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(outside); string(data) != "keep" {
		t.Errorf("the link was followed: %q", data)
	}
	if info, err := os.Lstat(link); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the link was not replaced by a file: %v %v", info, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 2 {
		t.Errorf("leftovers in the folder: %v", entries)
	}
}

func TestTheRunnerHandsTheReleaseOver(t *testing.T) {
	own := hostworker.UserIDs{UID: os.Getuid(), GID: os.Getgid()}
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	r.Owner = &own
	if res := mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil); !res.OK {
		t.Fatalf("release = %+v", res)
	}
	assertOwner(t, filepath.Join(releaseDir(dir, "1"), "server", "app"), own)
	if os.Getuid() != 0 {
		t.Skip("handing over to another user needs root")
	}
	other := hostworker.UserIDs{UID: 1500, GID: 1500}
	dir = t.TempDir()
	r = runnerFor(dir, newDockerStandIn())
	r.Owner = &other
	if res := mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil); !res.OK {
		t.Fatalf("release = %+v", res)
	}
	_ = filepath.WalkDir(releaseDir(dir, "1"), func(path string, _ fs.DirEntry, err error) error {
		if err == nil {
			assertOwner(t, path, other)
		}
		return nil
	})
}

func assertOwner(t *testing.T, path string, want hostworker.UserIDs) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Errorf("lstat %s: %v", path, err)
		return
	}
	st := info.Sys().(*syscall.Stat_t)
	if int(st.Uid) != want.UID || int(st.Gid) != want.GID {
		t.Errorf("%s belongs to %d:%d, want %d:%d", path, st.Uid, st.Gid, want.UID, want.GID)
	}
}

func TestHandOverDoesNotFollowLinks(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("handing over to another user needs root")
	}
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, "release")
	if err := os.MkdirAll(filepath.Join(folder, "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(folder, "server", "link")); err != nil {
		t.Fatal(err)
	}
	other := hostworker.UserIDs{UID: 1500, GID: 1500}
	if err := hostworker.HandOver(folder, other); err != nil {
		t.Fatalf("HandOver = %v", err)
	}
	for _, p := range []string{folder, filepath.Join(folder, "server"), filepath.Join(folder, "server", "link")} {
		assertOwner(t, p, other)
	}
	assertOwner(t, outside, hostworker.UserIDs{UID: 0, GID: 0})
}

func TestUnpackGivesPythonsDataModesAndIgnoresOwners(t *testing.T) {
	entries := []tarEntry{
		{hdr: tar.Header{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o7777}},
		{hdr: tar.Header{Name: "dir/setuid", Typeflag: tar.TypeReg, Mode: 0o4755, Uid: 4242, Gid: 4242}, data: []byte("x")},
		{hdr: tar.Header{Name: "dir/setgid", Typeflag: tar.TypeReg, Mode: 0o2775}, data: []byte("x")},
		{hdr: tar.Header{Name: "dir/sticky", Typeflag: tar.TypeReg, Mode: 0o1777}, data: []byte("x")},
		{hdr: tar.Header{Name: "dir/shared", Typeflag: tar.TypeReg, Mode: 0o666}, data: []byte("x")},
		{hdr: tar.Header{Name: "dir/readonly", Typeflag: tar.TypeReg, Mode: 0o400}, data: []byte("x")},
		{hdr: tar.Header{Name: "dir/group", Typeflag: tar.TypeReg, Mode: 0o070}, data: []byte("x")},
	}
	err, target := unpackErr(t, entries)
	if err != nil {
		t.Fatalf("Unpack = %v", err)
	}
	for name, want := range map[string]os.FileMode{"setuid": 0o755, "setgid": 0o755, "sticky": 0o755, "shared": 0o644, "readonly": 0o600, "group": 0o640} {
		info, err := os.Lstat(filepath.Join(target, "dir", name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if info.Mode() != want { // no setuid, setgid or sticky bit either
			t.Errorf("%s: mode %v, want %v", name, info.Mode(), want)
		}
	}
	info, err := os.Lstat(filepath.Join(target, "dir"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || info.Mode().Perm()&0o022 != 0 {
		t.Errorf("dir: mode %v, want the default (no special bits, no g+w, o+w)", info.Mode())
	}
	assertOwner(t, filepath.Join(target, "dir", "setuid"), hostworker.UserIDs{UID: os.Getuid(), GID: os.Getgid()})
}
