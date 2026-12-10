package winworker_test

// Shared test helpers: this test binary doubles as every stand-in process (TestHelperProcess), as the Python
// tests use small Python scripts: dotnet and vpk (playTool), the Windows Sandbox for builds (sandboxStandIn,
// helpers_sandbox_test.go) and for device sessions (deviceStandIn), the sandbox's stop command, and processes
// for the runner tests (a process tree, an argv echo).

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const helperEnv = "GO_WANT_HELPER"

// project is the Python tests' PROJECT: a Windows app whose assembly is Shop.
const project = "<Project><PropertyGroup><AssemblyName>Shop</AssemblyName></PropertyGroup></Project>\n"

// trx is the Python tests' TRX.
func trx(n, passed, failed int) string {
	return `<TestRun xmlns="http://microsoft.com/schemas/VisualStudio/TeamTest/2010"><ResultSummary>` +
		fmt.Sprintf(`<Counters total="%d" passed="%d" failed="%d" /></ResultSummary></TestRun>`, n, passed, failed)
}

// program is a Windows program's headers (PE32+), with or without an Authenticode signature.
func program(signed bool) []byte {
	head := make([]byte, 1024)
	pe := 0x80
	copy(head, "MZ")
	head[0x3C] = byte(pe)
	copy(head[pe:], "PE\x00\x00")
	optional := pe + 24
	head[optional], head[optional+1] = 0x0B, 0x02
	head[optional+108] = 16
	security := optional + 112 + 8*4
	if signed {
		head[security+5] = 0x08 // 2048
	}
	return head
}

// helper is the argv that runs this test binary as the named stand-in.
func helper(mode string, args ...string) []string {
	return append([]string{os.Args[0], "-test.run=^TestHelperProcess$", "--", mode}, args...)
}

// useHelpers lets this test's child processes play their parts.
func useHelpers(t *testing.T) {
	t.Helper()
	t.Setenv(helperEnv, "1")
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	os.Exit(helperMain(args))
}

func helperMain(args []string) int {
	if len(args) == 0 {
		return 99
	}
	switch args[0] {
	case "echo": // exit code in args[1]
		wd, _ := os.Getwd()
		fmt.Println("cwd=" + wd)
		for _, kv := range os.Environ() {
			fmt.Println("env:" + kv)
		}
		fmt.Fprintln(os.Stderr, "to stderr")
		code, _ := strconv.Atoi(args[1])
		return code
	case "args":
		data, _ := json.Marshal(args[1:])
		fmt.Println(string(data))
		return 0
	case "big": // args[1] runes, then END
		n, _ := strconv.Atoi(args[1])
		fmt.Print(strings.Repeat("a", n) + "END")
		return 0
	case "badutf8":
		os.Stdout.Write([]byte("ok \xff\xfe end"))
		return 0
	case "tree": // a grandchild that beats into args[1], holding the output pipe
		child := exec.Command(os.Args[0], helper("beat", args[1])[1:]...)
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			return 98
		}
		fmt.Println("started")
		time.Sleep(60 * time.Second)
		return 0
	case "beat":
		for range 1200 {
			if f, err := os.OpenFile(args[1], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				f.WriteString("x")
				f.Close()
			}
			time.Sleep(50 * time.Millisecond)
		}
		return 0
	case "sandbox":
		return sandboxStandIn(args[1])
	case "device":
		return deviceStandIn(args[1])
	case "stop": // the sandbox's stop command: end the process in the pid file
		if note := os.Getenv("SANDBOX_STOPPED"); note != "" {
			appendLine(note, "stopped")
		}
		if job := os.Getenv("SANDBOX_AFTER_STOP"); job != "" { // what is read must come after the stop
			outs, _ := filepath.Glob(filepath.Join(job, ".sandbox", "*.out"))
			exits, _ := filepath.Glob(filepath.Join(job, ".sandbox", "*.exit"))
			for _, out := range outs {
				os.WriteFile(out, []byte("after the stop"), 0o644)
			}
			for _, exit := range exits {
				os.WriteFile(exit, []byte("5"), 0o644)
			}
		}
		if raw, err := os.ReadFile(args[1]); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
				if p, err := os.FindProcess(pid); err == nil {
					p.Kill()
				}
			}
			os.Remove(args[1])
		}
		return 0
	}
	return 97
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(line + "\n")
}

// knobs make the stand-in tools misbehave.
type knobs struct {
	testsFail    bool   // one of three tests fails
	publishFails bool   // dotnet publish exits 1
	noExe        bool   // dotnet publish writes no Shop.exe
	vpkFails     bool   // vpk exits 1 (after writing the release)
	vpkSkips     string // a release file vpk does not write
	withReleases bool   // vpk also writes the optional RELEASES
}

// playTool does what dotnet or vpk would: test writes a TRX file, publish the app's .exe, vpk pack the release.
func playTool(argv []string, k knobs) (int, string) {
	value := func(flag string) string {
		for i := range len(argv) - 1 {
			if argv[i] == flag {
				return argv[i+1]
			}
		}
		return ""
	}
	switch {
	case len(argv) >= 2 && argv[0] == "dotnet" && argv[1] == "test":
		results := value("--results-directory")
		os.MkdirAll(results, 0o755)
		failed := 0
		if k.testsFail {
			failed = 1
		}
		os.WriteFile(filepath.Join(results, "run.trx"), []byte(trx(3, 3-failed, failed)), 0o644)
		if k.testsFail {
			return 1, "Failed AccountTests.SignIn"
		}
		return 0, "Passed!"
	case len(argv) >= 2 && argv[0] == "dotnet" && argv[1] == "publish":
		if k.publishFails {
			return 1, "error CS1002: ; expected"
		}
		out := value("-o")
		os.MkdirAll(out, 0o755)
		if !k.noExe {
			os.WriteFile(filepath.Join(out, "Shop.exe"), program(false), 0o644)
		}
		os.WriteFile(filepath.Join(out, "Shop.dll"), []byte("the app"), 0o644)
		return 0, "Build succeeded."
	case len(argv) >= 2 && argv[0] == "vpk" && argv[1] == "pack":
		pairs := map[string]string{}
		for i := 2; i < len(argv)-1; i += 2 {
			pairs[argv[i]] = argv[i+1]
		}
		writeRelease(pairs["--outputDir"], pairs["--packId"], pairs["--packVersion"], k)
		if k.vpkFails {
			return 1, "vpk failed"
		}
		return 0, "vpk packed " + pairs["--packId"]
	}
	return 2, "unknown command " + strings.Join(argv, " ")
}

// writeRelease is what `vpk pack` writes (the Python tests' velopack_release).
func writeRelease(out, packID, version string, k knobs) {
	os.MkdirAll(out, 0o755)
	files := map[string][]byte{
		packID + "-win-Setup.exe":    append(program(false), "setup"...),
		packID + "-win-Portable.zip": append([]byte("PK\x05\x06"), make([]byte, 18)...),
	}
	nupkg := packID + "-" + version + "-full.nupkg"
	files[nupkg] = []byte("PK the full package " + version)
	sum := sha256.Sum256(files[nupkg])
	asset := map[string]any{"PackageId": packID, "Version": version, "Type": "Full", "FileName": nupkg,
		"Size": len(files[nupkg]), "SHA256": strings.ToUpper(hex.EncodeToString(sum[:]))}
	list, _ := json.Marshal(map[string]any{"Assets": []any{asset}})
	files["releases.win.json"] = list
	if k.withReleases {
		files["RELEASES"] = []byte("the releases")
	}
	for name, data := range files {
		if name != k.vpkSkips {
			os.WriteFile(filepath.Join(out, name), data, 0o644)
		}
	}
}

// toolbox is a Run (and the heart of fakeRunner) that plays dotnet and vpk and notes every command.
type toolbox struct {
	mu       sync.Mutex
	k        knobs
	commands [][]string
	cwds     []string
}

// run is a winworker.Run.
func (b *toolbox) run(_ context.Context, argv []string, cwd string) (int, string, error) {
	b.mu.Lock()
	b.commands = append(b.commands, append([]string(nil), argv...))
	b.cwds = append(b.cwds, cwd)
	k := b.k
	b.mu.Unlock()
	code, output := playTool(argv, k)
	return code, output, nil
}

func (b *toolbox) commandList() [][]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][]string(nil), b.commands...)
}

// entry is one member of a test archive.
type entry struct {
	name     string
	body     string
	kind     byte // tar.TypeReg when 0
	mode     int64
	linkname string
	size     int64 // declared size when not len(body)
}

// tarGz writes a tar.gz with the entries.
func tarGz(t *testing.T, path string, entries ...entry) string {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: e.mode, Linkname: e.linkname, Size: int64(len(e.body))}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// windowsSource is the packed commit of a product with a Windows app and its tests.
func windowsSource(t *testing.T, path string, extra ...entry) string {
	t.Helper()
	entries := append([]entry{
		{name: "windows/App/App.csproj", body: project},
		{name: "windows/Tests/Tests.csproj", body: "<Project />\n"},
	}, extra...)
	return tarGz(t, path, entries...)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// symlinksWork skips the test where this machine may not make symbolic links (Windows without the right).
func symlinksWork(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Symlink(dir, filepath.Join(dir, "probe")); err != nil {
		t.Skipf("this machine makes no symbolic links: %v", err)
	}
}

// waitFor polls until ok or fails after the time.
func waitFor(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited %v for %s", within, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// pythonScript is the SCRIPT of a Python worker module, for the byte-for-byte checks; skipped once the Python
// worker is gone.
func pythonScript(t *testing.T, module string) string {
	t.Helper()
	path := filepath.Join("..", "..", "packages", "winworker", "src", "forge_winworker", module)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		t.Skipf("the Python worker is gone (%s): nothing to compare with", path)
	}
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	const start = `SCRIPT = r"""`
	i := strings.Index(text, start)
	if i < 0 {
		t.Fatalf("%s has no SCRIPT", path)
	}
	rest := text[i+len(start):]
	end := strings.Index(rest, `"""`)
	return rest[:end]
}
