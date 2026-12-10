package winworker_test

// Ported from test_winworker.py::test_the_steps_and_checks_on_their_own (unpack, assembly_name, counted,
// safe_parts; the BuildParams/PackParams checks are in wire/win/release_test.go, the token in runner_test.go),
// plus the rules of build.py the Python tests reach only through whole builds (zip_app, unzip_app,
// zip_release, tail) and the tar limits of decision 7.

import (
	"archive/tar"
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
)

func isSourceError(t *testing.T, err error, prefix string) {
	t.Helper()
	var source *winworker.SourceError
	if !errors.As(err, &source) {
		t.Fatalf("error = %v (%T), want a *SourceError", err, err)
	}
	if !strings.HasPrefix(err.Error(), prefix) {
		t.Errorf("error = %q, want it to start with %q", err, prefix)
	}
}

const unpackFailed = "the packed commit cannot be unpacked: "

func TestUnpackAndAssemblyName(t *testing.T) {
	dir := t.TempDir()
	archive := tarGz(t, filepath.Join(dir, "source.tar.gz"),
		entry{name: "./", kind: tar.TypeDir, mode: 0o755},
		entry{name: "./windows/App/App.csproj", body: project},
		entry{name: "README.md", body: "lehm"},
		entry{name: "docs/", kind: tar.TypeDir, mode: 0o755})
	target := filepath.Join(dir, "src")
	if err := winworker.Unpack(archive, target); err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	if got := readFile(t, filepath.Join(target, "README.md")); got != "lehm" {
		t.Errorf("README.md = %q", got)
	}
	if info, err := os.Stat(filepath.Join(target, "docs")); err != nil || !info.IsDir() {
		t.Errorf("docs/ was not made: %v", err)
	}
	name, err := winworker.AssemblyName(filepath.Join(target, "windows", "App", "App.csproj"))
	if err != nil || name != "Shop" {
		t.Errorf("AssemblyName = %q, %v; want Shop", name, err)
	}
}

func TestAssemblyNameMustBeLettersAndDigits(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"<AssemblyName> Shop2 </AssemblyName>":                         "Shop2",
		"<AssemblyName>\n  Lehm\n</AssemblyName>":                      "Lehm",
		`<AssemblyName>..\evil</AssemblyName>`:                         "",
		"<AssemblyName>2Shop</AssemblyName>":                           "",
		"<AssemblyName>My Shop</AssemblyName>":                         "",
		"<AssemblyName></AssemblyName>":                                "",
		"<Project />":                                                  "",
		"<AssemblyName>" + strings.Repeat("a", 41) + "</AssemblyName>": "",
	}
	for text, want := range cases {
		path := filepath.Join(dir, "App.csproj")
		writeFile(t, path, text)
		got, err := winworker.AssemblyName(path)
		if want == "" {
			if err == nil {
				t.Errorf("%q: got %q, want an error", text, got)
				continue
			}
			isSourceError(t, err, "windows/App/App.csproj needs an <AssemblyName> of letters and digits")
		} else if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", text, got, err, want)
		}
	}
}

func TestUnpackRefusesWhatLeavesTheFolder(t *testing.T) {
	cases := map[string]entry{
		"parent":       {name: "../evil.txt", body: "x"},
		"deep parent":  {name: "a/../../evil.txt", body: "x"},
		"absolute":     {name: "/etc/evil", body: "x"},
		"symlink":      {name: "link", kind: tar.TypeSymlink, linkname: "/etc/passwd"},
		"inner link":   {name: "link", kind: tar.TypeSymlink, linkname: "README.md"},
		"hard link":    {name: "hard", kind: tar.TypeLink, linkname: "README.md"},
		"device":       {name: "dev", kind: tar.TypeChar},
		"fifo":         {name: "fifo", kind: tar.TypeFifo},
		"colon":        {name: "a:b.txt", body: "x"},
		"reserved":     {name: "windows/CON.txt", body: "x"},
		"reserved low": {name: "lpt1", body: "x"},
		"ending dot":   {name: "x.", body: "x"},
		"ending space": {name: "dir /x", body: "x"},
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			archive := tarGz(t, filepath.Join(dir, "s.tar.gz"), entry{name: "README.md", body: "ok"}, bad)
			err := winworker.Unpack(archive, filepath.Join(dir, "deep", "src"))
			isSourceError(t, err, unpackFailed)
			if exists(filepath.Join(dir, "evil.txt")) || exists(filepath.Join(dir, "deep", "evil.txt")) {
				t.Errorf("a file was written outside the target")
			}
		})
	}
}

func TestUnpackRefusesWhatIsNotATarGz(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "s.tar.gz"), "not gzip at all")
	isSourceError(t, winworker.Unpack(filepath.Join(dir, "s.tar.gz"), filepath.Join(dir, "src")), unpackFailed)
	isSourceError(t, winworker.Unpack(filepath.Join(dir, "missing.tar.gz"), filepath.Join(dir, "src")), unpackFailed)
}

func TestUnpackLimits(t *testing.T) {
	dir := t.TempDir()
	archive := tarGz(t, filepath.Join(dir, "s.tar.gz"),
		entry{name: "a/", kind: tar.TypeDir}, entry{name: "a/one", body: strings.Repeat("1", 60)},
		entry{name: "a/two", body: strings.Repeat("2", 60)})
	if err := winworker.UnpackLimited(archive, filepath.Join(dir, "ok"), 120, 3); err != nil {
		t.Errorf("at the limits: %v", err)
	}
	err := winworker.UnpackLimited(archive, filepath.Join(dir, "big"), 119, 3)
	isSourceError(t, err, unpackFailed+"it is larger than 119 bytes")
	err = winworker.UnpackLimited(archive, filepath.Join(dir, "many"), 1000, 2)
	isSourceError(t, err, unpackFailed+"it has more than 2 entries")
	if winworker.MaxUnpacked != 4<<30 || winworker.MaxEntries != 200_000 {
		t.Errorf("limits = %d bytes, %d entries; want 4 GiB and 200000", winworker.MaxUnpacked, winworker.MaxEntries)
	}
}

func TestUnpackDropsSpecialModeBits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits to drop")
	}
	dir := t.TempDir()
	archive := tarGz(t, filepath.Join(dir, "s.tar.gz"), entry{name: "run.sh", body: "#!/bin/sh\n", mode: 0o4777})
	if err := winworker.Unpack(archive, filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "src", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode(); mode&(os.ModeSetuid|os.ModeSetgid|0o022) != 0 || mode&0o600 != 0o600 {
		t.Errorf("mode = %v, want no set-uid and no group/other write, owner read and write", mode)
	}
}

func TestCounted(t *testing.T) {
	results := t.TempDir()
	writeFile(t, filepath.Join(results, "a.trx"), trx(5, 4, 1))
	passed, failed, err := winworker.Counted(results)
	if err != nil || passed != 4 || failed != 1 {
		t.Errorf("Counted = %d, %d, %v; want 4, 1", passed, failed, err)
	}
	writeFile(t, filepath.Join(results, "b.trx"), `<TestRun><Counters total="2" passed="2" /></TestRun>`)
	writeFile(t, filepath.Join(results, "c.txt"), trx(9, 9, 9))
	passed, failed, err = winworker.Counted(results)
	if err != nil || passed != 6 || failed != 1 {
		t.Errorf("Counted with a second file = %d, %d, %v; want 6, 1", passed, failed, err)
	}
	passed, failed, err = winworker.Counted(filepath.Join(results, "none"))
	if err != nil || passed != 0 || failed != 0 {
		t.Errorf("Counted without results = %d, %d, %v; want 0, 0", passed, failed, err)
	}
}

func TestSafeParts(t *testing.T) {
	good := map[string][]string{
		"app/sub/Shop.dll":  {"sub", "Shop.dll"},
		"app/Shop.exe":      {"Shop.exe"},
		"app/CONSOLE.txt":   {"CONSOLE.txt"},
		"app/COM10":         {"COM10"},
		"app/.hidden/a b.x": {".hidden", "a b.x"},
	}
	for name, want := range good {
		got, err := winworker.SafeParts(name)
		if err != nil || strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("SafeParts(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	bad := []string{"app/../x", "/app/x", `app\x`, "app/CON.txt", "app/a:b", "other/x", "app", "app/",
		"app/x/..", "app/nul", "app/Com1.dll", "app/LPT9/x", "app/aux.", "app/x.", "app/x ", "icon.ico"}
	for _, name := range bad {
		_, err := winworker.SafeParts(name)
		if err == nil {
			t.Errorf("SafeParts(%q) passed", name)
			continue
		}
		isSourceError(t, err, "the published app has a file outside its folder: "+name)
	}
	long := "other/" + strings.Repeat("x", 300)
	_, err := winworker.SafeParts(long)
	if err == nil || err.Error() != "the published app has a file outside its folder: "+long[:200] {
		t.Errorf("SafeParts of a long name = %v, want the name cut to 200", err)
	}
}

func zipNames(t *testing.T, path string) map[string]zip.FileHeader {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	names := map[string]zip.FileHeader{}
	for _, f := range r.File {
		names[f.Name] = f.FileHeader
	}
	return names
}

func TestZipAppAndUnzipApp(t *testing.T) {
	dir := t.TempDir()
	publish := filepath.Join(dir, "publish")
	writeFile(t, filepath.Join(publish, "Shop.exe"), "MZ the app")
	writeFile(t, filepath.Join(publish, "sub", "Shop.dll"), "the dll")
	writeFile(t, filepath.Join(dir, "App.ico"), "an icon")
	target := filepath.Join(dir, "app.zip")
	size, err := winworker.ZipApp(publish, filepath.Join(dir, "App.ico"), target)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(target); info == nil || info.Size() != size {
		t.Errorf("size = %d, want the ZIP's size", size)
	}
	names := zipNames(t, target)
	if len(names) != 3 || names["app/Shop.exe"].Method != zip.Deflate || names["icon.ico"].Name == "" {
		t.Errorf("entries = %v, want app/Shop.exe, app/sub/Shop.dll and icon.ico, deflated", names)
	}
	if _, ok := names["app/sub/Shop.dll"]; !ok {
		t.Errorf("app/sub/Shop.dll is missing (always with /)")
	}
	icon, err := winworker.UnzipApp(target, filepath.Join(dir, "out"), filepath.Join(dir, "icon.ico"))
	if err != nil || icon != filepath.Join(dir, "icon.ico") {
		t.Fatalf("UnzipApp = %q, %v", icon, err)
	}
	if readFile(t, filepath.Join(dir, "out", "sub", "Shop.dll")) != "the dll" || readFile(t, icon) != "an icon" {
		t.Errorf("unpacked files differ")
	}
	if _, err := winworker.ZipApp(publish, "", filepath.Join(dir, "plain.zip")); err != nil {
		t.Fatal(err)
	}
	icon, err = winworker.UnzipApp(filepath.Join(dir, "plain.zip"), filepath.Join(dir, "out2"), filepath.Join(dir, "i2.ico"))
	if err != nil || icon != "" || exists(filepath.Join(dir, "i2.ico")) {
		t.Errorf("without an icon: %q, %v", icon, err)
	}
}

func TestZipAppLeavesLinksOut(t *testing.T) {
	symlinksWork(t)
	dir := t.TempDir()
	publish := filepath.Join(dir, "publish")
	writeFile(t, filepath.Join(publish, "Shop.exe"), "MZ")
	writeFile(t, filepath.Join(dir, "secret"), "secret")
	os.Symlink(filepath.Join(dir, "secret"), filepath.Join(publish, "secret.txt"))
	os.Symlink(dir, filepath.Join(publish, "outside"))
	if _, err := winworker.ZipApp(publish, "", filepath.Join(dir, "app.zip")); err != nil {
		t.Fatal(err)
	}
	if names := zipNames(t, filepath.Join(dir, "app.zip")); len(names) != 1 {
		t.Errorf("entries = %v, want only app/Shop.exe", names)
	}
}

func makeZip(t *testing.T, path string, add func(w *zip.Writer)) string {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	add(w)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func put(w *zip.Writer, name, body string) {
	f, _ := w.Create(name)
	io.WriteString(f, body)
}

func TestUnzipAppRefuses(t *testing.T) {
	dir := t.TempDir()
	outside := makeZip(t, filepath.Join(dir, "outside.zip"), func(w *zip.Writer) {
		put(w, "app/Shop.exe", "MZ")
		put(w, "app/../escape.exe", "MZ")
	})
	_, err := winworker.UnzipApp(outside, filepath.Join(dir, "p1"), filepath.Join(dir, "i1"))
	isSourceError(t, err, "the published app has a file outside its folder: app/../escape.exe")
	bigIcon := makeZip(t, filepath.Join(dir, "icon.zip"), func(w *zip.Writer) {
		put(w, "icon.ico", strings.Repeat("i", int(winworker.MaxIcon)+1))
	})
	_, err = winworker.UnzipApp(bigIcon, filepath.Join(dir, "p2"), filepath.Join(dir, "i2"))
	isSourceError(t, err, "the published app has a file outside its folder: icon.ico")
	// declared sizes count before an entry is read: a small file, then one that says it has 5 GiB
	huge := makeZip(t, filepath.Join(dir, "huge.zip"), func(w *zip.Writer) {
		put(w, "app/Shop.exe", "MZ")
		w.CreateRaw(&zip.FileHeader{Name: "app/big.bin", Method: zip.Store, UncompressedSize64: 5 << 30})
	})
	_, err = winworker.UnzipApp(huge, filepath.Join(dir, "p3"), filepath.Join(dir, "i3"))
	isSourceError(t, err, "the published app is larger than a pack job takes")
	writeFile(t, filepath.Join(dir, "broken.zip"), "PK not a zip")
	_, err = winworker.UnzipApp(filepath.Join(dir, "broken.zip"), filepath.Join(dir, "p4"), filepath.Join(dir, "i4"))
	isSourceError(t, err, "the published app cannot be unpacked: ")
}

func TestZipRelease(t *testing.T) {
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	for _, name := range []string{"Shop-win-Setup.exe", "releases.win.json", "unrelated.txt"} {
		writeFile(t, filepath.Join(release, name), "data of "+name)
	}
	target := filepath.Join(dir, "upload.zip")
	size, err := winworker.ZipRelease(release, []string{"Shop-win-Setup.exe", "releases.win.json"}, target)
	if err != nil {
		t.Fatal(err)
	}
	r, err := zip.OpenReader(target)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var names []string
	for _, f := range r.File {
		names = append(names, f.Name)
		if f.Method != zip.Store {
			t.Errorf("%s is not stored", f.Name)
		}
	}
	if strings.Join(names, ",") != "Shop-win-Setup.exe,releases.win.json" {
		t.Errorf("entries = %q, want the names in order, flat", names)
	}
	if info, _ := os.Stat(target); info == nil || info.Size() != size {
		t.Errorf("size = %d, want the ZIP's size", size)
	}
}

func TestTailKeepsTheLastCharacters(t *testing.T) {
	if got := winworker.Tail("short"); got != "short" {
		t.Errorf("Tail = %q", got)
	}
	long := strings.Repeat("ä", 25_000) + "end"
	got := winworker.Tail(long)
	if n := len([]rune(got)); n != winworker.TailChars || !strings.HasSuffix(got, "end") || !strings.HasPrefix(got, "ä") {
		t.Errorf("Tail kept %d runes (%q…), want the last 20000 characters", n, got[:4])
	}
}
