package hostworker_test

// Backups that leave the host (backup.py archive_job, make_archive, pack_files, backup_key): the database and
// the files are packed, encrypted as FBK1 under the app's own key and left in <data>/outgoing/<job id>.fbk for
// the client to upload; nothing readable stays, however the job ends.
//
// Ported from tests/test_host_ops.py:
//   - test_a_backup_is_encrypted_before_it_leaves_the_host -> TestABackupIsEncryptedBeforeItLeavesTheHost
//   - test_encryption_round_trips_in_chunks, test_a_changed_cut_off_or_wrongly_keyed_backup_does_not_open: ported
//     with UW04 (crypto/fbk1_test.go); the drill's answers to broken backups are in drill_test.go.
// The rest follows backup.py, the texts word for word.

import (
	"archive/tar"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const noKey, noKeyHint = "the job came without the app's backup key", "ask Forge Web again"

var (
	isDump = having("exec", "pg_dump")
	isPack = having("tar", "-cf")
)

// backupKey is a fresh key of an app and the job's values that carry it.
func backupKey(t *testing.T) ([]byte, map[string]string) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key, map[string]string{"BACKUP_KEY": base64.StdEncoding.EncodeToString(key)}
}

// releasedWithFiles is a runner with release 1 of shop live, which keeps files.
func releasedWithFiles(t *testing.T) (*hostworker.HostRunner, *dockerStandIn, string) {
	t.Helper()
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	files := func(p *host.DeployPlan) { p.StorageGB = 1 }
	if res := mustRun(t, r, deployJob(1, files), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil); !res.OK {
		t.Fatalf("release = %+v", res)
	}
	return r, d, dir
}

// member is one entry of a tar and what it holds.
type member struct {
	hdr  tar.Header
	data []byte
}

// membersOf reads a tar.
func membersOf(t *testing.T, what string, data []byte) []member {
	t.Helper()
	var all []member
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return all
		}
		if err != nil {
			t.Fatalf("%s is no tar: %v", what, err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("%s: %s: %v", what, hdr.Name, err)
		}
		all = append(all, member{*hdr, body})
	}
}

// openBackup decrypts <data>/outgoing/<jobA>.fbk and returns its dump and its files' tar.
func openBackup(t *testing.T, dir string, key []byte) (dump, files []byte) {
	t.Helper()
	plain := filepath.Join(t.TempDir(), "plain.tar")
	if err := fwcrypto.DecryptFile(key, filepath.Join(dir, "host", "outgoing", jobA+".fbk"), plain); err != nil {
		t.Fatalf("the backup does not open: %v", err)
	}
	packed, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}
	all := membersOf(t, "backup.tar", packed)
	if len(all) != 2 || all[0].hdr.Name != "db.dump" || all[1].hdr.Name != "files.tar" ||
		all[0].hdr.Typeflag != tar.TypeReg || all[1].hdr.Typeflag != tar.TypeReg {
		t.Fatalf("backup.tar holds %+v, want the files db.dump and files.tar", all)
	}
	return all[0].data, all[1].data
}

func TestABackupIsEncryptedBeforeItLeavesTheHost(t *testing.T) {
	r, d, dir := releasedWithFiles(t)
	key, values := backupKey(t)
	result := mustRun(t, r, shopJob(host.Archive, 0, nil), "", values)
	if !result.OK || result.Release != 1 || result.Error != "" {
		t.Fatalf("archive = %+v", result)
	}
	sealed := filepath.Join(dir, "host", "outgoing", jobA+".fbk")
	data, err := os.ReadFile(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("FBK1")) || bytes.Contains(data, []byte("PGDMP")) || bytes.Contains(data, []byte("JPEG")) {
		t.Errorf("the backup is no FBK1 file, or readable")
	}
	if c := oneCheck(t, "archive", result); c != (host.CheckState{Name: "archive", OK: true, Detail: fmt.Sprintf("%d bytes", len(data))}) {
		t.Errorf("check = %+v, want archive with %d bytes", c, len(data))
	}
	dump, files := openBackup(t, dir, key)
	if !bytes.HasPrefix(dump, []byte("PGDMP")) {
		t.Errorf("db.dump = %q", dump)
	}
	if inner := membersOf(t, "files.tar", files); len(inner) != 1 || inner[0].hdr.Name != "./photo.jpg" || string(inner[0].data) != "JPEG" {
		t.Errorf("files.tar holds %+v, want ./photo.jpg", inner)
	}
	if !d.called("exec", shopDB, "pg_dump", "-U", "app", "-d", "app", "-Fc") {
		t.Errorf("no pg_dump: %q", d.callsOf("exec"))
	}
	assertMode(t, sealed, 0o600)
	assertMode(t, filepath.Dir(sealed), 0o700)
	nothingLeft(t, "after an archive", d, dir)
	neverShown(t, "an archive", d, result, values["BACKUP_KEY"], string(key))

	without := mustRun(t, r, shopJob(host.Archive, 0, nil), "", nil)
	if without.OK || without.Error != noKey || without.Hint != noKeyHint {
		t.Errorf("without a key = %+v", without)
	}
}

func TestTheFilesArePackedWithoutANetworkOrRights(t *testing.T) {
	r, d, dir := releasedWithFiles(t)
	_, values := backupKey(t)
	work := filepath.Join(dir, "host", "archives", jobA)
	d.hook = before(isPack, func([]string) {
		// What is readable meanwhile, only the worker can read.
		assertMode(t, work, 0o700)
		entries, _ := os.ReadDir(work)
		if len(entries) == 0 {
			t.Errorf("nothing in %s while the files are packed", work)
		}
		for _, e := range entries {
			assertMode(t, filepath.Join(work, e.Name()), 0o600)
		}
	})
	if res := mustRun(t, r, shopJob(host.Archive, 0, nil), "", values); !res.OK {
		t.Fatalf("archive = %+v", res)
	}
	want := []string{"run", "--rm", "--runtime=runsc", "--cap-drop", "ALL", "--network", "none",
		"--security-opt", "no-new-privileges", "-v", "forge-shop-staging-files:/data:ro", "--label", jobLabel,
		"runtime/python:3.12", "tar", "-C", "/data", "-cf", "-", "."}
	if !d.called(want...) {
		t.Errorf("runs = %q, want %q", d.runs(), want)
	}
	if !d.called("volume", "inspect", "forge-shop-staging-files") {
		t.Errorf("the volume was not looked for: %q", d.callsOf("volume"))
	}
	if dump, pack := d.limitOf(isDump), d.limitOf(isPack); dump != 3600 || pack != 3600 {
		t.Errorf("pg_dump has %d s and tar %d s, want 3600 each", dump, pack)
	}
	ready, dump := d.indexOf(having("pg_isready")), d.indexOf(isDump)
	if ready < 0 || dump < ready {
		t.Errorf("pg_isready is call %d, pg_dump %d", ready, dump)
	}
}

func TestAnAppWithoutFilesGetsAnEmptyTar(t *testing.T) {
	r, d, dir := released(t)
	key, values := backupKey(t)
	if res := mustRun(t, r, shopJob(host.Archive, 0, nil), "", values); !res.OK {
		t.Fatalf("archive = %+v", res)
	}
	if _, files := openBackup(t, dir, key); len(membersOf(t, "files.tar", files)) != 0 || len(files) == 0 {
		t.Errorf("files.tar has %d bytes and entries, want an empty tar", len(files))
	}
	if d.indexOf(isPack) >= 0 {
		t.Errorf("tar ran without a volume")
	}
}

func TestAnArchiveNeedsALiveReleaseWithADatabase(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	_, values := backupKey(t)
	result := mustRun(t, runnerFor(dir, d), shopJob(host.Archive, 0, nil), "", values)
	if result.OK || result.Error != "the app has no live release on this host" || result.Hint != "" {
		t.Errorf("without a release = %+v", result)
	}

	r, d, dir := released(t)
	d.mu.Lock()
	delete(d.containers, shopDB)
	d.mu.Unlock()
	result = mustRun(t, r, shopJob(host.Archive, 0, nil), "", values)
	if result.OK || result.Error != "the app has no database on this host" || result.Hint != "nothing to back up" {
		t.Errorf("without a database = %+v", result)
	}
	if d.indexOf(isDump) >= 0 || len(outgoingFiles(dir)) != 0 {
		t.Errorf("an archive without a database: calls %q, outgoing %v", d.callsOf("exec"), outgoingFiles(dir))
	}
	nothingLeft(t, "without a database", d, dir)
}

// badKeys are values of BACKUP_KEY that Python's b64decode(validate=True) and the length check refuse.
func badKeys() map[string]string {
	raw := bytes.Repeat([]byte{0xfb, 0xef, 0xff, 0x51}, 9) // "++//" in base64, "--__" in base64url
	good := base64.StdEncoding.EncodeToString(raw[:32])
	return map[string]string{
		"empty":           "",
		"31 bytes":        base64.StdEncoding.EncodeToString(raw[:31]),
		"33 bytes":        base64.StdEncoding.EncodeToString(raw[:33]),
		"no base64":       "s3cr3t! but no base64 at all, sorry.",
		"url-safe":        base64.URLEncoding.EncodeToString(raw[:32]),
		"no padding":      strings.TrimRight(good, "="),
		"a line break":    good + "\n",
		"a break inside":  good[:20] + "\r\n" + good[20:],
		"a leading space": " " + good,
		"hex":             strings.Repeat("0123456789abcdef", 4),
	}
}

func TestABadBackupKeyIsRefusedWithoutItsValue(t *testing.T) {
	r, d, dir := released(t)
	source := filepath.Join(dir, "backup.fbk")
	if err := os.WriteFile(source, []byte("FBK1"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(name string, kind host.JobKind, source string, values map[string]string) {
		t.Helper()
		result := mustRun(t, r, shopJob(kind, 0, nil), source, values)
		if result.OK || result.Error != noKey || result.Hint != noKeyHint || result.LogTail != "" || len(result.Checks) != 0 {
			t.Errorf("%s, %s = %+v, want %q", kind, name, result, noKey)
		}
		if value := values["BACKUP_KEY"]; strings.TrimSpace(value) != "" {
			neverShown(t, name, d, result, strings.TrimSpace(value))
		}
	}
	bad := badKeys()
	for name, value := range bad {
		values := map[string]string{"BACKUP_KEY": value}
		check(name, host.Archive, "", values)
		check(name, host.RestoreDrill, source, values)
	}
	check("missing", host.Archive, "", map[string]string{"OTHER": "x"})
	check("missing", host.RestoreDrill, source, map[string]string{"OTHER": "x"})
	if d.indexOf(isDump) >= 0 || len(d.internalNetworks()) != 0 || len(outgoingFiles(dir)) != 0 {
		t.Errorf("a job without a key still worked: %q", d.callsOf(""))
	}
	nothingLeft(t, "without a key", d, dir)
}

func TestAFailedArchiveLeavesNothing(t *testing.T) {
	long := strings.Repeat("ö", 700) + "END"
	for _, tc := range []struct {
		name, wantError, hint string
		prepare               func(d *dockerStandIn)
	}{
		{"pg_dump fails", "pg_dump failed: pg_dump: error: connection refused", "see `docker logs forge-shop-staging-db`",
			func(d *dockerStandIn) {
				d.hook = answers(reply{isDump, res(1, "PGDMP half a dump", "pg_dump: error: connection refused\n")})
			}},
		{"pg_dump says a lot", "pg_dump failed: " + strings.Repeat("ö", 497) + "END", "see `docker logs forge-shop-staging-db`",
			func(d *dockerStandIn) { d.hook = answers(reply{isDump, res(1, "", long)}) }},
		{"pg_dump takes too long", "pg_dump failed: docker exec took longer than 3600s", "see `docker logs forge-shop-staging-db`",
			func(d *dockerStandIn) { d.overtime = isDump }},
		{"tar fails", "the app's files could not be packed: " + strings.Repeat("ö", 297) + "END", "see the Docker daemon's log",
			func(d *dockerStandIn) { d.hook = answers(reply{isPack, res(2, "half a JPEG", long)}) }},
		{"tar takes too long", "the app's files could not be packed: docker run took longer than 3600s", "see the Docker daemon's log",
			func(d *dockerStandIn) { d.overtime = isPack }},
	} {
		r, d, dir := releasedWithFiles(t)
		tc.prepare(d)
		_, values := backupKey(t)
		result := mustRun(t, r, shopJob(host.Archive, 0, nil), "", values)
		if result.OK || result.Error != tc.wantError || result.Hint != tc.hint {
			t.Errorf("%s: result = %+v, want %q", tc.name, result, tc.wantError)
		}
		if files := outgoingFiles(dir); len(files) != 0 {
			t.Errorf("%s: %v waits for an upload", tc.name, files)
		}
		nothingLeft(t, tc.name, d, dir)
		neverShown(t, tc.name, d, result, values["BACKUP_KEY"])
	}
}

func TestACancelledArchiveLeavesNothing(t *testing.T) {
	for what, at := range map[string]func([]string) bool{
		"waiting for the db": having("pg_isready"), "during pg_dump": isDump, "while packing the files": isPack,
	} {
		r, d, dir := releasedWithFiles(t)
		_, values := backupKey(t)
		cutOff(t, what, r, d, dir, at, shopJob(host.Archive, 0, nil), "", values)
		stillRunning(t, what, d)
	}
}

func TestAnArchiveLeavesTheAppsOwnBackupsAlone(t *testing.T) {
	r, d, dir := released(t)
	_, values := backupKey(t)
	if res := mustRun(t, r, shopJob(host.Archive, 0, nil), "", values); !res.OK {
		t.Fatalf("archive = %+v", res)
	}
	if got := backupsOf(t, dir); len(got) != 0 {
		t.Errorf("an archive wrote the dumps before migrations: %v", got)
	}
	if files := outgoingFiles(dir); !slices.Equal(files, []string{jobA + ".fbk"}) {
		t.Errorf("outgoing = %v, want only the backup", files)
	}
	stillRunning(t, "an archive", d)
}
