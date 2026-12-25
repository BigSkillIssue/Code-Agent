package hostworker_test

// Helpers for the throwaway jobs' tests (UW06b: check, archive, restore_drill, sql, android): matchers and
// answers for the stand-in, jobs that are cut off or outlive a command's time limit, and what must be gone
// after every job, however it ended.

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const jobLabel = "forge.job=" + jobA

// having matches a docker call that has all these arguments.
func having(words ...string) func([]string) bool {
	return func(args []string) bool {
		for _, w := range words {
			if !slices.Contains(args, w) {
				return false
			}
		}
		return true
	}
}

// reply is what the stand-in answers to the calls that match.
type reply struct {
	match  func([]string) bool
	result hostworker.DockerResult
}

// answers is a hook that gives the first matching reply; every other call goes to the stand-in.
func answers(replies ...reply) func(context.Context, []string) (hostworker.DockerResult, error, bool) {
	return func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		for _, r := range replies {
			if r.match(args) {
				return r.result, nil, true
			}
		}
		return hostworker.DockerResult{}, nil, false
	}
}

// before is a hook that calls do before a matching call is answered by the stand-in.
func before(match func([]string) bool, do func(args []string)) func(context.Context, []string) (hostworker.DockerResult, error, bool) {
	return func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if match(args) {
			do(args)
		}
		return hostworker.DockerResult{}, nil, false
	}
}

// limitOf is the time the first matching call had, in whole seconds (0: none, -1: no such call).
func (d *dockerStandIn) limitOf(match func([]string) bool) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, c := range d.calls {
		if match(c) {
			return int(d.limits[i].Round(time.Second) / time.Second)
		}
	}
	return -1
}

// indexOf is where the first matching call is among all calls (-1: nowhere).
func (d *dockerStandIn) indexOf(match func([]string) bool) int {
	return slices.IndexFunc(d.callsOf(""), match)
}

// internalNetworks are the names of the `network create --internal` calls.
func (d *dockerStandIn) internalNetworks() []string {
	var names []string
	for _, c := range d.callsOf("network") {
		if len(c) > 2 && c[1] == "create" && c[2] == "--internal" {
			names = append(names, c[len(c)-1])
		}
	}
	return names
}

// onlyInternalNetwork is the one throwaway network a job made: <prefix><12 hex digits> (token_hex(6)), made
// with Python's arguments and the job's label (the start of the worker finds what a crash left by it).
func onlyInternalNetwork(t *testing.T, d *dockerStandIn, prefix string) string {
	t.Helper()
	made := d.internalNetworks()
	if len(made) != 1 {
		t.Fatalf("internal networks = %q, want one", made)
	}
	token, ok := strings.CutPrefix(made[0], prefix)
	if !ok || len(token) != 12 || strings.Trim(token, "0123456789abcdef") != "" {
		t.Errorf("network %q, want %s and 12 hex digits", made[0], prefix)
	}
	if !d.called("network", "create", "--internal", "--label", "forge.app=shop", "--label", jobLabel, made[0]) {
		t.Errorf("network calls = %q", d.callsOf("network"))
	}
	return made[0]
}

// removedInOrder checks that the throwaway database was removed before its network: docker keeps a network
// that a container is still on.
func removedInOrder(t *testing.T, d *dockerStandIn, network string) {
	t.Helper()
	db := d.indexOf(func(c []string) bool { return slices.Equal(c, []string{"rm", "-f", network + "-db"}) })
	net := d.indexOf(func(c []string) bool { return slices.Equal(c, []string{"network", "rm", network}) })
	if db < 0 || net < db {
		t.Errorf("rm -f of the database is call %d, network rm call %d: want both, in this order", db, net)
	}
}

// databaseRun is the `docker run` of the one throwaway database a job made (the app's own aside).
func databaseRun(t *testing.T, d *dockerStandIn) []string {
	t.Helper()
	runs := withLabel(withLabel(d.runs(), "forge.role=database"), jobLabel)
	if len(runs) != 1 {
		t.Fatalf("throwaway databases = %q, want one", runs)
	}
	return runs[0]
}

// inMemoryDatabase is the throwaway database's argv, its env file as "<env-file>".
func inMemoryDatabase(network string, mounts ...string) []string {
	args := []string{"run", "-d", "--name", network + "-db", "--runtime=runsc", "--cap-drop", "ALL",
		"--cap-add", "CHOWN", "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER", "--cap-add", "SETGID", "--cap-add", "SETUID",
		"--security-opt", "no-new-privileges", "--restart", "unless-stopped", "--network", network,
		"--memory", "512m", "--pids-limit", "256", "--read-only", "--tmpfs", "/tmp", "--tmpfs", "/var/run/postgresql",
		"--tmpfs", "/var/lib/postgresql/data"}
	for _, m := range mounts {
		args = append(args, "-v", m)
	}
	return append(args, "--env-file", "<env-file>", "--label", "forge.app=shop", "--label", "forge.role=database",
		"--label", jobLabel, "postgres:16")
}

// nothingLeft checks what must hold after every throwaway job, however it ended: its work folder and env
// files are gone, nothing readable of a backup is on the host, and none of its containers and networks is left.
func nothingLeft(t *testing.T, what string, d *dockerStandIn, dir string) {
	t.Helper()
	data := filepath.Join(dir, "host")
	for _, name := range []string{"tmp", "checks", "drills", "android", "archives"} {
		if left, _ := os.ReadDir(filepath.Join(data, name)); len(left) != 0 {
			t.Errorf("%s: %s is left in <data>/%s", what, left, name)
		}
	}
	_ = filepath.WalkDir(data, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return nil
		}
		text, _ := os.ReadFile(path)
		if bytes.Contains(text, []byte("PGDMP")) || bytes.Contains(text, []byte("JPEG")) {
			t.Errorf("%s: %s holds the app's data in the clear", what, path)
		}
		return nil
	})
	for _, name := range d.containerNames() {
		if c, _ := d.container(name); c.labels["forge.job"] != "" {
			t.Errorf("%s: the job's container %s is left (%v)", what, name, c.labels)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for name := range d.networks {
		if strings.HasPrefix(name, "forge-check-") || strings.HasPrefix(name, "forge-drill-") {
			t.Errorf("%s: the network %s is left", what, name)
		}
	}
}

// outgoingFiles are the files that wait for their upload.
func outgoingFiles(dir string) []string {
	entries, _ := os.ReadDir(filepath.Join(dir, "host", "outgoing"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// cutOff runs a job, cancels it when the stand-in holds the call that matches at, and checks that Run
// returns context.Canceled and that nothing of the job is left.
func cutOff(t *testing.T, what string, r *hostworker.HostRunner, d *dockerStandIn, dir string, at func([]string) bool,
	job host.HostJob, source string, values map[string]string) {
	t.Helper()
	d.mu.Lock()
	d.block, d.blocked = at, make(chan []string, 8)
	blocked := d.blocked
	d.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan outcome, 1)
	go func() {
		result, err := r.Run(ctx, job, source, values)
		done <- outcome{result, err}
	}()
	select {
	case <-blocked:
	case o := <-done:
		t.Errorf("%s: the job ended before that: %+v, %v", what, o.result, o.err)
		return
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: not reached within 10 s", what)
	}
	cancel()
	o := waitFor(t, what, done)
	if !errors.Is(o.err, context.Canceled) {
		t.Errorf("%s: Run = %+v, %v; want context.Canceled", what, o.result, o.err)
	}
	nothingLeft(t, what, d, dir)
	if files := outgoingFiles(dir); len(files) != 0 {
		t.Errorf("%s: %v waits for an upload", what, files)
	}
}

// neverShown checks that no secret is in the result, in any docker argument or in any env file.
func neverShown(t *testing.T, what string, d *dockerStandIn, result host.JobResult, secrets ...string) {
	t.Helper()
	shown, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var argv strings.Builder
	for _, c := range d.callsOf("") {
		argv.WriteString(strings.Join(c, " ") + "\n")
	}
	d.mu.Lock()
	for _, seen := range d.envSeen {
		argv.WriteString(seen.text)
	}
	d.mu.Unlock()
	for _, s := range secrets {
		if bytes.Contains(shown, []byte(s)) {
			t.Errorf("%s: the result shows a secret: %s", what, shown)
		}
		if strings.Contains(argv.String(), s) {
			t.Errorf("%s: docker was given a secret", what)
		}
	}
}

// plainTar packs the entries as an uncompressed tar.
func plainTar(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := e.hdr
		if hdr.Typeflag == tar.TypeReg {
			hdr.Size = int64(len(e.data))
		}
		if hdr.Mode == 0 {
			hdr.Mode = 0o644
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatalf("tar header %s: %v", hdr.Name, err)
		}
		if _, err := tw.Write(e.data); err != nil {
			t.Fatalf("tar data %s: %v", hdr.Name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// oneCheck is the result's only check, or a zero one with an error.
func oneCheck(t *testing.T, what string, result host.JobResult) host.CheckState {
	t.Helper()
	if len(result.Checks) != 1 {
		t.Errorf("%s: checks = %+v, want one", what, result.Checks)
		return host.CheckState{}
	}
	return result.Checks[0]
}
