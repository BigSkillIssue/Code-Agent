package hostworker

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// Android builds: an app's Android app built from its packed source with Gradle, in a throwaway gVisor
// container like every build: no secrets (the bundle is unsigned; Forge Web signs it for Google Play), only the
// build network, a read-only image and limits. The unit tests run first; nothing of the build stays.

const (
	androidWait   = 3600 * time.Second
	androidFolder = "android" // where a product keeps its Android app (`forge app new --android`)
)

// bundleStages are the steps from the Android app's folder to its release bundle.
var bundleStages = [...]string{"app", "build", "outputs", "bundle", "release", "app-release.aab"}

// androidArgs is `docker run` for the Gradle build: the tests, then the release bundle.
func androidArgs(job host.HostJob, folder, user, data string) []string {
	args := []string{"run", "--rm"}
	args = append(args, hardened(user)...)
	args = append(args, "--read-only", "--tmpfs", "/tmp:rw,exec,size=4096m", "--network", buildNetwork)
	args = append(args, resolvMount(data)...)
	return append(args, "--memory", "6g", "--cpus", "4", "--pids-limit", "4096", // Gradle and the Kotlin compiler
		"-v", folder+":/app", "-w", "/app", "-e", "HOME=/tmp", "-e", "GRADLE_USER_HOME=/tmp/gradle",
		"--label", "forge.app="+job.App, "--label", "forge.role=android", "--label", "forge.job="+job.ID,
		job.Android.Image, "./gradlew", "--no-daemon", "-PversionCode="+strconv.Itoa(job.Android.VersionCode),
		"-PversionName="+job.Android.VersionName, "testReleaseUnitTest", "bundleRelease")
}

// android builds the app's release bundle and leaves it in <data>/outgoing/<job id>.aab for the client to
// upload; a failed build says why.
func (r *HostRunner) android(ctx context.Context, job host.HostJob, source string) (host.JobResult, error) {
	work := filepath.Join(r.Data, "android", job.ID)
	defer r.cleanUpAfter(ctx, job.ID, work, "")
	if err := r.unpackWork(ctx, source, work); err != nil {
		return host.JobResult{}, err
	}
	folder := filepath.Join(work, androidFolder)
	if !plainFolder(work, androidFolder) || !isFile(filepath.Join(folder, "gradlew")) {
		return host.JobResult{OK: false, Error: "the product has no Android app (android/gradlew)",
			Hint: "make one with `forge app new --android`"}, nil
	}
	if err := r.ensureBuildNetwork(ctx); err != nil {
		return host.JobResult{}, err
	}
	built, err := r.throwaway(ctx, job.ID, androidWait, androidArgs(job, folder, r.User, r.Data)...)
	if err != nil {
		return host.JobResult{}, err
	}
	if built.Code != 0 {
		return host.JobResult{OK: false, Error: "the Android build or its tests failed", LogTail: built.Tail()}, nil
	}
	bundle := openBuilt(folder, bundleStages[:])
	if bundle == nil {
		return host.JobResult{OK: false, Error: "the build made no release bundle", LogTail: built.Tail()}, nil
	}
	defer bundle.Close()
	size, err := r.leave(ctx, job.ID+".aab", func(out io.Writer) error {
		_, err := io.Copy(out, jobReader{ctx, bundle})
		return err
	})
	if err != nil {
		return host.JobResult{}, err
	}
	made := host.CheckState{Name: "android", OK: true, Detail: fmt.Sprintf("%d bytes", size)}
	return host.JobResult{OK: true, Checks: []host.CheckState{made}}, nil
}

// openBuilt opens what a build left in folder at stages when it is a plain file on a path of plain folders, else
// nil. The build's own code wrote that folder and the worker is root: a link anywhere on the way, the folder
// itself included, would hand out a file of the host.
func openBuilt(folder string, stages []string) *os.File {
	path := folder
	for _, stage := range stages {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return nil
		}
		path = filepath.Join(path, stage)
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	built, err := os.OpenFile(path, os.O_RDONLY|plainOpen, 0)
	if err != nil {
		return nil
	}
	if info, err := built.Stat(); err != nil || !info.Mode().IsRegular() {
		built.Close()
		return nil
	}
	return built
}
