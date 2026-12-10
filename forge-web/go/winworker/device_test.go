package winworker_test

// test_windows_device.py: test_the_sandbox_sees_the_session_and_the_tools_read_only (device_config, the
// script's parts), test_the_agent_works_in_the_app_and_builds_wait, test_a_failed_start_or_a_link_ends_the_
// session and test_devices_run_only_in_a_sandbox_and_never_on_a_signing_machine. The sandbox is this test
// binary (deviceStandIn). Added: the rest of windows_device.py's answers (not JSON, no answer in time, a
// sandbox that stops, sizes held within reason) and plain_file.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

var deviceOffer = devicewire.DeviceOffer{ID: strings.Repeat("a", 32), Platform: devicewire.PlatformWindows,
	Project: strings.Repeat("b", 32), StartTimeoutS: 30, MaxS: 600}

const lehm = "<Project><PropertyGroup><AssemblyName>Lehm</AssemblyName></PropertyGroup></Project>"

// packed is the session's packed commit; mode tells the stand-in how to behave.
func packed(t *testing.T, mode string, app bool) string {
	t.Helper()
	entries := []entry{{name: "./README.md", body: "lehm"}, {name: "./mode", body: mode}}
	if app {
		entries = append(entries, entry{name: "./windows/App/App.csproj", body: lehm})
	}
	return tarGz(t, filepath.Join(t.TempDir(), "source.tar.gz"), entries...)
}

func deviceSandbox(t *testing.T) *winworker.SandboxRunner {
	t.Helper()
	useHelpers(t)
	dir := t.TempDir()
	s := winworker.NewSandboxRunner(filepath.Join(dir, "work"))
	s.Launcher = helper("device")
	s.Stops = nil
	s.Tools = []string{filepath.Join(dir, "dotnet")}
	s.MemoryMB = 4096
	return s
}

func problem(t *testing.T, err error, part string) *winworker.DeviceProblem {
	t.Helper()
	var found *winworker.DeviceProblem
	if !errors.As(err, &found) {
		t.Fatalf("error = %v (%T), want a *DeviceProblem", err, err)
	}
	if !strings.Contains(found.Message, part) || found.Error() != found.Message {
		t.Errorf("problem = %q, want %q in it", found.Message, part)
	}
	return found
}

func TestTheSandboxSeesTheSessionAndTheToolsReadOnly(t *testing.T) {
	dir := t.TempDir()
	config := winworker.DeviceConfig(filepath.Join(dir, "s"), []string{filepath.Join(dir, "dotnet")}, 4096)
	for _, part := range []string{
		"<HostFolder>" + filepath.Join(dir, "s") + `</HostFolder><SandboxFolder>C:\job</SandboxFolder><ReadOnly>false`,
		`<SandboxFolder>C:\forge-tools\0</SandboxFolder><ReadOnly>true`,
		"<ClipboardRedirection>Disable", "<ProtectedClient>Enable", "device.ps1", "<MemoryInMB>4096",
	} {
		if !strings.Contains(config, part) {
			t.Errorf("config lacks %q", part)
		}
	}
	want := `<Configuration><Networking>Enable</Networking><vGPU>Disable</vGPU><AudioInput>Disable</AudioInput>` +
		`<VideoInput>Disable</VideoInput><PrinterRedirection>Disable</PrinterRedirection>` +
		`<ClipboardRedirection>Disable</ClipboardRedirection><ProtectedClient>Enable</ProtectedClient>` +
		`<MemoryInMB>2048</MemoryInMB><MappedFolders><MappedFolder><HostFolder>D:\s&amp;1</HostFolder>` +
		`<SandboxFolder>C:\job</SandboxFolder><ReadOnly>false</ReadOnly></MappedFolder></MappedFolders>` +
		`<LogonCommand><Command>powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\job\.device\device.ps1</Command>` +
		`</LogonCommand></Configuration>`
	if got := winworker.DeviceConfig(`D:\s&1`, nil, 2048); got != want {
		t.Errorf("DeviceConfig =\n%s\nwant\n%s", got, want)
	}
	for _, part := range []string{"SendKeys", "UIAutomationClient", "CopyFromScreen", "ProcessIdProperty", "stop"} {
		if !strings.Contains(winworker.DeviceScript, part) {
			t.Errorf("the device script lacks %s", part) // the app's own windows only, and it stops when asked
		}
	}
}

// TestDeviceScriptIsPythons: decision 5, the device script is taken over byte for byte.
func TestDeviceScriptIsPythons(t *testing.T) {
	if python := pythonScript(t, "device_script.py"); winworker.DeviceScript != python {
		t.Errorf("DeviceScript differs from Python's SCRIPT (%d and %d bytes)", len(winworker.DeviceScript), len(python))
	}
}

func TestTheAgentWorksInTheAppAndBuildsWait(t *testing.T) {
	sandbox := deviceSandbox(t)
	record := filepath.Join(t.TempDir(), "requests")
	t.Setenv("DEVICE_RECORD", record)
	device := winworker.NewWindowsDevice(sandbox, deviceOffer)
	if device.Folder() != filepath.Join(sandbox.Work, "devices", deviceOffer.ID) || device.Control() != filepath.Join(device.Folder(), ".device") {
		t.Errorf("folders = %q, %q", device.Folder(), device.Control())
	}
	first, err := device.Start(context.Background(), packed(t, "", true))
	if err != nil {
		t.Fatal(err)
	}
	if !first.OK || first.Seq != 0 || first.Text != "Lehm.exe runs" || first.ImageB64 != pngB64 || first.Width != 1280 ||
		first.Height != 800 || first.MediaType != devicewire.PNG {
		t.Errorf("first answer = %+v", first)
	}
	var request map[string]string
	json.Unmarshal([]byte(readFile(t, filepath.Join(device.Control(), "device.json"))), &request)
	if len(request) != 2 || request["project"] != `windows\App\App.csproj` || request["exe"] != "Lehm.exe" {
		t.Errorf("device.json = %v", request)
	}
	if got := readFile(t, filepath.Join(device.Control(), "device.ps1")); got != "\uFEFF"+winworker.DeviceScript {
		t.Errorf("device.ps1 is not the script with a BOM")
	}
	if got := readFile(t, filepath.Join(device.Control(), "device.wsb")); got != winworker.DeviceConfig(device.Folder(), sandbox.Tools, 4096) {
		t.Errorf("device.wsb = %s", got)
	}
	if !sandbox.Locked() {
		t.Errorf("the machine's one sandbox is not the session's")
	}
	job, err := sandbox.Prepare(context.Background(), strings.Repeat("c", 32))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond) // builds wait
	_, _, err = sandbox.Run(ctx, []string{"dotnet", "test"}, job)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a build ran beside the session: %v", err)
	}
	tapped, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Tap, Target: "Sign in"})
	if err != nil || !tapped.OK || tapped.Seq != 1 || tapped.Text != "did tap Sign in" || tapped.ImageB64 == "" {
		t.Errorf("tap = %+v, %v", tapped, err)
	}
	for _, name := range []string{"res-1.json", "screen-1.png"} {
		if exists(filepath.Join(device.Control(), name)) {
			t.Errorf("%s stayed after its answer", name)
		}
	}
	read, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 2, Kind: devicewire.Read})
	if err != nil || !strings.Contains(read.Text, "Button 'Sign in'") {
		t.Errorf("read = %+v, %v", read, err)
	}
	if err := device.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if sandbox.Locked() || exists(device.Folder()) {
		t.Errorf("after Close: locked %v, folder there %v", sandbox.Locked(), exists(device.Folder()))
	}
	f, _ := os.Open(record)
	defer f.Close()
	lines := bufio.NewScanner(f)
	lines.Scan()
	var tap map[string]any
	if err := json.Unmarshal(lines.Bytes(), &tap); err != nil {
		t.Fatalf("req-1.json = %q: %v", lines.Text(), err)
	}
	for _, unset := range []string{"x", "y", "direction", "key"} {
		if _, ok := tap[unset]; ok {
			t.Errorf("req-1.json has %s, which the action does not set", unset)
		}
	}
	if tap["seq"] != 1.0 || tap["kind"] != "tap" || tap["target"] != "Sign in" {
		t.Errorf("req-1.json = %v", tap)
	}
}

func TestAFailedStartOrALinkEndsTheSession(t *testing.T) {
	sandbox := deviceSandbox(t)
	broken := winworker.NewWindowsDevice(sandbox, deviceOffer)
	_, err := broken.Start(context.Background(), packed(t, "broken", true))
	if found := problem(t, err, "did not build"); !strings.Contains(found.Hint, "CS1002") {
		t.Errorf("hint = %q, want the build's output", found.Hint)
	}
	broken.Close()
	missing := winworker.NewWindowsDevice(sandbox, deviceOffer)
	_, err = missing.Start(context.Background(), packed(t, "", false))
	if found := problem(t, err, "no Windows app"); found.Message != "the product has no Windows app (windows/App)" {
		t.Errorf("problem = %q", found.Message)
	}
	missing.Close()
	if sandbox.Locked() {
		t.Fatalf("the sandbox stayed taken")
	}
	refused := winworker.NewWindowsDevice(sandbox, deviceOffer)
	bad := tarGz(t, filepath.Join(t.TempDir(), "bad.tar.gz"), entry{name: "../evil", body: "x"})
	_, err = refused.Start(context.Background(), bad)
	if found := problem(t, err, "the source was refused: "); !strings.HasPrefix(found.Message, "the source was refused: the packed commit cannot be unpacked: ") {
		t.Errorf("problem = %q", found.Message)
	}
	refused.Close()
	if !symlinkable(t) {
		return
	}
	linked := winworker.NewWindowsDevice(sandbox, deviceOffer) // a link is refused at once, even where it dangles
	if _, err := linked.Start(context.Background(), packed(t, "link", true)); err != nil {
		t.Fatal(err)
	}
	_, err = linked.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Screenshot})
	problem(t, err, "other than an answer")
	linked.Close()
	if sandbox.Locked() {
		t.Errorf("the sandbox stayed taken")
	}
}

// symlinkable says whether this machine makes symbolic links (the link part of a test is left out if not).
func symlinkable(t *testing.T) bool {
	dir := t.TempDir()
	if err := os.Symlink(dir, filepath.Join(dir, "probe")); err != nil {
		t.Logf("no symbolic links here, the link part is left out: %v", err)
		return false
	}
	return true
}

func TestTheSandboxsOtherAnswers(t *testing.T) {
	sandbox := deviceSandbox(t)
	crashed := winworker.NewWindowsDevice(sandbox, deviceOffer)
	_, err := crashed.Start(context.Background(), packed(t, "crash", true))
	problem(t, err, "Windows Sandbox stopped (is the Windows Sandbox feature on?)")
	crashed.Close()

	garbage := winworker.NewWindowsDevice(sandbox, deviceOffer)
	if _, err := garbage.Start(context.Background(), packed(t, "garbage", true)); err != nil {
		t.Fatal(err)
	}
	_, err = garbage.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Screenshot})
	problem(t, err, "the sandbox's answer is not JSON")
	garbage.Close()

	mute := winworker.NewWindowsDevice(sandbox, deviceOffer)
	if _, err := mute.Start(context.Background(), packed(t, "mute", true)); err != nil {
		t.Fatal(err)
	}
	mute.AnswerTimeout = 500 * time.Millisecond
	_, err = mute.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Screenshot})
	problem(t, err, "the app in the sandbox did not answer in time")
	mute.Close()

	odd := winworker.NewWindowsDevice(sandbox, deviceOffer)
	if _, err := odd.Start(context.Background(), packed(t, "odd", true)); err != nil {
		t.Fatal(err)
	}
	answer, err := odd.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Screenshot})
	if err != nil {
		t.Fatal(err)
	}
	if len(answer.Text) != devicewire.MaxText || len(answer.Error) != 2000 || answer.Width != 20_000 || answer.Height != 0 ||
		answer.ImageB64 != "" || !answer.OK {
		t.Errorf("odd answer: text %d, error %d, %dx%d, image %d", len(answer.Text), len(answer.Error), answer.Width,
			answer.Height, len(answer.ImageB64))
	}
	if err := answer.Validate(); err != nil {
		t.Errorf("the answer is no valid DeviceAnswer: %v", err)
	}
	odd.Close()
	if sandbox.Locked() {
		t.Errorf("the sandbox stayed taken")
	}
}

func TestPlainFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "res.json"), "0123456789")
	if data, ok := winworker.PlainFile(filepath.Join(dir, "res.json"), 4); !ok || string(data) != "01234" {
		t.Errorf("PlainFile = %q, %v; want limit+1 bytes", data, ok)
	}
	if data, ok := winworker.PlainFile(filepath.Join(dir, "res.json"), 100); !ok || string(data) != "0123456789" {
		t.Errorf("PlainFile = %q, %v", data, ok)
	}
	for _, path := range []string{filepath.Join(dir, "missing"), dir} {
		if _, ok := winworker.PlainFile(path, 100); ok {
			t.Errorf("PlainFile(%s) passed", path)
		}
	}
	symlinksWork(t)
	os.Symlink(filepath.Join(dir, "res.json"), filepath.Join(dir, "link.json"))
	parent := filepath.Join(t.TempDir(), "control")
	os.Symlink(dir, parent)
	for _, path := range []string{filepath.Join(dir, "link.json"), filepath.Join(parent, "res.json")} {
		if data, ok := winworker.PlainFile(path, 100); ok || data != nil {
			t.Errorf("PlainFile(%s) = %q, want a link refused", path, data)
		}
	}
}

func TestDevicesRunOnlyInASandboxAndNeverOnASigningMachine(t *testing.T) {
	dir := t.TempDir()
	sandbox := winworker.NewSandboxRunner(dir)
	sandbox.Tools = nil
	cases := []struct {
		runner winworker.Runner
		opts   winworker.Options
		want   bool
	}{
		{sandbox, winworker.Options{Devices: true}, true},
		{winworker.NewDirectRunner(dir), winworker.Options{Devices: true}, false},
		{sandbox, winworker.Options{Devices: true, SignTemplate: "sign {file}"}, false},
		{sandbox, winworker.Options{}, false},
	}
	for i, c := range cases {
		if got := winworker.NewClient("https://forge.example", "t", c.runner, c.opts).Devices(); got != c.want {
			t.Errorf("case %d: Devices() = %v, want %v", i, got, c.want)
		}
	}
}

// The DeviceMaker of the client fits NewWindowsDevice.
var _ winworker.DeviceMaker = func(s *winworker.SandboxRunner, o devicewire.DeviceOffer) winworker.Device {
	return winworker.NewWindowsDevice(s, o)
}
