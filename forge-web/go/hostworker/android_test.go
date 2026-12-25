package hostworker_test

// Android builds (android.py): the packed source is built with Gradle in a throwaway container without
// secrets, on the build network only; the release bundle is copied to <data>/outgoing/<job id>.aab for the
// client to upload, but only when it is a plain file on a path of plain folders: the build wrote that folder,
// and the worker is root.
//
// Ported from tests/test_android_build.py:
//   - test_the_build_runs_in_a_throwaway_container_without_secrets -> TestTheAndroidBuildRunsWithoutSecrets
//   - test_a_link_instead_of_the_bundle_sends_nothing_of_the_host -> TestALinkInsteadOfTheBundleSendsNothingOfTheHost
//   - test_a_missing_app_or_a_failed_build_says_why -> TestAMissingAppOrAFailedBuildSaysWhy
//   - test_an_android_job_says_what_to_build_with is the wire's (wire/host/job_test.go, UW03); a runner that
//     gets such a job anyway is in runner_test.go.
// The rest of the file is the server's side (Forge Web), not the host worker's.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const (
	androidImage = "runtime/android:35"
	bundleBytes  = "PK\x03\x04 a release bundle"
	bundleInApp  = "app/build/outputs/bundle/release/app-release.aab"
	noBundle     = "the build made no release bundle"
)

var isGradle = having("bundleRelease")

// androidFiles is the packed source's Android app.
func androidFiles() map[string]string {
	return map[string]string{"android/gradlew": "#!/bin/sh\n",
		"android/app/build.gradle.kts": "android {\n    defaultConfig {\n        applicationId = \"com.example.shop\"\n    }\n}\n"}
}

func bundleJob(code int) host.HostJob {
	job := shopJob(host.Android, 0, nil)
	job.Android = &host.AndroidBuild{Image: androidImage, VersionCode: code, VersionName: fmt.Sprintf("1.0.%d", code)}
	return job
}

// gradle is a hook that lets the Gradle build work in the folder it was given (/app).
func gradle(t *testing.T, build func(app string) error) func(d *dockerStandIn) {
	return func(d *dockerStandIn) {
		d.hook = before(isGradle, func(args []string) {
			if err := build(strings.TrimSuffix(argAfter(args, "-v"), ":/app")); err != nil {
				t.Errorf("the build's own work: %v", err)
			}
		})
	}
}

// writeBundle writes a release bundle where Gradle does.
func writeBundle(app string) error {
	path := filepath.Join(app, filepath.FromSlash(bundleInApp))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(bundleBytes), 0o644)
}

// buildApp runs one android job with the Android app in its source.
func buildApp(t *testing.T, what string, prepare func(d *dockerStandIn)) (host.JobResult, *dockerStandIn, string) {
	t.Helper()
	dir := t.TempDir()
	d := newDockerStandIn()
	if prepare != nil {
		prepare(d)
	}
	source := tarball(t, filepath.Join(dir, "source.tar.gz"), androidFiles())
	result := mustRun(t, runnerFor(dir, d), bundleJob(7), source, nil)
	nothingLeft(t, what, d, dir)
	return result, d, dir
}

func TestTheAndroidBuildRunsWithoutSecrets(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	gradle(t, writeBundle)(d)
	source := tarball(t, filepath.Join(dir, "source.tar.gz"), androidFiles())
	result := mustRun(t, runnerFor(dir, d), bundleJob(7), source, map[string]string{"MAPS_KEY": "s3cr3t"})
	if !result.OK || result.Error != "" {
		t.Fatalf("android = %+v", result)
	}
	if c := oneCheck(t, "android", result); c != (host.CheckState{Name: "android", OK: true, Detail: fmt.Sprintf("%d bytes", len(bundleBytes))}) {
		t.Errorf("check = %+v", c)
	}
	work := filepath.Join(dir, "host", "android", jobA)
	want := cat([]string{"run", "--rm"}, hardenedAs("1500:1500"), []string{"--read-only", "--tmpfs", "/tmp:rw,exec,size=4096m",
		"--network", "forge-build"}, resolvMount(filepath.Join(dir, "host")), []string{"--memory", "6g", "--cpus", "4", "--pids-limit", "4096",
		"-v", filepath.Join(work, "android") + ":/app", "-w", "/app", "-e", "HOME=/tmp", "-e", "GRADLE_USER_HOME=/tmp/gradle",
		"--label", "forge.app=shop", "--label", "forge.role=android", "--label", jobLabel, androidImage,
		"./gradlew", "--no-daemon", "-PversionCode=7", "-PversionName=1.0.7", "testReleaseUnitTest", "bundleRelease"})
	if runs := d.runs(); len(runs) != 1 || !slices.Equal(runs[0], want) {
		t.Errorf("runs =\n%q\nwant\n%q", runs, want)
	}
	if got := d.limitOf(isGradle); got != 3600 {
		t.Errorf("the build has %d s, want 3600", got)
	}
	if made := d.indexOf(having("create", "forge-build")); made < 0 || made > d.indexOf(isGradle) {
		t.Errorf("the build network is made by call %d, before the build", made)
	}
	if host.Android.WithSecrets() {
		t.Errorf("the client asks for secrets of an android job")
	}
	neverShown(t, "an android build", d, result, "s3cr3t")
	bundle := filepath.Join(dir, "host", "outgoing", jobA+".aab")
	if data, err := os.ReadFile(bundle); err != nil || string(data) != bundleBytes {
		t.Errorf("the bundle = %q, %v", data, err)
	}
	assertMode(t, bundle, 0o600)
	assertMode(t, filepath.Dir(bundle), 0o700)
	if files := outgoingFiles(dir); len(files) != 1 {
		t.Errorf("outgoing = %v, want the bundle only", files)
	}
	nothingLeft(t, "after an android build", d, dir)
}

func TestALinkInsteadOfTheBundleSendsNothingOfTheHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("making links needs a right on Windows; the host worker runs on Linux")
	}
	const private = "the host's private key"
	hostFiles := t.TempDir()
	secret := filepath.Join(hostFiles, "host.key")
	if err := os.WriteFile(secret, []byte(private), 0o600); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(hostFiles, "outputs")
	if err := writeBundle(elsewhere); err != nil {
		t.Fatal(err)
	}
	// linkAt puts a link at one stage of the bundle's path; the rest of the path exists behind it.
	linkAt := func(stage string) func(app string) error {
		return func(app string) error {
			path := filepath.Join(app, filepath.FromSlash(stage))
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(elsewhere, filepath.FromSlash(stage)), path)
		}
	}
	builds := map[string]func(app string) error{
		"the bundle links to a secret": func(app string) error {
			path := filepath.Join(app, filepath.FromSlash(bundleInApp))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return os.Symlink(secret, path)
		},
		"a relative link inside the build": func(app string) error {
			if err := writeBundle(app); err != nil {
				return err
			}
			path := filepath.Join(app, filepath.FromSlash(bundleInApp))
			if err := os.Rename(path, path+".real"); err != nil {
				return err
			}
			return os.Symlink("app-release.aab.real", path)
		},
		"the whole folder is a link": func(app string) error {
			if err := os.RemoveAll(app); err != nil {
				return err
			}
			return os.Symlink(elsewhere, app)
		},
	}
	stage := ""
	for _, part := range strings.Split(bundleInApp, "/") {
		stage = strings.TrimPrefix(stage+"/"+part, "/")
		builds["a link at "+stage] = linkAt(stage)
	}
	for name, build := range builds {
		result, d, dir := buildApp(t, name, gradle(t, build))
		if result.OK || result.Error != noBundle || len(result.Checks) != 0 {
			t.Errorf("%s: result = %+v, want %q", name, result, noBundle)
		}
		if files := outgoingFiles(dir); len(files) != 0 {
			t.Errorf("%s: %v waits for an upload", name, files)
		}
		neverShown(t, name, d, result, private)
	}
	if data, _ := os.ReadFile(secret); string(data) != private {
		t.Errorf("the host's file was changed: %q", data)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, filepath.FromSlash(bundleInApp))); err != nil {
		t.Errorf("cleaning up followed a link: %v", err)
	}
}

func TestAMissingAppOrAFailedBuildSaysWhy(t *testing.T) {
	const noApp, noAppHint = "the product has no Android app (android/gradlew)", "make one with `forge app new --android`"
	for name, extra := range map[string]map[string]string{
		"no android folder":   nil,
		"gradlew is a folder": {"android/gradlew/README": "x"},
	} {
		dir := t.TempDir()
		d := newDockerStandIn()
		result := mustRun(t, runnerFor(dir, d), bundleJob(7), tarball(t, filepath.Join(dir, "plain.tar.gz"), extra), nil)
		if result.OK || result.Error != noApp || result.Hint != noAppHint || len(d.runs()) != 0 {
			t.Errorf("%s: result = %+v, runs %q", name, result, d.runs())
		}
		nothingLeft(t, name, d, dir)
	}
	const failed = "the Android build or its tests failed"
	for _, tc := range []struct {
		name, err, log string
		prepare        func(d *dockerStandIn)
	}{
		{"the build fails", failed, "npm ERR! build failed", func(d *dockerStandIn) {
			d.hook = answers(reply{isGradle, res(1, "", "npm ERR! build failed")})
		}},
		{"the build takes too long", failed, "docker run took longer than 3600s", func(d *dockerStandIn) { d.overtime = isGradle }},
		{"the build leaves no bundle", noBundle, "built", nil},
		{"the bundle is a folder", noBundle, "built", gradle(t, func(app string) error {
			return os.MkdirAll(filepath.Join(app, filepath.FromSlash(bundleInApp)), 0o755)
		})},
	} {
		result, _, dir := buildApp(t, tc.name, tc.prepare)
		if result.OK || result.Error != tc.err || result.LogTail != tc.log || len(outgoingFiles(dir)) != 0 {
			t.Errorf("%s: result = %+v, want %q and log %q", tc.name, result, tc.err, tc.log)
		}
	}
	dir := t.TempDir()
	d := newDockerStandIn()
	evil := androidFiles()
	evil["../x"] = "x"
	result := mustRun(t, runnerFor(dir, d), bundleJob(7), tarball(t, filepath.Join(dir, "evil.tar.gz"), evil), nil)
	if result.OK || result.Error != "the source was refused: ../x: leaves the release's folder" || len(d.runs()) != 0 {
		t.Errorf("an evil source = %+v", result)
	}
	nothingLeft(t, "an evil source", d, dir)
}

func TestACancelledAndroidBuildLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	gradle(t, writeBundle)(d)
	source := tarball(t, filepath.Join(dir, "source.tar.gz"), androidFiles())
	cutOff(t, "during the Gradle build", runnerFor(dir, d), d, dir, isGradle, bundleJob(7), source, map[string]string{})
}

func TestAnAndroidBuildLeavesTheAppRunning(t *testing.T) {
	r, d, dir := released(t)
	gradle(t, writeBundle)(d)
	if res := mustRun(t, r, bundleJob(8), tarball(t, filepath.Join(dir, "a.tgz"), androidFiles()), nil); !res.OK {
		t.Fatalf("android = %+v", res)
	}
	stillRunning(t, "an android build", d)
}

var _ hostworker.Runner = (*hostworker.HostRunner)(nil)
