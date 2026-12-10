package winworker_test

// The worker's side of test_winworker.py: test_a_build_is_tested_packed_and_kept (commands and their exact
// arguments, pack title, nothing signed), test_a_signing_machine_packs_and_signs_and_never_builds (template as
// one argument, --skipVeloAppCheck, the log kept on the machine) and test_a_failing_test_or_a_missing_app_fails_
// the_build, run against BuildJob and PackJob with the stand-in tools (FakeTools in Python). What the server
// checks afterwards (versions rising, check_release finding an unsigned installer) is server code, not UW08.

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/win"
)

var buildParams = win.BuildParams{Version: "1.0.1", Platform: win.X64, Title: "Shop", Pack: true}
var packParams = win.PackParams{Version: "1.0.1", Platform: win.X64, Title: "Shop", PackID: "Shop"}

// buildFolder is a job folder with the packed commit in it.
func buildFolder(t *testing.T, extra ...entry) string {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "jobs", "a1")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	windowsSource(t, filepath.Join(folder, winworker.SourceFile), extra...)
	return folder
}

func testCommand(folder string) []string {
	return []string{"dotnet", "test", filepath.FromSlash("windows/Tests/Tests.csproj"), "-c", "Release",
		"--logger", "trx", "--results-directory", filepath.Join(folder, "results")}
}

func publishCommand(folder, platform string) []string {
	return []string{"dotnet", "publish", filepath.FromSlash("windows/App/App.csproj"), "-c", "Release",
		"-p:Platform=" + platform, "-p:RuntimeIdentifier=win-" + platform, "-p:Version=1.0.1",
		"-o", filepath.Join(folder, "publish")}
}

func vpkCommand(folder string) []string {
	return []string{"vpk", "pack", "--packId", "Shop", "--packVersion", "1.0.1",
		"--packDir", filepath.Join(folder, "publish"), "--mainExe", "Shop.exe", "--packTitle", "Shop",
		"--runtime", "win-x64", "--delta", "None", "--outputDir", filepath.Join(folder, "release")}
}

func sameCommands(t *testing.T, got, want [][]string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}
}

func uploaded(t *testing.T, folder string) []string {
	t.Helper()
	r, err := zip.OpenReader(filepath.Join(folder, winworker.UploadZip))
	if err != nil {
		t.Fatalf("upload.zip: %v", err)
	}
	defer r.Close()
	var names []string
	for _, f := range r.File {
		names = append(names, f.Name)
	}
	return names
}

func TestABuildIsTestedPublishedAndPacked(t *testing.T) {
	folder := buildFolder(t)
	tools := &toolbox{k: knobs{withReleases: true}}
	result, err := winworker.BuildJob(context.Background(), folder, buildParams, tools.run)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(folder, "src")
	sameCommands(t, tools.commandList(), [][]string{testCommand(folder), publishCommand(folder, "x64"), vpkCommand(folder)})
	if want := []string{src, src, folder}; !reflect.DeepEqual(tools.cwds, want) {
		t.Errorf("folders = %q, want %q", tools.cwds, want)
	}
	info, _ := os.Stat(filepath.Join(folder, winworker.UploadZip))
	want := win.JobResult{OK: true, TestsPassed: 3, PackID: "Shop", Size: info.Size(), LogTail: "vpk packed Shop"}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %+v, want %+v", result, want)
	}
	names := uploaded(t, folder)
	wantNames := []string{"Shop-win-Setup.exe", "Shop-win-Portable.zip", "Shop-1.0.1-full.nupkg", "releases.win.json", "RELEASES"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Errorf("upload.zip = %q, want %q (the release's files in release_files' order)", names, wantNames)
	}
	if err := result.Validate(); err != nil {
		t.Errorf("the result is no valid JobResult: %v", err)
	}
}

func TestABuildWithIconOnArm(t *testing.T) {
	folder := buildFolder(t, entry{name: "windows/App/App.ico", body: "icon"})
	params := buildParams
	params.Platform = win.Arm64
	tools := &toolbox{}
	result, err := winworker.BuildJob(context.Background(), folder, params, tools.run)
	if err != nil || !result.OK {
		t.Fatalf("result = %+v, %v", result, err)
	}
	commands := tools.commandList()
	if !reflect.DeepEqual(commands[1], publishCommand(folder, "arm64")) {
		t.Errorf("publish = %q", commands[1])
	}
	vpk := commands[2]
	icon := filepath.Join(folder, "src", "windows", "App", "App.ico")
	if strings.Join(vpk[12:14], " ") != "--runtime win-arm64" || strings.Join(vpk[len(vpk)-2:], "|") != "--icon|"+icon {
		t.Errorf("vpk = %q, want win-arm64 and --icon %s at the end", vpk, icon)
	}
}

func TestABuildForASigningMachineSendsThePublishedApp(t *testing.T) {
	folder := buildFolder(t, entry{name: "windows/App/App.ico", body: "icon"})
	params := buildParams
	params.Pack = false
	tools := &toolbox{}
	result, err := winworker.BuildJob(context.Background(), folder, params, tools.run)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.commandList()) != 2 {
		t.Errorf("commands = %q, want no vpk on the build machine", tools.commandList())
	}
	info, _ := os.Stat(filepath.Join(folder, winworker.UploadZip))
	want := win.JobResult{OK: true, TestsPassed: 3, PackID: "Shop", Size: info.Size(), LogTail: "Build succeeded."}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %+v, want %+v", result, want)
	}
	names := strings.Join(uploaded(t, folder), ",")
	for _, name := range []string{"app/Shop.exe", "app/Shop.dll", "icon.ico"} {
		if !strings.Contains(names, name) {
			t.Errorf("upload.zip = %s, want %s in it", names, name)
		}
	}
}

func TestAFailingTestOrAMissingAppFailsTheBuild(t *testing.T) {
	folder := buildFolder(t)
	tools := &toolbox{k: knobs{testsFail: true}}
	result, err := winworker.BuildJob(context.Background(), folder, buildParams, tools.run)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Error != "the Windows app's tests failed" || result.TestsPassed != 2 ||
		result.TestsFailed != 1 || !strings.Contains(result.LogTail, "AccountTests") {
		t.Errorf("result = %+v", result)
	}
	if len(tools.commandList()) != 1 {
		t.Errorf("commands = %q, want only the tests", tools.commandList())
	}
	plain := filepath.Join(t.TempDir(), "job")
	os.MkdirAll(plain, 0o755)
	tarGz(t, filepath.Join(plain, winworker.SourceFile), entry{name: "README.md", body: "no app"})
	tools = &toolbox{}
	result, err = winworker.BuildJob(context.Background(), plain, buildParams, tools.run)
	if err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Error != "the product has no Windows app (windows/App)" ||
		result.Hint != "make one with `forge app new --windows`" || len(tools.commandList()) != 0 {
		t.Errorf("result = %+v, commands %q", result, tools.commandList())
	}
}

func TestBuildFailures(t *testing.T) {
	cases := []struct {
		name  string
		k     knobs
		extra []entry
		error string
	}{
		{"publish fails", knobs{publishFails: true}, nil, "publishing the app failed"},
		{"no exe", knobs{noExe: true}, nil, "the build made no Shop.exe"},
		{"vpk fails", knobs{vpkFails: true}, nil, "packing the app with Velopack failed"},
		{"no installer", knobs{vpkSkips: "Shop-win-Setup.exe"}, nil, "packing the app with Velopack failed"},
		{"no release list", knobs{vpkSkips: "releases.win.json"}, nil, "packing the app with Velopack failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			folder := buildFolder(t, c.extra...)
			result, err := winworker.BuildJob(context.Background(), folder, buildParams, (&toolbox{k: c.k}).run)
			if err != nil {
				t.Fatal(err)
			}
			if result.OK || result.Error != c.error {
				t.Errorf("result = %+v, want error %q", result, c.error)
			}
			if strings.HasPrefix(c.error, "packing") && result.Hint != winworker.VelopackHint {
				t.Errorf("hint = %q, want VelopackHint", result.Hint)
			}
			if !strings.HasPrefix(c.error, "packing") && result.TestsPassed != 3 {
				t.Errorf("tests_passed = %d, want 3", result.TestsPassed)
			}
			if exists(filepath.Join(folder, winworker.UploadZip)) {
				t.Errorf("a failed job left an upload.zip")
			}
		})
	}
	optional := buildFolder(t) // assets.win.json and RELEASES may be missing
	result, err := winworker.BuildJob(context.Background(), optional, buildParams, (&toolbox{k: knobs{vpkSkips: "RELEASES"}}).run)
	if err != nil || !result.OK {
		t.Errorf("without the optional files: %+v, %v", result, err)
	}
	if winworker.VelopackHint != "is vpk installed on this machine (`dotnet tool install -g vpk`)? Does the app call VelopackApp.Build().Run() first (`forge app new` does)?" {
		t.Errorf("VelopackHint = %q", winworker.VelopackHint)
	}
}

func TestBuildSourceProblems(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "job")
	os.MkdirAll(folder, 0o755)
	writeFile(t, filepath.Join(folder, winworker.SourceFile), "not a tar.gz")
	result, err := winworker.BuildJob(context.Background(), folder, buildParams, (&toolbox{}).run)
	if err != nil || result.OK || !strings.HasPrefix(result.Error, "the packed commit cannot be unpacked: ") {
		t.Errorf("broken archive: %+v, %v", result, err)
	}
	bad := filepath.Join(t.TempDir(), "job")
	os.MkdirAll(bad, 0o755)
	tarGz(t, filepath.Join(bad, winworker.SourceFile), entry{name: "windows/App/App.csproj", body: `<AssemblyName>..\evil</AssemblyName>`})
	result, err = winworker.BuildJob(context.Background(), bad, buildParams, (&toolbox{}).run)
	if err != nil || result.Error != "windows/App/App.csproj needs an <AssemblyName> of letters and digits" {
		t.Errorf("bad assembly name: %+v, %v", result, err)
	}
}

func TestBuildKeepsTheLogTail(t *testing.T) {
	folder := buildFolder(t)
	long := strings.Repeat("x", 30_000) + "the end"
	run := func(ctx context.Context, argv []string, cwd string) (int, string, error) {
		code, _, err := (&toolbox{k: knobs{testsFail: true}}).run(ctx, argv, cwd)
		return code, long, err
	}
	result, _ := winworker.BuildJob(context.Background(), folder, buildParams, run)
	if len(result.LogTail) != 20_000 || !strings.HasSuffix(result.LogTail, "the end") {
		t.Errorf("log_tail has %d characters, want the last 20000", len(result.LogTail))
	}
}

func TestACommandThatCannotStartIsAnError(t *testing.T) {
	folder := buildFolder(t)
	broken := errors.New("dotnet: executable file not found")
	run := func(context.Context, []string, string) (int, string, error) { return 0, "", broken }
	if _, err := winworker.BuildJob(context.Background(), folder, buildParams, run); !errors.Is(err, broken) {
		t.Errorf("error = %v, want the runner's", err)
	}
}

// packFolder is a signing machine's job folder with the published app the server sent.
func packFolder(t *testing.T, exe string) string {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "jobs", "c1")
	os.MkdirAll(folder, 0o755)
	makeZip(t, filepath.Join(folder, winworker.AppZip), func(w *zip.Writer) {
		put(w, "app/"+exe, string(program(false)))
		put(w, "app/Shop.dll", "the app")
		put(w, "icon.ico", "icon")
	})
	return folder
}

func TestASigningMachinePacksAndSigns(t *testing.T) {
	folder := packFolder(t, "Shop.exe")
	template := `signtool sign /fd sha256 /d "My Shop" {{file}}`
	tools := &toolbox{}
	result, err := winworker.PackJob(context.Background(), folder, packParams, tools.run, template)
	if err != nil {
		t.Fatal(err)
	}
	want := append(vpkCommand(folder), "--icon", filepath.Join(folder, "icon.ico"), "--signTemplate", template, "--skipVeloAppCheck")
	sameCommands(t, tools.commandList(), [][]string{want})
	if tools.cwds[0] != folder {
		t.Errorf("vpk ran in %q, want the job's folder", tools.cwds[0])
	}
	info, _ := os.Stat(filepath.Join(folder, winworker.UploadZip))
	wantResult := win.JobResult{OK: true, PackID: "Shop", Signed: true, Size: info.Size(), LogTail: "(the signing machine keeps its log)"}
	if !reflect.DeepEqual(result, wantResult) {
		t.Errorf("result = %+v, want %+v", result, wantResult)
	}
	if winworker.SigningLog != "(the signing machine keeps its log)" {
		t.Errorf("SigningLog = %q", winworker.SigningLog)
	}
	failed, err := winworker.PackJob(context.Background(), packFolder(t, "Shop.exe"), packParams,
		(&toolbox{k: knobs{vpkFails: true}}).run, template)
	if err != nil || failed.OK || failed.LogTail != winworker.SigningLog || failed.Hint != winworker.VelopackHint {
		t.Errorf("a failed pack shows its log: %+v, %v", failed, err)
	}
}

func TestPackJobProblems(t *testing.T) {
	result, err := winworker.PackJob(context.Background(), packFolder(t, "Other.exe"), packParams, (&toolbox{}).run, "s {{file}}")
	if err != nil || result.OK || result.Error != "the published app has no Shop.exe" {
		t.Errorf("no exe: %+v, %v", result, err)
	}
	folder := filepath.Join(t.TempDir(), "job")
	os.MkdirAll(folder, 0o755)
	makeZip(t, filepath.Join(folder, winworker.AppZip), func(w *zip.Writer) { put(w, "../Shop.exe", "MZ") })
	tools := &toolbox{}
	result, err = winworker.PackJob(context.Background(), folder, packParams, tools.run, "s {{file}}")
	if err != nil || result.Error != "the published app has a file outside its folder: ../Shop.exe" || len(tools.commandList()) != 0 {
		t.Errorf("outside: %+v, %v, commands %q", result, err, tools.commandList())
	}
}

func TestVelopackUnsigned(t *testing.T) {
	folder := t.TempDir()
	publish := filepath.Join(folder, "publish")
	writeFile(t, filepath.Join(publish, "Shop.exe"), "MZ")
	tools := &toolbox{}
	result, err := winworker.Velopack(context.Background(), folder, publish, "", packParams, tools.run, "")
	if err != nil || !result.OK || result.Signed || result.LogTail != "vpk packed Shop" {
		t.Errorf("result = %+v, %v", result, err)
	}
	sameCommands(t, tools.commandList(), [][]string{vpkCommand(folder)})
}
