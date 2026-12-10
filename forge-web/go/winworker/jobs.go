package winworker

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/win"
)

// VelopackHint is the hint of a pack that failed: the two usual reasons.
const VelopackHint = "is vpk installed on this machine (`dotnet tool install -g vpk`)? Does the app call " +
	"VelopackApp.Build().Run() first (`forge app new` does)?"

// SigningLog is a signing machine's log_tail: the signing command and its output stay on the machine.
const SigningLog = "(the signing machine keeps its log)"

// Run runs a command of a job (a Runner's Run): its exit code and output. The error is for a command that
// cannot run at all, or for ctx ending.
type Run func(ctx context.Context, argv []string, cwd string) (code int, output string, err error)

// BuildJob tests and publishes the app of the packed commit in folder, and packs it with Velopack (unsigned)
// unless a signing machine takes over (params.Pack false: then the published app is what is sent). What to
// send ends up in folder/UploadZip. Expected failures are a result with OK false; the error is for a command
// that cannot run and for a TRX file that cannot be read.
func BuildJob(ctx context.Context, folder string, params win.BuildParams, run Run) (win.JobResult, error) {
	source := filepath.Join(folder, "src")
	packID, refused, err := buildSource(folder, source)
	if refused != nil || err != nil {
		return failedResult(refused), err
	}
	passed, stopped, err := testApp(ctx, folder, source, run)
	if stopped != nil || err != nil {
		return failedResult(stopped), err
	}
	publish := filepath.Join(folder, "publish")
	platform := string(params.Platform)
	code, output, err := run(ctx, []string{"dotnet", "publish", filepath.FromSlash(appProject), "-c", "Release",
		"-p:Platform=" + platform, "-p:RuntimeIdentifier=win-" + platform, "-p:Version=" + params.Version,
		"-o", publish}, source)
	if err != nil {
		return win.JobResult{}, err
	}
	if code != 0 || !isFile(filepath.Join(publish, packID+".exe")) {
		problem := "publishing the app failed"
		if code == 0 {
			problem = "the build made no " + packID + ".exe"
		}
		return win.JobResult{Error: problem, TestsPassed: passed, LogTail: Tail(output)}, nil
	}
	icon := filepath.Join(source, filepath.FromSlash(appIcon))
	if !isFile(icon) {
		icon = ""
	}
	if !params.Pack { // a signing machine packs it
		size, err := ZipApp(publish, icon, filepath.Join(folder, UploadZip))
		if err != nil {
			return win.JobResult{}, err
		}
		return win.JobResult{OK: true, TestsPassed: passed, PackID: packID, Size: size, LogTail: Tail(output)}, nil
	}
	pack := win.PackParams{Version: params.Version, Platform: params.Platform, Title: params.Title, PackID: packID}
	packed, err := Velopack(ctx, folder, publish, icon, pack, run, "")
	packed.TestsPassed = passed
	return packed, err
}

// buildSource unpacks the commit into source and finds the app's assembly name; refused says why the
// commit cannot be built (with the hint to make an app when there is none).
func buildSource(folder, source string) (packID string, refused *win.JobResult, err error) {
	var problem *SourceError
	if err := Unpack(filepath.Join(folder, SourceFile), source); err != nil {
		if errors.As(err, &problem) {
			return "", &win.JobResult{Error: problem.Message}, nil
		}
		return "", nil, err
	}
	project := filepath.Join(source, filepath.FromSlash(appProject))
	if !isFile(project) {
		return "", &win.JobResult{Error: "the product has no Windows app (windows/App)",
			Hint: "make one with `forge app new --windows`"}, nil
	}
	packID, err = AssemblyName(project)
	if errors.As(err, &problem) {
		return "", &win.JobResult{Error: problem.Message}, nil
	}
	return packID, nil, err
}

// testApp runs the app's tests; the passed ones, and the result when they failed.
func testApp(ctx context.Context, folder, source string, run Run) (int64, *win.JobResult, error) {
	results := filepath.Join(folder, "results")
	code, output, err := run(ctx, []string{"dotnet", "test", filepath.FromSlash(testsProject), "-c", "Release",
		"--logger", "trx", "--results-directory", results}, source)
	if err != nil {
		return 0, nil, err
	}
	passed, failed, err := Counted(results)
	if err != nil {
		return 0, nil, err
	}
	if code != 0 {
		return passed, &win.JobResult{Error: "the Windows app's tests failed", TestsPassed: passed,
			TestsFailed: failed, LogTail: Tail(output)}, nil
	}
	return passed, nil, nil
}

// failedResult is the result a refusal gives (none without one).
func failedResult(refused *win.JobResult) win.JobResult {
	if refused == nil {
		return win.JobResult{}
	}
	return *refused
}

// PackJob packs and signs the published app the server sent (folder/AppZip) on a signing machine, with its
// signing command; the release ends up in folder/UploadZip.
func PackJob(ctx context.Context, folder string, params win.PackParams, run Run, signTemplate string) (win.JobResult, error) {
	publish := filepath.Join(folder, "publish")
	icon, err := UnzipApp(filepath.Join(folder, AppZip), publish, filepath.Join(folder, "icon.ico"))
	if err != nil {
		var problem *SourceError
		if errors.As(err, &problem) {
			return win.JobResult{Error: problem.Message}, nil
		}
		return win.JobResult{}, err
	}
	if !isFile(filepath.Join(publish, params.PackID+".exe")) {
		return win.JobResult{Error: "the published app has no " + params.PackID + ".exe"}, nil
	}
	return Velopack(ctx, folder, publish, icon, params, run, signTemplate)
}

// Velopack makes the installer, the portable ZIP and the update files of the app in publish (in
// folder/release), signed with the sign command when there is one, and packs them into folder/UploadZip.
// A signing machine never starts the product's program, not even to check it (--skipVeloAppCheck), and its
// result carries SigningLog instead of vpk's output.
func Velopack(ctx context.Context, folder, publish, icon string, params win.PackParams, run Run, sign string) (win.JobResult, error) {
	release := filepath.Join(folder, "release")
	command := []string{"vpk", "pack", "--packId", params.PackID, "--packVersion", params.Version,
		"--packDir", publish, "--mainExe", params.PackID + ".exe", "--packTitle", params.Title,
		"--runtime", "win-" + string(params.Platform), "--delta", "None", "--outputDir", release}
	if icon != "" {
		command = append(command, "--icon", icon)
	}
	if sign != "" {
		command = append(command, "--signTemplate", sign, "--skipVeloAppCheck")
	}
	code, output, err := run(ctx, command, folder)
	if err != nil {
		return win.JobResult{}, err
	}
	if sign != "" {
		output = SigningLog
	}
	var kept []string
	missing := false
	for _, file := range win.ReleaseFiles(params.PackID, params.Version) {
		present := isFile(filepath.Join(release, file.Name))
		missing = missing || file.Required && !present
		if present {
			kept = append(kept, file.Name)
		}
	}
	if code != 0 || missing {
		return win.JobResult{Error: "packing the app with Velopack failed", Hint: VelopackHint,
			LogTail: Tail(output)}, nil
	}
	size, err := ZipRelease(release, kept, filepath.Join(folder, UploadZip))
	if err != nil {
		return win.JobResult{}, err
	}
	return win.JobResult{OK: true, PackID: params.PackID, Signed: sign != "", Size: size, LogTail: Tail(output)}, nil
}

// isFile reports whether path is a file (links followed, as Python's Path.is_file).
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
