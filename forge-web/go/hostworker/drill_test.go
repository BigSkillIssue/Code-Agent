package hostworker_test

// The restore drill (backup.py restore_drill): the job's source is an FBK1 backup; it is opened, its database
// restored into a throwaway PostgreSQL and its files counted, never unpacked. Nothing of it stays.
//
// Ported from tests/test_host_ops.py:
//   - test_the_restore_drill_reads_a_backup_back -> TestTheRestoreDrillReadsABackupBack
// The rest follows backup.py. Where Python raised tarfile's error (an archive inside that is broken), Go
// answers "the backup cannot be read as an archive".

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const (
	noArchive   = "the backup cannot be read as an archive"
	doesNotOpen = "the backup does not open (wrong key, or changed)"
)

var (
	isRestore = having("exec", "pg_restore")
	isCount   = having("exec", "psql")
)

// drill is one restore drill of a backup in a fresh folder.
type drill struct {
	d      *dockerStandIn
	r      *hostworker.HostRunner
	dir    string
	key    []byte
	values map[string]string
}

func newDrill(t *testing.T) *drill {
	t.Helper()
	dir := t.TempDir()
	d := newDockerStandIn()
	key, values := backupKey(t)
	return &drill{d: d, r: runnerFor(dir, d), dir: dir, key: key, values: values}
}

// seal encrypts plain as the backup the job brings.
func (dr *drill) seal(t *testing.T, plain []byte) string {
	t.Helper()
	path, sealed := filepath.Join(dr.dir, "plain"), filepath.Join(dr.dir, "backup.fbk")
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fwcrypto.EncryptFile(dr.key, path, sealed); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	return sealed
}

// run drills the source and checks that nothing is left.
func (dr *drill) run(t *testing.T, what, source string) host.JobResult {
	t.Helper()
	result := mustRun(t, dr.r, shopJob(host.RestoreDrill, 0, nil), source, dr.values)
	nothingLeft(t, what, dr.d, dr.dir)
	neverShown(t, what, dr.d, result, dr.values["BACKUP_KEY"])
	if _, err := os.Stat(source); err != nil {
		t.Errorf("%s: the source is the client's to remove: %v", what, err)
	}
	return result
}

// goodBackup is backup.tar with a dump and three entries of files.
func goodBackup(t *testing.T) []byte {
	files := plainTar(t, tarEntry{hdr: tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}}, file("./photo.jpg", "JPEG"),
		tarEntry{hdr: tar.Header{Name: "./latest", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}})
	return plainTar(t, file("db.dump", "PGDMP a dump"), file("files.tar", string(files)))
}

func TestTheRestoreDrillReadsABackupBack(t *testing.T) {
	r, d, dir := releasedWithFiles(t)
	_, values := backupKey(t)
	if res := mustRun(t, r, shopJob(host.Archive, 0, nil), "", values); !res.OK {
		t.Fatalf("archive = %+v", res)
	}
	source := filepath.Join(dir, "backup.fbk")
	if err := os.Rename(filepath.Join(dir, "host", "outgoing", jobA+".fbk"), source); err != nil {
		t.Fatal(err)
	}
	drilled := mustRun(t, r, shopJob(host.RestoreDrill, 0, nil), source, values)
	if c := oneCheck(t, "drill", drilled); !drilled.OK || c != (host.CheckState{Name: "restore", OK: true, Detail: "0 tables, 1 entries of files"}) {
		t.Fatalf("drill = %+v", drilled)
	}
	network := onlyInternalNetwork(t, d, "forge-drill-")
	database := databaseRun(t, d)
	if !slices.ContainsFunc(database, func(a string) bool { return strings.HasSuffix(a, ":/restore/db.dump:ro") }) {
		t.Errorf("the dump is not mounted read-only: %q", database)
	}
	restore := d.indexOf(func(c []string) bool { return len(c) > 1 && c[1] == network+"-db" && slices.Contains(c, "pg_restore") })
	if restore < 0 || d.callsOf("")[restore][len(d.callsOf("")[restore])-1] != "/restore/db.dump" {
		t.Errorf("no pg_restore of the dump: %q", d.callsOf("exec"))
	}
	removedInOrder(t, d, network)
	nothingLeft(t, "after a drill", d, dir)
	stillRunning(t, "a drill", d)
	_, wrong := backupKey(t)
	if refused := mustRun(t, r, shopJob(host.RestoreDrill, 0, nil), source, wrong); refused.OK || refused.Error != doesNotOpen {
		t.Errorf("with a wrong key = %+v", refused)
	}
}

func TestTheDrillsCommandsAreRestoreds(t *testing.T) {
	dr := newDrill(t)
	d := dr.d
	source := dr.seal(t, goodBackup(t))
	work := filepath.Join(dr.dir, "host", "drills", jobA)
	restored := answers(reply{isRestore, res(0, "", "pg_restore: done")}, reply{isCount, res(0, " 7\n", "")})
	seeDump := before(having("forge.role=database"), func([]string) {
		// The container's root is another user than the worker (userns-remap) and must read the dump, as in
		// Python (0644); the folder above keeps everybody else out.
		assertMode(t, work, 0o700)
		assertMode(t, filepath.Join(work, "db.dump"), 0o644)
		if data, _ := os.ReadFile(filepath.Join(work, "db.dump")); string(data) != "PGDMP a dump" {
			t.Errorf("db.dump = %q", data)
		}
	})
	d.hook = func(ctx context.Context, args []string) (hostworker.DockerResult, error, bool) {
		_, _, _ = seeDump(ctx, args)
		return restored(ctx, args)
	}
	result := dr.run(t, "a drill", source)
	want := []host.CheckState{{Name: "restore", OK: true, Detail: "7 tables, 3 entries of files"}}
	if !result.OK || !reflect.DeepEqual(result.Checks, want) || result.LogTail != "pg_restore: done" || result.Release != 0 {
		t.Errorf("result = %+v, want %+v", result, want)
	}
	network := onlyInternalNetwork(t, d, "forge-drill-")
	db, envFile := envFileOut(t, databaseRun(t, d))
	if want := inMemoryDatabase(network, filepath.Join(work, "db.dump")+":/restore/db.dump:ro"); !reflect.DeepEqual(db, want) {
		t.Errorf("database =\n%q\nwant\n%q", db, want)
	}
	if filepath.Dir(envFile) != filepath.Join(dr.dir, "host", "tmp") {
		t.Errorf("the env file is %s, want it in <data>/tmp", envFile)
	}
	name := network + "-db"
	execs := [][]string{
		{"exec", name, "pg_isready", "-h", "127.0.0.1", "-U", "app", "-d", "app"},
		{"exec", name, "pg_restore", "--no-owner", "-U", "app", "-d", "app", "/restore/db.dump"},
		{"exec", name, "psql", "-U", "app", "-d", "app", "-tAc",
			"select count(*) from information_schema.tables where table_schema = 'public'"},
	}
	if got := d.callsOf("exec"); !reflect.DeepEqual(got, execs) {
		t.Errorf("execs = %q, want %q", got, execs)
	}
	if got := d.limitOf(isRestore); got != 3600 {
		t.Errorf("pg_restore has %d s, want 3600", got)
	}
}

func TestADrillThatDoesNotRestoreSaysSo(t *testing.T) {
	for _, tc := range []struct {
		name           string
		prepare        func(d *dockerStandIn)
		err, hint, log string
		checks         []host.CheckState
	}{
		{"pg_restore fails", func(d *dockerStandIn) {
			d.hook = answers(reply{isRestore, res(1, "", "pg_restore: error: input file is too short")})
		}, "pg_restore failed", "", "pg_restore: error: input file is too short", nil},
		{"pg_restore takes too long", func(d *dockerStandIn) { d.overtime = isRestore },
			"pg_restore failed", "", "docker exec took longer than 3600s", nil},
		{"the database does not start", func(d *dockerStandIn) { d.fail["postgres:16"] = true },
			"the check's database could not start: npm ERR! build failed", "see the Docker daemon's log", "", nil},
		{"the count fails", func(d *dockerStandIn) { d.hook = answers(reply{isCount, res(2, "", "psql: error: closed")}) },
			"", "", "", []host.CheckState{{Name: "restore", OK: false, Detail: "0 tables, 3 entries of files"}}},
	} {
		dr := newDrill(t)
		source := dr.seal(t, goodBackup(t))
		tc.prepare(dr.d)
		result := dr.run(t, tc.name, source)
		if result.OK || result.Error != tc.err || result.Hint != tc.hint || result.LogTail != tc.log ||
			len(result.Checks) != len(tc.checks) || (len(tc.checks) > 0 && !reflect.DeepEqual(result.Checks, tc.checks)) {
			t.Errorf("%s: result = %+v, want error %q, hint %q, log %q, checks %+v", tc.name, result, tc.err, tc.hint, tc.log, tc.checks)
		}
	}
}

func TestADamagedBackupIsNotRestored(t *testing.T) {
	const chunk = 1<<20 + 16 // CHUNK and its tag
	large := plainTar(t, file("db.dump", "PGDMP"+strings.Repeat("x", 2<<20+100)))
	for name, tc := range map[string]struct {
		damage func(data []byte) []byte
		want   string
	}{
		"changed":                   {func(b []byte) []byte { b[500] ^= 1; return b }, doesNotOpen},
		"changed in its last chunk": {func(b []byte) []byte { b[len(b)-1] ^= 1; return b }, doesNotOpen},
		"cut off after a chunk":     {func(b []byte) []byte { return b[:12+2*chunk] }, "the backup is cut off"},
		"cut off in a chunk":        {func(b []byte) []byte { return b[:len(b)-5] }, doesNotOpen},
		"only its header":           {func(b []byte) []byte { return b[:12] }, "the backup is cut off"},
		"reordered": {func(b []byte) []byte {
			return slices.Concat(b[:12], b[12+chunk:12+2*chunk], b[12:12+chunk], b[12+2*chunk:])
		}, doesNotOpen},
		"no backup": {func(b []byte) []byte { return append([]byte("PK\x03\x04"), b[4:]...) }, "not a Forge backup"},
		"empty":     {func([]byte) []byte { return nil }, "not a Forge backup"},
	} {
		dr := newDrill(t)
		source := dr.seal(t, large)
		data, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(source, tc.damage(data), 0o600); err != nil {
			t.Fatal(err)
		}
		result := dr.run(t, name, source)
		if result.OK || result.Error != tc.want || len(result.Checks) != 0 {
			t.Errorf("%s: result = %+v, want %q", name, result, tc.want)
		}
		if runs := dr.d.runs(); len(runs) != 0 {
			t.Errorf("%s: docker ran %q", name, runs)
		}
	}
}

func TestABackupThatIsNoArchiveOrHoldsNoDatabase(t *testing.T) {
	good := string(plainTar(t, file("./photo.jpg", "JPEG")))
	link := func(name, to string, kind byte) tarEntry {
		return tarEntry{hdr: tar.Header{Name: name, Typeflag: kind, Linkname: to}}
	}
	noDatabase := "the backup holds no database"
	for name, tc := range map[string]struct {
		plain []byte
		want  string
	}{
		"garbage":                 {bytes.Repeat([]byte("PGDMP JPEG "), 200), noArchive},
		"cut off inside":          {goodBackup(t)[:515], noArchive},
		"files.tar is garbage":    {plainTar(t, file("db.dump", "PGDMP"), file("files.tar", strings.Repeat("JPEG", 300))), noArchive},
		"files.tar is cut off":    {plainTar(t, file("db.dump", "PGDMP"), file("files.tar", good[:515])), noArchive},
		"an empty archive":        {plainTar(t), noDatabase},
		"only files":              {plainTar(t, file("files.tar", good)), noDatabase},
		"another name":            {plainTar(t, file("db.dump.bak", "PGDMP"), file("sub/db.dump", "PGDMP")), noDatabase},
		"a symlink for a dump":    {plainTar(t, link("db.dump", "/etc/passwd", tar.TypeSymlink), file("files.tar", good)), noDatabase},
		"a hardlink for a dump":   {plainTar(t, file("x", "PGDMP"), link("db.dump", "x", tar.TypeLink)), noDatabase},
		"a folder for a dump":     {plainTar(t, tarEntry{hdr: tar.Header{Name: "db.dump", Typeflag: tar.TypeDir, Mode: 0o755}}), noDatabase},
		"a named pipe for a dump": {plainTar(t, link("db.dump", "", tar.TypeFifo)), noDatabase},
	} {
		dr := newDrill(t)
		result := dr.run(t, name, dr.seal(t, tc.plain))
		if result.OK || result.Error != tc.want {
			t.Errorf("%s: result = %+v, want %q", name, result, tc.want)
		}
		if runs := dr.d.runs(); len(runs) != 0 {
			t.Errorf("%s: docker ran %q", name, runs)
		}
	}
}

func TestADrillWritesOnlyTheDumpOfABackup(t *testing.T) {
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(victim), "evil-absolute")
	link := func(name, to string, kind byte) tarEntry {
		return tarEntry{hdr: tar.Header{Name: name, Typeflag: kind, Linkname: to}}
	}
	dr := newDrill(t)
	var seen []string
	dr.d.hook = before(having("forge.role=database"), func([]string) {
		_ = filepath.WalkDir(filepath.Join(dr.dir, "host", "drills"), func(path string, _ os.DirEntry, err error) error {
			if err == nil {
				seen = append(seen, filepath.Base(path))
			}
			return nil
		})
	})
	source := dr.seal(t, plainTar(t,
		link("db.dump", victim, tar.TypeSymlink), // a link first, the file of the same name after it
		link("evil-link", victim, tar.TypeSymlink),
		link("evil-hard", "db.dump", tar.TypeLink),
		file("../evil-up", "x"), file("../../../evil-up", "x"), file("sub/evil", "x"),
		file(filepath.ToSlash(outside), "x"),
		file("db.dump", "PGDMP a dump"),
		file("files.tar", string(plainTar(t, file("../evil-inner", "x"), file("/evil-inner", "x")))),
	))
	result := dr.run(t, "foreign entries", source)
	if c := oneCheck(t, "foreign entries", result); !result.OK || c.Detail != "0 tables, 2 entries of files" {
		t.Errorf("result = %+v, want the dump restored and two entries counted", result)
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Errorf("the drill wrote through a link of the backup: %q", data)
	}
	if !slices.Contains(seen, "db.dump") || slices.ContainsFunc(seen, func(n string) bool { return strings.Contains(n, "evil") || n == "sub" }) {
		t.Errorf("the drill's folder held %q, want no other entry of the backup", seen)
	}
	for _, root := range []string{dr.dir, filepath.Dir(victim)} {
		_ = filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
			if err == nil && strings.HasPrefix(filepath.Base(path), "evil") {
				t.Errorf("the drill wrote %s", path)
			}
			return nil
		})
	}
}

func TestABackupWithoutFilesHasNoEntries(t *testing.T) {
	for name, entries := range map[string][]tarEntry{
		"no files.tar":       {file("db.dump", "PGDMP")},
		"an empty files.tar": {file("files.tar", string(plainTar(t))), file("db.dump", "PGDMP")},
	} {
		dr := newDrill(t)
		result := dr.run(t, name, dr.seal(t, plainTar(t, entries...)))
		if c := oneCheck(t, name, result); !result.OK || c.Detail != "0 tables, 0 entries of files" {
			t.Errorf("%s: result = %+v", name, result)
		}
	}
}

func TestACancelledDrillLeavesNothing(t *testing.T) {
	for what, at := range map[string]func([]string) bool{
		"waiting for the db": having("pg_isready"), "during pg_restore": isRestore, "during the count": isCount,
	} {
		dr := newDrill(t)
		cutOff(t, what, dr.r, dr.d, dr.dir, at, shopJob(host.RestoreDrill, 0, nil), dr.seal(t, goodBackup(t)), dr.values)
		removedInOrder(t, dr.d, onlyInternalNetwork(t, dr.d, "forge-drill-"))
	}
}
