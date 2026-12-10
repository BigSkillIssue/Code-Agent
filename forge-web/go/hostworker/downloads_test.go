package hostworker_test

// The Windows apps' downloads on their websites (forge_hostworker/downloads.py), the worker's side.
//
// Ported from tests/test_windows_downloads.py (the server's approval, pages and per-host lists stay in Python):
//   - test_a_release_goes_onto_the_website_after_the_admins_approval, the Downloads part (sync, offered, the
//     manifest) -> TestSyncKeepsExactlyTheListedFiles
//   - test_a_newer_release_replaces_the_older_and_a_withdrawn_one_is_gone, the Downloads part ->
//     TestANewerReleaseReplacesTheOlder and TestAWithdrawnReleaseIsGone
//   - test_a_file_that_is_not_what_forge_web_says_is_not_kept -> TestAFileThatIsNotAsDescribedIsNotKept
// The rest follows the port note, section 4 (the old folder stays on a hash error, clean-up, upper-case hash).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// upperSHA is a download's SHA-256 as Forge Web lists it: upper-case hex, as Windows prints it.
func upperSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// offer makes the stand-in list these files of an app (name -> bytes) and serve them.
func offerFiles(s *standIn, app string, files map[string][]byte) {
	s.set(func(s *standIn) {
		entry := host.AppDownloads{App: app, Files: []host.DownloadFile{}}
		for name, data := range files {
			entry.Files = append(entry.Files, host.DownloadFile{Name: name, Size: int64(len(data)), SHA256: upperSHA(data)})
			s.files[app+"/"+name] = data
		}
		apps := []host.AppDownloads{}
		for _, a := range s.downloads.Apps {
			if a.App != app {
				apps = append(apps, a)
			}
		}
		s.downloads.Apps = append(apps, entry)
	})
}

func newDownloads(t *testing.T) (*hostworker.Downloads, *standIn, *logs) {
	t.Helper()
	s := newStandIn(t, newKey(t))
	d := hostworker.NewDownloads(s.api(), filepath.Join(t.TempDir(), "downloads"))
	out := &logs{}
	d.Log = out.logger()
	return d, s, out
}

// manifest reads a folder's .files.json.
func manifest(t *testing.T, folder string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(folder, hostworker.Manifest))
	if err != nil {
		t.Fatalf("read the manifest: %v", err)
	}
	var found map[string]string
	if err := json.Unmarshal(raw, &found); err != nil {
		t.Fatalf("manifest %s: %v", raw, err)
	}
	return found
}

func TestDownloadsConstants(t *testing.T) {
	if hostworker.DownloadsRoot != "/var/lib/caddy/forge-downloads" || hostworker.Manifest != ".files.json" {
		t.Errorf("DownloadsRoot = %q, Manifest = %q", hostworker.DownloadsRoot, hostworker.Manifest)
	}
	d := hostworker.NewDownloads(&hostworker.API{}, "/r")
	if got, want := d.Folder("shop"), filepath.Join("/r", "shop", "windows"); got != want {
		t.Errorf("Folder = %q, want %q", got, want)
	}
}

func TestSyncKeepsExactlyTheListedFiles(t *testing.T) {
	d, s, _ := newDownloads(t)
	setup, nupkg := []byte("MZ the installer"), []byte("PK the full package")
	offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": setup, "Shop-1.0.1-full.nupkg": nupkg})
	if err := d.Sync(context.Background()); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	folder, ok := d.Offered("shop")
	if !ok || folder != d.Folder("shop") {
		t.Fatalf("Offered = %q, %v; want %q", folder, ok, d.Folder("shop"))
	}
	if got, _ := os.ReadFile(filepath.Join(folder, "Shop-win-Setup.exe")); !bytes.Equal(got[:2], []byte("MZ")) || !bytes.Equal(got, setup) {
		t.Errorf("Shop-win-Setup.exe = %q", got)
	}
	want := map[string]string{"Shop-win-Setup.exe": upperSHA(setup), "Shop-1.0.1-full.nupkg": upperSHA(nupkg)}
	if got := manifest(t, folder); !reflect.DeepEqual(got, want) {
		t.Errorf("manifest = %v, want %v", got, want)
	}
	assertMode(t, filepath.Join(folder, "Shop-win-Setup.exe"), 0o644)
	assertMode(t, folder, 0o755)
	assertMode(t, d.Root, 0o755)
	assertGone(t, filepath.Join(d.Root, "shop", ".windows.new"))
	assertGone(t, filepath.Join(d.Root, "shop", ".windows.old"))
	for _, r := range s.all() {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("%s %s without the host token", r.Method, r.Path)
		}
	}
	if n := len(s.seen(http.MethodGet, "/api/host/downloads/shop/Shop-win-Setup.exe")); n != 1 {
		t.Errorf("%d fetches of the installer, want 1", n)
	}
	if err := d.Sync(context.Background()); err != nil { // the same list: nothing to fetch
		t.Fatalf("second Sync = %v", err)
	}
	if n := len(s.seen(http.MethodGet, "/api/host/downloads/shop/Shop-win-Setup.exe")); n != 1 {
		t.Errorf("%d fetches after an unchanged list, want still 1", n)
	}
}

func TestNothingOfferedBeforeASync(t *testing.T) {
	d, _, _ := newDownloads(t)
	if folder, ok := d.Offered("shop"); ok {
		t.Errorf("Offered = %q before any sync, want none", folder)
	}
	if err := os.MkdirAll(d.Folder("shop"), 0o755); err != nil { // a folder without a manifest is not checked
		t.Fatal(err)
	}
	if folder, ok := d.Offered("shop"); ok {
		t.Errorf("Offered = %q without a manifest, want none", folder)
	}
}

func TestANewerReleaseReplacesTheOlder(t *testing.T) {
	d, s, _ := newDownloads(t)
	offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": []byte("MZ 1"), "Shop-1.0.1-full.nupkg": []byte("PK 1")})
	if err := d.Sync(context.Background()); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": []byte("MZ 2"), "Shop-1.0.2-full.nupkg": []byte("PK 2")})
	if err := d.Sync(context.Background()); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	folder := filepath.Join(d.Root, "shop", "windows")
	if _, err := os.Stat(filepath.Join(folder, "Shop-1.0.2-full.nupkg")); err != nil {
		t.Errorf("the new package is missing: %v", err)
	}
	assertGone(t, filepath.Join(folder, "Shop-1.0.1-full.nupkg"))
	if got, _ := os.ReadFile(filepath.Join(folder, "Shop-win-Setup.exe")); string(got) != "MZ 2" {
		t.Errorf("installer = %q, want the new one", got)
	}
	assertGone(t, filepath.Join(d.Root, "shop", ".windows.new"))
	assertGone(t, filepath.Join(d.Root, "shop", ".windows.old"))
}

func TestAWithdrawnReleaseIsGone(t *testing.T) {
	d, s, _ := newDownloads(t)
	offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": []byte("MZ")})
	offerFiles(s, "blog", map[string][]byte{"Blog-win-Setup.exe": []byte("MZ blog")})
	if err := d.Sync(context.Background()); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	readme := filepath.Join(d.Root, "README")
	if err := os.WriteFile(readme, []byte("not a folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.set(func(s *standIn) {
		// shop is withdrawn; blog lists no files any more, which is the same as nothing
		s.downloads.Apps = []host.AppDownloads{{App: "blog", Files: []host.DownloadFile{}}}
	})
	if err := d.Sync(context.Background()); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	for _, app := range []string{"shop", "blog"} {
		if folder, ok := d.Offered(app); ok {
			t.Errorf("Offered(%s) = %q after the withdrawal, want none", app, folder)
		}
		assertGone(t, filepath.Join(d.Root, app))
	}
	if _, err := os.Stat(readme); err != nil {
		t.Errorf("a file under the root was removed: %v", err)
	}
}

// TestAFileThatIsNotAsDescribedIsNotKept ports test_a_file_that_is_not_what_forge_web_says_is_not_kept: nothing
// half-checked is ever served, and another app's downloads go on.
func TestAFileThatIsNotAsDescribedIsNotKept(t *testing.T) {
	cases := map[string][]byte{
		"changed": []byte("MZ changed"), // same size as described
		"larger":  []byte("MZ installer, and more"),
		"shorter": []byte("MZ"),
	}
	described := []byte("MZ install")
	for name, served := range cases {
		t.Run(name, func(t *testing.T) {
			d, s, out := newDownloads(t)
			offerFiles(s, "blog", map[string][]byte{"Blog.exe": []byte("MZ blog")})
			offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": described})
			s.set(func(s *standIn) { s.files["shop/Shop-win-Setup.exe"] = served })
			if err := d.Sync(context.Background()); err != nil {
				t.Fatalf("Sync = %v (one app's trouble is only logged)", err)
			}
			if folder, ok := d.Offered("shop"); ok {
				t.Errorf("Offered = %q, want none", folder)
			}
			if entries, _ := os.ReadDir(filepath.Join(d.Root, "shop")); len(entries) != 0 {
				t.Errorf("shop's folder holds %v, want nothing", entries)
			}
			if _, ok := d.Offered("blog"); !ok {
				t.Errorf("blog's downloads did not arrive after shop's trouble")
			}
			if !strings.Contains(out.String(), "the downloads of shop stay as they were") {
				t.Errorf("log = %q, want the downloads of shop stay as they were", out.String())
			}
		})
	}
}

// TestABrokenUpdateKeepsTheOldRelease: the old folder stays until every new file is there and checked.
func TestABrokenUpdateKeepsTheOldRelease(t *testing.T) {
	d, s, _ := newDownloads(t)
	old := map[string][]byte{"Shop-win-Setup.exe": []byte("MZ 1")}
	offerFiles(s, "shop", old)
	if err := d.Sync(context.Background()); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": []byte("MZ 2"), "Shop-1.0.2-full.nupkg": []byte("PK 2")})
	s.set(func(s *standIn) { delete(s.files, "shop/Shop-1.0.2-full.nupkg") }) // 404 for one of them
	if err := d.Sync(context.Background()); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	folder, ok := d.Offered("shop")
	if !ok {
		t.Fatalf("the old release is no longer offered")
	}
	if got, _ := os.ReadFile(filepath.Join(folder, "Shop-win-Setup.exe")); string(got) != "MZ 1" {
		t.Errorf("installer = %q, want the old one", got)
	}
	if got := manifest(t, folder); !reflect.DeepEqual(got, map[string]string{"Shop-win-Setup.exe": upperSHA(old["Shop-win-Setup.exe"])}) {
		t.Errorf("manifest = %v, want the old one", got)
	}
	assertGone(t, filepath.Join(d.Root, "shop", ".windows.new"))
}

func TestAListTheServerRefusesIsAnError(t *testing.T) {
	d, s, _ := newDownloads(t)
	s.set(func(s *standIn) { s.listErr = http.StatusInternalServerError })
	if err := d.Sync(context.Background()); err == nil {
		t.Errorf("Sync = nil, want an error for a 500")
	}
	d.API = &hostworker.API{Server: s.srv.URL, Token: "fhw_" + testHostID + "_wrong", Version: testVersion, HTTP: s.srv.Client()}
	s.set(func(s *standIn) { s.listErr = 0 })
	if err := d.Sync(context.Background()); err == nil {
		t.Errorf("Sync with a wrong token = nil, want an error for the 401")
	}
}

func TestAnInvalidListIsAnErrorAndChangesNothing(t *testing.T) {
	d, s, _ := newDownloads(t)
	offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": []byte("MZ")})
	if err := d.Sync(context.Background()); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	s.handle(http.MethodGet+" /api/host/downloads", func(w http.ResponseWriter, r *http.Request) {
		// a lower-case hash and a name that leaves its folder: the list does not validate
		writeJSON(w, http.StatusOK, map[string]any{"apps": []any{map[string]any{"app": "shop", "files": []any{
			map[string]any{"name": "../evil.exe", "size": 2, "sha256": strings.Repeat("a", 64)}}}}})
	})
	if err := d.Sync(context.Background()); err == nil {
		t.Errorf("Sync of an invalid list = nil, want an error")
	}
	if _, ok := d.Offered("shop"); !ok {
		t.Errorf("an invalid list removed shop's downloads")
	}
	assertGone(t, filepath.Join(d.Root, "shop", "evil.exe"))
	assertGone(t, filepath.Join(d.Root, "evil.exe"))
}

// symlinkOrSkip makes link point at target, or skips where symlinks need rights the test lacks (Windows).
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra rights on Windows; the host worker runs on Linux")
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
}

// TestARootThatIsASymlinkIsRefused (review decision 2; stricter than Python, which follows it): the worker
// runs as root, so a link at the root could make it chmod or remove anything. Sync refuses and touches
// nothing behind the link.
func TestARootThatIsASymlinkIsRefused(t *testing.T) {
	d, s, _ := newDownloads(t)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(filepath.Join(elsewhere, "precious"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(d.Root), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, elsewhere, d.Root)
	offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": []byte("MZ")})
	if err := d.Sync(context.Background()); err == nil {
		t.Errorf("Sync with a symlinked root = nil, want an error")
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "precious")); err != nil {
		t.Errorf("the folder behind the link lost precious: %v", err)
	}
	assertGone(t, filepath.Join(elsewhere, "shop"))
	assertMode(t, elsewhere, 0o700)
	if n := len(s.seen(http.MethodGet, "/api/host/downloads/shop/Shop-win-Setup.exe")); n != 0 {
		t.Errorf("%d downloads into a symlinked root, want none", n)
	}
}

// TestASymlinkedAppFolderIsNeverFollowed (review decision 2; stricter than Python): neither the clean-up nor
// a new release writes or removes anything behind a link under the root.
func TestASymlinkedAppFolderIsNeverFollowed(t *testing.T) {
	for _, offered := range []bool{false, true} {
		t.Run(fmt.Sprintf("offered=%v", offered), func(t *testing.T) {
			d, s, _ := newDownloads(t)
			if err := os.MkdirAll(d.Root, 0o755); err != nil {
				t.Fatal(err)
			}
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.MkdirAll(elsewhere, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(elsewhere, "precious"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			symlinkOrSkip(t, elsewhere, filepath.Join(d.Root, "shop"))
			if offered {
				offerFiles(s, "shop", map[string][]byte{"Shop-win-Setup.exe": []byte("MZ")})
			}
			_ = d.Sync(context.Background()) // an error or a logged warning are both fine
			entries, err := os.ReadDir(elsewhere)
			if err != nil || len(entries) != 1 || entries[0].Name() != "precious" {
				t.Errorf("behind the link: %v, %v; want only precious", entries, err)
			}
			assertMode(t, elsewhere, 0o700)
		})
	}
}
