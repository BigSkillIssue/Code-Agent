package hostworker_test

// The packed source (build.py unpack, file_digest) and the build once per source (runner.prepare).
//
// Ported from tests/test_hostworker.py:
//   - test_sources_that_leave_their_folder_are_refused -> TestSourcesThatLeaveTheirFolderAreRefused
// The limits beyond Python (hardlinks, devices, `\`, 2 GiB, 100 000 entries, 4096 bytes) are the fixed
// rules of the orchestrator's decisions; the modes of unpacked files are in unix_test.go.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestSourcesThatLeaveTheirFolderAreRefused(t *testing.T) {
	for _, name := range []string{"../escape.txt", "/etc/cron.d/x"} {
		dir := t.TempDir()
		d := newDockerStandIn()
		source := tarball(t, filepath.Join(dir, "evil.tgz"), map[string]string{name: "x"})
		result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), source, nil)
		want := "the source was refused: " + name + ": leaves the release's folder"
		if result.OK || result.Error != want {
			t.Errorf("%s: result = %+v, want error %q", name, result, want)
		}
		if len(d.runs()) != 0 {
			t.Errorf("%s: docker ran %q", name, d.runs())
		}
		if _, err := os.Stat(filepath.Join(dir, "escape.txt")); err == nil {
			t.Errorf("%s: the file left the folder", name)
		}
	}
	dir := t.TempDir()
	linked := writeTarGz(t, filepath.Join(dir, "link.tgz"), []tarEntry{
		{hdr: tar.Header{Name: "server/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
	})
	result := mustRun(t, runnerFor(dir, newDockerStandIn()), deployJob(1, nil), linked, nil)
	if result.OK || result.Error != "the source was refused: server/link: links and devices are not unpacked" {
		t.Errorf("a symlink: result = %+v", result)
	}
}

// unpackErr unpacks the entries into a fresh folder and returns the error, which must be a *SourceError.
func unpackErr(t *testing.T, entries []tarEntry) (error, string) {
	t.Helper()
	dir := t.TempDir()
	archive := writeTarGz(t, filepath.Join(dir, "s.tgz"), entries)
	target := filepath.Join(dir, "release")
	err := hostworker.Unpack(archive, target)
	var refused *hostworker.SourceError
	if err != nil && !errors.As(err, &refused) {
		t.Errorf("Unpack error %v is no *SourceError", err)
	}
	return err, target
}

func TestUnpackRefusesLinksDevicesAndPathsThatLeave(t *testing.T) {
	cases := []struct {
		entry tarEntry
		want  string
	}{
		{tarEntry{hdr: tar.Header{Name: "a/link", Typeflag: tar.TypeSymlink, Linkname: "../../x"}}, "a/link: links and devices are not unpacked"},
		{tarEntry{hdr: tar.Header{Name: "a/hard", Typeflag: tar.TypeLink, Linkname: "server/app/main.py"}}, "a/hard: links and devices are not unpacked"},
		{tarEntry{hdr: tar.Header{Name: "dev/null", Typeflag: tar.TypeChar, Devmajor: 1, Devminor: 3}}, "dev/null: links and devices are not unpacked"},
		{tarEntry{hdr: tar.Header{Name: "dev/sda", Typeflag: tar.TypeBlock, Devmajor: 8}}, "dev/sda: links and devices are not unpacked"},
		{tarEntry{hdr: tar.Header{Name: "pipe", Typeflag: tar.TypeFifo}}, "pipe: links and devices are not unpacked"},
		{file("/etc/cron.d/x", "x"), "/etc/cron.d/x: leaves the release's folder"},
		{file("../x", "x"), "../x: leaves the release's folder"},
		{file("a/../../x", "x"), "a/../../x: leaves the release's folder"},
		{file(`a\..\..\x`, "x"), `a\..\..\x: leaves the release's folder`},
		{file(`server\app.py`, "x"), `server\app.py: leaves the release's folder`},
		{file(`\x`, "x"), `\x: leaves the release's folder`},
	}
	for _, tc := range cases {
		err, _ := unpackErr(t, []tarEntry{file("server/app/main.py", "app = 1\n"), tc.entry})
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: Unpack = %v, want %q", tc.entry.hdr.Name, err, tc.want)
		}
	}
}

func TestUnpackRefusesMoreThanTwoGiB(t *testing.T) {
	// The header promises 2 GiB + 1 and the archive ends right after it: the size alone refuses it, before
	// anything is read or written.
	dir := t.TempDir()
	path := filepath.Join(dir, "big.tgz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "big.bin", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2<<30 + 1}); err != nil {
		t.Fatal(err)
	}
	_ = gz.Close() // no data, no tar end: cut off
	_ = f.Close()
	err = hostworker.Unpack(path, filepath.Join(dir, "release"))
	if err == nil || err.Error() != "the source is larger than 2 GB" {
		t.Errorf("Unpack of 2 GiB + 1 = %v, want the source is larger than 2 GB", err)
	}
	var refused *hostworker.SourceError
	if !errors.As(err, &refused) {
		t.Errorf("%v is no *SourceError", err)
	}
}

func TestUnpackRefusesTooManyEntries(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 100 001 entries")
	}
	entries := make([]tarEntry, 0, 100_001)
	for i := range 100_001 {
		entries = append(entries, tarEntry{hdr: tar.Header{Name: "d" + itoa(i/1000) + "/" + itoa(i), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}})
	}
	err, _ := unpackErr(t, entries)
	if err == nil || err.Error() != "the source has more than 100000 entries" {
		t.Errorf("Unpack of 100 001 entries = %v", err)
	}
}

func TestUnpackRefusesLongPaths(t *testing.T) {
	long := strings.Repeat("d/", 2048) + "f" // 4097 bytes
	err, _ := unpackErr(t, []tarEntry{file(long, "x")})
	if err == nil || err.Error() != "the source has a path longer than 4096 bytes" {
		t.Errorf("Unpack of a 4097-byte path = %v", err)
	}
	ok := strings.Repeat("d/", 100) + "f"
	if err, target := unpackErr(t, []tarEntry{file(ok, "x")}); err != nil {
		t.Errorf("Unpack of a 201-byte path = %v", err)
	} else if data, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(ok))); err != nil || string(data) != "x" {
		t.Errorf("the file = %q, %v", data, err)
	}
}

func TestUnpackWritesTheFilesInsideTheTarget(t *testing.T) {
	err, target := unpackErr(t, []tarEntry{
		{hdr: tar.Header{Name: "server/", Typeflag: tar.TypeDir, Mode: 0o755}},
		file("server/app/main.py", "app = 1\n"),
		file("./web/dist/index.html", "<html></html>"),
	})
	if err != nil {
		t.Fatalf("Unpack = %v", err)
	}
	for name, want := range map[string]string{"server/app/main.py": "app = 1\n", "web/dist/index.html": "<html></html>"} {
		if data, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(name))); err != nil || string(data) != want {
			t.Errorf("%s = %q, %v", name, data, err)
		}
	}
}

func TestFileDigestIsTheLowerCaseSHA256(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.tgz")
	data := []byte("a packed release\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if got, err := hostworker.FileDigest(path); err != nil || got != hex.EncodeToString(sum[:]) {
		t.Errorf("FileDigest = %q, %v", got, err)
	}
	if _, err := hostworker.FileDigest(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Errorf("FileDigest of a missing file is no error")
	}
}

func TestABuildIsMarkedWithItsSourcesDigestAndANewSourceStartsAfresh(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	first := tarball(t, filepath.Join(dir, "1.tgz"), map[string]string{"server/old.py": "old = 1\n"})
	mustRun(t, r, shopJob(host.Migrate, 1, nil), first, nil) // built, not live: a live one is not built anew (M3)
	digest, _ := hostworker.FileDigest(first)
	marker := filepath.Join(dir, "host", "apps", "shop-staging", "plans", "1.built")
	if data, err := os.ReadFile(marker); err != nil || string(data) != digest {
		t.Errorf("plans/1.built = %q, %v; want the source's SHA-256 %q", data, err, digest)
	}
	second := tarball(t, filepath.Join(dir, "2.tgz"), nil)
	if res := mustRun(t, r, deployJob(1, nil), second, nil); !res.OK {
		t.Fatalf("release 1 again = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(releaseDir(dir, "1"), "server", "old.py")); err == nil {
		t.Errorf("the release folder was not emptied before the new source was unpacked")
	}
	if len(withLabel(d.runs(), "forge.role=build")) != 4 {
		t.Errorf("builds = %d, want 4 (two sources)", len(withLabel(d.runs(), "forge.role=build")))
	}
}

// globalHeaders is a .tar.gz with n pax global headers and the entries after them.
func globalHeaders(t *testing.T, n int, entries ...tarEntry) string {
	t.Helper()
	var one bytes.Buffer
	header := tar.NewWriter(&one)
	err := header.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "x"}})
	if err := errors.Join(err, header.Flush()); err != nil { // Flush pads it to whole blocks
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "s.tgz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	for range n {
		_, _ = gz.Write(one.Bytes())
	}
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		e.hdr.Size, e.hdr.Mode = int64(len(e.data)), 0o644
		if err := tw.WriteHeader(&e.hdr); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(e.data)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnpackCountsGlobalHeadersAsEntries(t *testing.T) {
	target := filepath.Join(t.TempDir(), "release")
	if err := hostworker.Unpack(globalHeaders(t, 1, file("a", "x")), target); err != nil || !exists(filepath.Join(target, "a")) {
		t.Errorf("Unpack with one global header, as git archive writes it = %v", err)
	}
	if testing.Short() {
		t.Skip("writes 100 000 headers")
	}
	err := hostworker.Unpack(globalHeaders(t, 100_000, file("a", "x")), filepath.Join(t.TempDir(), "release"))
	var refused *hostworker.SourceError
	if !errors.As(err, &refused) || err.Error() != "the source has more than 100000 entries" {
		t.Errorf("Unpack of 100 000 global headers and a file = %v", err)
	}
}

func TestUnpackStopsWhenTheJobEnds(t *testing.T) {
	const size = 64 << 20
	path := writeTarGz(t, filepath.Join(t.TempDir(), "s.tgz"), []tarEntry{file("big.bin", string(make([]byte, size))), file("after.txt", "x")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	target := filepath.Join(t.TempDir(), "release")
	if err := hostworker.UnpackCtx(ctx, path, target); !errors.Is(err, context.Canceled) || exists(filepath.Join(target, "big.bin")) {
		t.Errorf("Unpack after the end = %v, want context.Canceled and nothing unpacked", err)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	target = filepath.Join(t.TempDir(), "release")
	done := make(chan error, 1)
	go func() { done <- hostworker.UnpackCtx(ctx, path, target) }()
	eventually(t, "the first bytes of big.bin", func() bool {
		info, err := os.Stat(filepath.Join(target, "big.bin"))
		return err == nil && info.Size() > 0
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Unpack cut off in a file = %v, want context.Canceled", err)
	}
	if info, err := os.Stat(filepath.Join(target, "big.bin")); err == nil && info.Size() == size {
		t.Errorf("the whole file was written after the end")
	}
	if exists(filepath.Join(target, "after.txt")) {
		t.Errorf("the next file was written after the end")
	}
}

func TestUnpackRefusesAFileAndAFolderOfOneName(t *testing.T) {
	folder := tarEntry{hdr: tar.Header{Name: "a/", Typeflag: tar.TypeDir, Mode: 0o755}}
	for name, entries := range map[string][]tarEntry{
		"a file, then one below it":   {file("a", "x"), file("a/b", "y")},
		"a file, then the folder":     {file("a", "x"), folder},
		"the folder, then a file":     {folder, file("a", "x")},
		"one below, then the file":    {file("a/b", "y"), file("a", "x")},
		"a file as ./a, one below it": {file("./a", "x"), file("a/b", "y")},
	} {
		dir := t.TempDir()
		source := writeTarGz(t, filepath.Join(dir, "s.tgz"), entries)
		err := hostworker.Unpack(source, filepath.Join(dir, "release"))
		var refused *hostworker.SourceError
		if !errors.As(err, &refused) || !strings.HasPrefix(refused.Reason, "a") {
			t.Errorf("%s: Unpack = %v, want a *SourceError that names the entry", name, err)
		}
		result, err := runnerFor(dir, newDockerStandIn()).Run(context.Background(), deployJob(1, nil), source, nil)
		if err != nil || result.OK || !strings.HasPrefix(result.Error, "the source was refused: ") {
			t.Errorf("%s: Run = %+v, %v; want a refusal, not an error", name, result, err)
		}
	}
}
