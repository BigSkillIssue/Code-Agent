package winworker_test

// test_winworker_sandbox.py: test_the_sandbox_sees_only_the_job_and_the_tools,
// test_a_sandbox_that_never_starts_or_never_ends_is_stopped, test_links_left_in_the_job_folder_fail_the_command,
// test_a_whole_build_runs_in_sandboxes (against BuildJob instead of a live server: the server's side is not
// UW08) and test_paths_the_config_and_the_modes (inside and config; mode_problem is in cmd_test.go). The
// sandbox is this test binary (sandboxStandIn), the stop command too.

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
)

// machine is the stand-in sandbox, dotnet's and vpk's folders, and where the sandbox notes what it saw.
type machine struct {
	dotnet, tools, work, record, pid, stopped string
}

func newMachine(t *testing.T) machine {
	t.Helper()
	dir := t.TempDir()
	m := machine{dotnet: filepath.Join(dir, "dotnet"), tools: filepath.Join(dir, "tools"), work: filepath.Join(dir, "work"),
		record: filepath.Join(dir, "seen.jsonl"), pid: filepath.Join(dir, "pid"), stopped: filepath.Join(dir, "stopped")}
	writeFile(t, filepath.Join(m.dotnet, "dotnet"), "the dotnet stand-in")
	writeFile(t, filepath.Join(m.tools, "vpk"), "the vpk stand-in")
	os.MkdirAll(m.work, 0o755)
	useHelpers(t)
	t.Setenv("SANDBOX_RECORD", m.record)
	t.Setenv("SANDBOX_PID", m.pid)
	t.Setenv("SANDBOX_STOPPED", m.stopped)
	t.Setenv("SANDBOX_MODE", "run")
	t.Setenv("WIN_WORKER_TOKEN", "fww_never_in_a_sandbox")
	return m
}

func (m machine) runner(start time.Duration) *winworker.SandboxRunner {
	s := winworker.NewSandboxRunner(m.work)
	s.Launcher = helper("sandbox")
	s.Stops = [][]string{helper("stop", m.pid)}
	s.Tools = []string{m.dotnet, m.tools}
	s.StartTimeout = start
	s.Poll = 20 * time.Millisecond
	return s
}

func (m machine) seen(t *testing.T) []sandboxSeen {
	t.Helper()
	f, err := os.Open(m.record)
	if err != nil {
		t.Fatalf("the sandbox never started: %v", err)
	}
	defer f.Close()
	var all []sandboxSeen
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var s sandboxSeen
		if err := json.Unmarshal(lines.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		all = append(all, s)
	}
	return all
}

func TestTheSandboxSeesOnlyTheJobAndTheTools(t *testing.T) {
	m := newMachine(t)
	sandbox := m.runner(30 * time.Second)
	job, err := sandbox.Prepare(context.Background(), strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(job, "src"), 0o755)
	code, output, err := sandbox.Run(context.Background(),
		[]string{"dotnet", "publish", "App.csproj", "-o", filepath.Join(job, "out")}, filepath.Join(job, "src"))
	if err != nil || code != 0 || strings.TrimSpace(output) != "Build succeeded." {
		t.Fatalf("Run = %d, %q, %v", code, output, err)
	}
	if !exists(filepath.Join(job, "out", "Shop.exe")) {
		t.Errorf("the sandbox did not write through the job's folder")
	}
	all := m.seen(t)
	if len(all) != 1 {
		t.Fatalf("%d sandboxes, want 1", len(all))
	}
	var wsb wsbFile
	if err := xml.Unmarshal([]byte(all[0].Wsb), &wsb); err != nil {
		t.Fatal(err)
	}
	shared := map[string][2]string{}
	for _, f := range wsb.Folders {
		shared[f.Host] = [2]string{f.There, f.ReadOnly}
	}
	want := map[string][2]string{job: {`C:\job`, "false"}, m.dotnet: {`C:\forge-tools\0`, "true"},
		m.tools: {`C:\forge-tools\1`, "true"}}
	if !reflect.DeepEqual(shared, want) {
		t.Errorf("shared folders = %v, want %v", shared, want)
	}
	for name, value := range map[string]string{"vGPU": wsb.VGPU, "AudioInput": wsb.AudioInput, "VideoInput": wsb.VideoInput,
		"PrinterRedirection": wsb.PrinterRedirection, "ClipboardRedirection": wsb.ClipboardRedirection} {
		if value != "Disable" {
			t.Errorf("%s = %q, want Disable", name, value)
		}
	}
	if wsb.ProtectedClient != "Enable" || wsb.Networking != "Enable" || wsb.MemoryInMB != 8192 {
		t.Errorf("wsb = %+v, want a protected client with networking and 8192 MB", wsb)
	}
	var req sandboxRequest
	if err := json.Unmarshal(all[0].Request, &req); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(req.Argv, []string{"dotnet", "publish", "App.csproj", "-o", `C:\job\out`}) {
		t.Errorf("argv = %q", req.Argv)
	}
	wantEnv := map[string]string{"DOTNET_CLI_TELEMETRY_OPTOUT": "1", "DOTNET_NOLOGO": "1", "KIOTA_TUTORIAL_ENABLED": "false",
		"NUGET_PACKAGES": `C:\job\.nuget`, "DOTNET_ROOT": `C:\forge-tools\0`}
	if req.Cwd != `C:\job\src` || !reflect.DeepEqual(req.Env, wantEnv) ||
		!reflect.DeepEqual(req.Path, []string{`C:\forge-tools\0`, `C:\forge-tools\1`}) {
		t.Errorf("request = %+v", req)
	}
	for _, name := range all[0].Env {
		if strings.EqualFold(name, "WIN_WORKER_TOKEN") {
			t.Errorf("the sandbox got %s", name)
		}
	}
	if raw, _ := json.Marshal(all[0]); strings.Contains(string(raw), "fww_never_in_a_sandbox") {
		t.Errorf("the token reached the sandbox")
	}
	if err := sandbox.Remove(job); err != nil || exists(job) {
		t.Errorf("Remove = %v", err)
	}
}

func TestTheScriptHasABOMAndItsNonce(t *testing.T) {
	m := newMachine(t)
	sandbox := m.runner(30 * time.Second)
	job, _ := sandbox.Prepare(context.Background(), strings.Repeat("d", 32))
	if _, _, err := sandbox.Run(context.Background(), []string{"dotnet", "test"}, job); err != nil {
		t.Fatal(err)
	}
	seen := m.seen(t)[0]
	var wsb wsbFile
	xml.Unmarshal([]byte(seen.Wsb), &wsb)
	nonce := strings.TrimSuffix(wsb.Command[strings.LastIndex(wsb.Command, `\`)+1:], ".ps1")
	if len(nonce) != 16 || strings.Trim(nonce, "0123456789abcdef") != "" {
		t.Errorf("nonce = %q, want 16 hex digits", nonce)
	}
	if !seen.Ps1BOM || seen.Ps1 != winworker.SandboxScript(nonce) {
		t.Errorf("the .ps1 (BOM %v) is not SandboxScript(%q)", seen.Ps1BOM, nonce)
	}
	if seen.Wsb != winworker.WsbConfig(job, sandbox.Tools, nonce, 8192) {
		t.Errorf("the .wsb is not WsbConfig's")
	}
	script := winworker.SandboxScript("abc")
	for _, part := range []string{"$nonce = 'abc'", `$control = 'C:\job\.sandbox'`, "shutdown.exe /s /t 0", "try {", "} catch {"} {
		if !strings.Contains(script, part) {
			t.Errorf("SandboxScript lacks %q", part)
		}
	}
	if strings.Contains(script, "@@NONCE@@") || strings.Contains(script, "{{") {
		t.Errorf("SandboxScript left a placeholder")
	}
}

// TestSandboxScriptIsPythons: decision 5, the job script behaves as Python's, so it is Python's text with the
// nonce in it.
func TestSandboxScriptIsPythons(t *testing.T) {
	python := pythonScript(t, "sandbox.py")
	var b strings.Builder
	for i := 0; i < len(python); i++ {
		switch {
		case strings.HasPrefix(python[i:], "{{"):
			b.WriteByte('{')
			i++
		case strings.HasPrefix(python[i:], "}}"):
			b.WriteByte('}')
			i++
		case strings.HasPrefix(python[i:], "{nonce}"):
			b.WriteString("0123abcd4567ef89")
			i += len("{nonce}") - 1
		default:
			b.WriteByte(python[i])
		}
	}
	if got := winworker.SandboxScript("0123abcd4567ef89"); got != b.String() {
		t.Errorf("SandboxScript differs from Python's SCRIPT.format:\n got %q\nwant %q", got, b.String())
	}
}

func TestTheSandboxOutputAndExitCode(t *testing.T) {
	cases := map[string]int{"0\r\n": 0, "7": 7, "-1073741510\r\n": -1073741510, "abc": 1, "": 1, "1.5": 1}
	for exit, want := range cases {
		m := newMachine(t)
		t.Setenv("SANDBOX_EXIT", exit)
		sandbox := m.runner(30 * time.Second)
		job, _ := sandbox.Prepare(context.Background(), strings.Repeat("e", 32))
		code, output, err := sandbox.Run(context.Background(), []string{"dotnet", "test", "--results-directory", filepath.Join(job, "r")}, job)
		if err != nil || code != want {
			t.Errorf("exit text %q: code %d, %v; want %d", exit, code, err, want)
		}
		if output != "Passed!\r\n" {
			t.Errorf("output = %q, want it without the BOM", output)
		}
	}
}

func TestASandboxThatNeverStartsOrNeverEndsIsStopped(t *testing.T) {
	m := newMachine(t)
	sandbox := m.runner(time.Second)
	job, _ := sandbox.Prepare(context.Background(), strings.Repeat("b", 32))
	t.Setenv("SANDBOX_MODE", "never")
	code, output, err := sandbox.Run(context.Background(), []string{"dotnet", "test"}, job)
	if err != nil || code != 1 || output != "Windows Sandbox did not start (is the Windows Sandbox feature on?)" {
		t.Errorf("never started: %d, %q, %v", code, output, err)
	}
	t.Setenv("SANDBOX_MODE", "fail") // the launcher failed: no need to wait for the start time
	slow := m.runner(time.Minute)
	began := time.Now()
	code, output, err = slow.Run(context.Background(), []string{"dotnet", "test"}, job)
	if err != nil || code != 1 || !strings.Contains(output, "did not start") || time.Since(began) > 20*time.Second {
		t.Errorf("failed launcher: %d, %q, %v after %v", code, output, err, time.Since(began))
	}
	t.Setenv("SANDBOX_MODE", "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err = sandbox.Run(ctx, []string{"dotnet", "test"}, job)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("hanging sandbox: error %v, want the job's deadline", err)
	}
	if exists(m.pid) {
		t.Errorf("the stop command did not close the sandbox")
	}
	if !strings.Contains(readFile(t, m.stopped), "stopped") {
		t.Errorf("the stop commands never ran")
	}
	sandbox.Remove(job)
}

func TestSandboxCannotBeStartedHere(t *testing.T) {
	m := newMachine(t)
	sandbox := m.runner(time.Second)
	sandbox.Launcher = []string{filepath.Join(t.TempDir(), "WindowsSandbox.exe")}
	job, _ := sandbox.Prepare(context.Background(), strings.Repeat("f", 32))
	code, output, err := sandbox.Run(context.Background(), []string{"dotnet", "test"}, job)
	if err != nil || code != 1 || !strings.HasPrefix(output, "Windows Sandbox cannot be started here: ") {
		t.Errorf("Run = %d, %q, %v", code, output, err)
	}
}

func TestLinksLeftInTheJobFolderFailTheCommand(t *testing.T) {
	symlinksWork(t)
	m := newMachine(t)
	sandbox := m.runner(30 * time.Second)
	job, _ := sandbox.Prepare(context.Background(), strings.Repeat("c", 32))
	t.Setenv("SANDBOX_MODE", "link")
	code, output, err := sandbox.Run(context.Background(), []string{"dotnet", "publish", "x", "-o", filepath.Join(job, "out")}, job)
	want := "the command made links in the job's folder, which are refused: " + filepath.Join("publish", "secrets")
	if err != nil || code != 1 || output != want {
		t.Errorf("Run = %d, %q, %v; want %q", code, output, err, want)
	}
	links, err := winworker.LinksIn(job)
	if err != nil || !reflect.DeepEqual(links, []string{filepath.Join(job, "publish", "secrets")}) {
		t.Errorf("LinksIn = %q, %v", links, err)
	}
	sandbox.Remove(job)
}

func TestLinksInNamesAtMostWhatItFinds(t *testing.T) {
	symlinksWork(t)
	job := t.TempDir()
	writeFile(t, filepath.Join(job, "a", "plain"), "x")
	os.Symlink(t.TempDir(), filepath.Join(job, "a", "dirlink"))
	os.Symlink(filepath.Join(job, "nowhere"), filepath.Join(job, "dangling"))
	links, err := winworker.LinksIn(job)
	if err != nil || len(links) != 2 {
		t.Errorf("LinksIn = %q, %v; want the two links, not followed", links, err)
	}
}

func TestAWholeBuildRunsInSandboxes(t *testing.T) {
	m := newMachine(t)
	sandbox := m.runner(30 * time.Second)
	job, _ := sandbox.Prepare(context.Background(), strings.Repeat("9", 32))
	windowsSource(t, filepath.Join(job, winworker.SourceFile))
	result, err := winworker.BuildJob(context.Background(), job, buildParams, sandbox.Run)
	if err != nil || !result.OK || result.TestsPassed != 3 || result.PackID != "Shop" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	var commands [][]string
	for _, s := range m.seen(t) {
		var req sandboxRequest
		json.Unmarshal(s.Request, &req)
		commands = append(commands, req.Argv[:2])
	}
	if !reflect.DeepEqual(commands, [][]string{{"dotnet", "test"}, {"dotnet", "publish"}, {"vpk", "pack"}}) {
		t.Errorf("commands = %q", commands)
	}
	sandbox.Remove(job)
	if left, _ := os.ReadDir(filepath.Join(m.work, "jobs")); len(left) != 0 {
		t.Errorf("%d job folders stayed", len(left))
	}
}

func TestPathsAndTheConfig(t *testing.T) {
	job := filepath.Join(string(os.PathSeparator), "w", "jobs", "j1")
	cases := map[string]string{
		filepath.Join(job, "src", "a.txt"): `C:\job\src\a.txt`,
		job:                                `C:\job`,
		job + "x":                          job + "x", // a neighbour is not inside
		"-p:Version=1.0.1":                 "-p:Version=1.0.1",
		job + string(os.PathSeparator):     `C:\job`,
	}
	for value, want := range cases {
		if got := winworker.Inside(value, job); got != want {
			t.Errorf("Inside(%q) = %q, want %q", value, got, want)
		}
	}
	made := winworker.WsbConfig("C:/w/jobs/j<1>", nil, "n1", 4096)
	want := `<Configuration><Networking>Enable</Networking><vGPU>Disable</vGPU><AudioInput>Disable</AudioInput>` +
		`<VideoInput>Disable</VideoInput><PrinterRedirection>Disable</PrinterRedirection>` +
		`<ClipboardRedirection>Disable</ClipboardRedirection><ProtectedClient>Enable</ProtectedClient>` +
		`<MemoryInMB>4096</MemoryInMB><MappedFolders><MappedFolder><HostFolder>C:/w/jobs/j&lt;1&gt;</HostFolder>` +
		`<SandboxFolder>C:\job</SandboxFolder><ReadOnly>false</ReadOnly></MappedFolder></MappedFolders>` +
		`<LogonCommand><Command>powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\job\.sandbox\n1.ps1</Command>` +
		`</LogonCommand></Configuration>`
	if made != want {
		t.Errorf("WsbConfig =\n%s\nwant\n%s", made, want)
	}
	withTools := winworker.WsbConfig(`D:\w\j`, []string{`C:\Program Files\dotnet`, `C:\Users\a&b\.dotnet\tools`}, "n2", 8192)
	for _, part := range []string{
		`<MappedFolder><HostFolder>C:\Program Files\dotnet</HostFolder><SandboxFolder>C:\forge-tools\0</SandboxFolder><ReadOnly>true</ReadOnly></MappedFolder>`,
		`<HostFolder>C:\Users\a&amp;b\.dotnet\tools</HostFolder><SandboxFolder>C:\forge-tools\1</SandboxFolder>`,
	} {
		if !strings.Contains(withTools, part) {
			t.Errorf("WsbConfig lacks %s", part)
		}
	}
}

func TestSandboxRequest(t *testing.T) {
	job := filepath.Join(string(os.PathSeparator), "w", "jobs", "j1")
	raw := winworker.SandboxRequest([]string{"vpk", "pack", "--outputDir", filepath.Join(job, "release")},
		job, job, []string{"/a", "/b", "/c"})
	var req sandboxRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	if req.Cwd != `C:\job` || req.Argv[3] != `C:\job\release` || len(req.Path) != 3 || req.Path[2] != `C:\forge-tools\2` ||
		req.Env["DOTNET_ROOT"] != `C:\forge-tools\0` {
		t.Errorf("request = %+v", req)
	}
}

func TestToolFolders(t *testing.T) {
	dir := t.TempDir()
	same := func(name string) (string, error) { return filepath.Join(dir, "sdk", name), nil }
	writeFile(t, filepath.Join(dir, "sdk", "dotnet"), "")
	writeFile(t, filepath.Join(dir, "sdk", "vpk"), "")
	writeFile(t, filepath.Join(dir, "tools", "vpk"), "")
	real := func(p string) string { r, _ := filepath.EvalSymlinks(p); return r }
	if got := winworker.ToolFolders(same); !reflect.DeepEqual(got, []string{real(filepath.Join(dir, "sdk"))}) {
		t.Errorf("one folder for both: %q", got)
	}
	apart := func(name string) (string, error) {
		if name == "vpk" {
			return filepath.Join(dir, "tools", "vpk"), nil
		}
		return filepath.Join(dir, "sdk", name), nil
	}
	if got := winworker.ToolFolders(apart); !reflect.DeepEqual(got, []string{real(filepath.Join(dir, "sdk")), real(filepath.Join(dir, "tools"))}) {
		t.Errorf("dotnet first, then vpk: %q", got)
	}
	none := func(name string) (string, error) {
		if name == "vpk" {
			return "", errors.New("not found")
		}
		return filepath.Join(dir, "sdk", name), nil
	}
	if got := winworker.ToolFolders(none); len(got) != 1 {
		t.Errorf("without vpk: %q", got)
	}
}

func TestSandboxDefaults(t *testing.T) {
	s := winworker.NewSandboxRunner(t.TempDir())
	if !reflect.DeepEqual(s.Launcher, []string{"WindowsSandbox.exe"}) || s.MemoryMB != 8192 ||
		s.StartTimeout != 300*time.Second || s.Poll != 500*time.Millisecond {
		t.Errorf("defaults = %+v", s)
	}
	want := [][]string{{"taskkill", "/F", "/IM", "WindowsSandboxRemoteSession.exe"},
		{"taskkill", "/F", "/IM", "WindowsSandboxClient.exe"}, {"taskkill", "/F", "/IM", "WindowsSandbox.exe"}}
	if !reflect.DeepEqual(s.Stops, want) || !reflect.DeepEqual(winworker.DefaultStops, want) {
		t.Errorf("stops = %q, want %q", s.Stops, want)
	}
	if s.Locked() {
		t.Errorf("a new runner's sandbox is taken")
	}
}
