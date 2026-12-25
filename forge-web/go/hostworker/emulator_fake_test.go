package hostworker_test

// emulatorDocker is test_android_device.py's EmulatorDocker: Docker that builds an APK and runs an emulator
// that answers adb as a booted phone. Like the real docker program (UW06a) Run keeps only the last 64 KiB of
// text, RunOut is byte for byte, and killing the client leaves its container behind. The tests run in
// testing/synctest, so a docker call that hangs takes its virtual minutes at once.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

const (
	phoneID     = "dddddddddddddddddddddddddddddddd"
	phoneName   = "forge-device-dddddddddddddddd"
	phoneScreen = "\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x04\x38\x00\x00\x09\x60rest" // 1080 x 2400
	phoneUI     = `<?xml version='1.0' encoding='UTF-8'?><hierarchy rotation="0">
<node class="android.widget.FrameLayout" text="" content-desc="" resource-id="" clickable="false"
 bounds="[0,0][1080,2400]">
 <node class="android.widget.TextView" text="Opening hours" content-desc="" resource-id=""
  clickable="false" bounds="[40,200][1040,260]"/>
 <node class="android.widget.Button" text="Sign in" content-desc="" resource-id="shop:id/login"
  clickable="true" bounds="[100,2000][980,2140]"/>
 <node class="android.widget.ImageButton" text="" content-desc="Open menu" resource-id=""
  clickable="true" bounds="[0,80][120,200]"/>
</node></hierarchy>`
)

var phoneOffer = devicewire.DeviceOffer{ID: phoneID, Platform: devicewire.PlatformAndroid,
	Project: strings.Repeat("e", 32), App: "lehm", Package: "de.lehm.shop", BuildImage: "forge/android-build:35",
	DeviceImage: "forge/android-emulator:34", StartTimeoutS: 60, MaxS: 600}

// phoneCall is one docker call and how long it was allowed to take (0: no deadline).
type phoneCall struct {
	args  []string
	limit time.Duration
}

type emulatorDocker struct {
	mu         sync.Mutex
	calls      []phoneCall
	events     []string          // unpack, hand over, network, build, emulator: in order
	containers map[string]string // the containers there are -> their forge.job label

	screen, ui string
	packages   []string                                            // the answers to `pm list packages -3`, the last one repeated
	bootAfter  int                                                 // how many times getprop answers "0" first
	built      func(app string)                                    // what the build leaves in android/; nil: the APK
	answer     func(args []string) (hostworker.DockerResult, bool) // answers a call instead of the stand-in
	stuck      func(args []string) bool                            // calls that hang until their context ends
	endless    string                                              // the exec-out command that never stops printing
}

func newEmulatorDocker() *emulatorDocker {
	return &emulatorDocker{containers: map[string]string{}, screen: phoneScreen, ui: phoneUI}
}

func (d *emulatorDocker) event(what string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, what)
}

// Run is hostworker.Docker.
func (d *emulatorDocker) Run(ctx context.Context, args ...string) (hostworker.DockerResult, error) {
	var out strings.Builder
	result, err := d.do(ctx, &out, args)
	if text := out.String(); err == nil && text != "" {
		result.Out = strings.ToValidUTF8(text[max(0, len(text)-64<<10):], "�")
	}
	return result, err
}

// RunOut is Run with stdout into w.
func (d *emulatorDocker) RunOut(ctx context.Context, w io.Writer, args ...string) (hostworker.DockerResult, error) {
	return d.do(ctx, w, args)
}

func (d *emulatorDocker) do(ctx context.Context, w io.Writer, args []string) (hostworker.DockerResult, error) {
	if err := ctx.Err(); err != nil {
		return hostworker.DockerResult{}, err
	}
	if strings.Contains(strings.Join(args, ""), "\x00") {
		return hostworker.DockerResult{}, errors.New("fork/exec docker: invalid argument")
	}
	seen := phoneCall{args: slices.Clone(args)}
	if deadline, ok := ctx.Deadline(); ok {
		seen.limit = time.Until(deadline)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, seen)
	name := ""
	if args[0] == "run" {
		name = d.create(args)
	}
	if d.stuck != nil && d.stuck(args) {
		d.mu.Unlock()
		<-ctx.Done()
		d.mu.Lock()
		return hostworker.DockerResult{}, ctx.Err()
	}
	if d.answer != nil {
		if result, ok := d.answer(args); ok {
			return result, nil
		}
	}
	switch args[0] {
	case "run":
		if args[1] != "-d" { // the build; --rm
			delete(d.containers, name)
			app := strings.TrimSuffix(args[slices.Index(args, "-v")+1], ":/app")
			if d.built != nil {
				d.built(app)
			} else {
				writeAPK(app)
			}
		}
	case "ps":
		i := slices.Index(args, "--filter")
		for name, job := range d.containers {
			if i > 0 && args[i+1] == "label=forge.job="+job {
				fmt.Fprintln(w, name)
			}
		}
	case "rm":
		for _, name := range args[1:] {
			delete(d.containers, name)
		}
	case "exec":
		if _, ok := d.containers[args[1]]; !ok {
			return hostworker.DockerResult{Code: 1, Err: "Error response from daemon: No such container: " + args[1]}, nil
		}
		return d.adb(w, args[3:])
	}
	return hostworker.DockerResult{}, nil
}

// create remembers a run's container; its name.
func (d *emulatorDocker) create(args []string) string {
	name, job := "build-1", ""
	for i := 1; i < len(args); i++ {
		if args[i-1] == "--name" {
			name = args[i]
		}
		if value, ok := strings.CutPrefix(args[i], "forge.job="); ok {
			job = value
		}
	}
	d.containers[name] = job
	d.events = append(d.events, map[bool]string{true: "build", false: "emulator"}[name == "build-1"])
	return name
}

func (d *emulatorDocker) adb(w io.Writer, args []string) (hostworker.DockerResult, error) {
	said := ""
	switch command := args[len(args)-1]; {
	case d.endless != "" && command == d.endless:
		for range 1024 { // 64 MiB, so a device without a limit still ends
			if _, err := io.WriteString(w, strings.Repeat("<", 64<<10)); err != nil {
				return hostworker.DockerResult{}, err
			}
		}
	case command == "getprop sys.boot_completed":
		said = "1\n"
		if d.bootAfter > 0 {
			d.bootAfter--
			said = "0\n"
		}
	case command == "screencap -p":
		said = d.screen
	case command == "cat /sdcard/forge-ui.xml":
		said = d.ui
	case command == "pm list packages -3" && len(d.packages) > 0:
		said = d.packages[0]
		if len(d.packages) > 1 {
			d.packages = d.packages[1:]
		}
	}
	_, err := io.WriteString(w, said)
	return hostworker.DockerResult{}, err
}

// writeAPK is a build that worked.
func writeAPK(app string) {
	apk := filepath.Join(app, "app", "build", "outputs", "apk", "debug", "app-debug.apk")
	_ = os.MkdirAll(filepath.Dir(apk), 0o755)
	_ = os.WriteFile(apk, []byte("APK"), 0o600)
}

// adbCalls are the arguments after `exec <name> adb`; every exec must go to the session's emulator.
func (d *emulatorDocker) adbCalls(t *testing.T) [][]string {
	t.Helper()
	var found [][]string
	for _, c := range d.calls {
		if c.args[0] == "exec" {
			if !slices.Equal(c.args[1:3], []string{phoneName, "adb"}) {
				t.Errorf("docker %q is not adb in the session's emulator", c.args)
			}
			found = append(found, c.args[3:])
		}
	}
	return found
}

// shell are the commands given to the phone's shell.
func (d *emulatorDocker) shell(t *testing.T) []string {
	t.Helper()
	var found []string
	for _, c := range d.adbCalls(t) {
		if c[0] == "shell" {
			if len(c) != 2 {
				t.Errorf("adb %q: the command must be one argument", c)
			}
			found = append(found, c[1])
		}
	}
	return found
}

// call is the first docker call that has all these arguments.
func (d *emulatorDocker) call(t *testing.T, wanted ...string) phoneCall {
	t.Helper()
	for _, c := range d.calls {
		if !slices.ContainsFunc(wanted, func(a string) bool { return !slices.Contains(c.args, a) }) {
			return c
		}
	}
	t.Fatalf("no docker call with %q", wanted)
	return phoneCall{}
}

// phoneHost is a host with /dev/kvm (a plain file) whose Docker is d; its Unpack writes a product with an
// Android app, as test_android_device.py's packed().
func phoneHost(t *testing.T, d *emulatorDocker) hostworker.AndroidHost {
	t.Helper()
	kvm := filepath.Join(t.TempDir(), "kvm")
	if err := os.WriteFile(kvm, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return hostworker.AndroidHost{Docker: d, Data: filepath.Join(t.TempDir(), "data"), User: "1000:1000", KVM: kvm,
		Unpack: func(_ context.Context, archive, target string) error {
			d.event("unpack " + filepath.Base(archive))
			app := filepath.Join(target, "android")
			return errors.Join(os.MkdirAll(app, 0o755), os.WriteFile(filepath.Join(app, "gradlew"), []byte("#!/bin/sh"), 0o755))
		},
		HandOver:     func(folder string) error { d.event("hand over " + filepath.Base(folder)); return nil },
		BuildNetwork: func(context.Context) error { d.event("network"); return nil },
	}
}

// startedPhone is a device whose app runs; the docker calls until then are forgotten.
func startedPhone(t *testing.T, d *emulatorDocker) *hostworker.AndroidDevice {
	t.Helper()
	device := hostworker.NewAndroidDevice(phoneHost(t, d), phoneOffer)
	if _, err := device.Start(context.Background(), "source.tar.gz"); err != nil {
		t.Fatalf("Start = %v", err)
	}
	d.calls = nil
	return device
}

// phoneGone checks that neither a container nor a file of the session is left.
func phoneGone(t *testing.T, d *emulatorDocker, host hostworker.AndroidHost) {
	t.Helper()
	if len(d.containers) != 0 {
		t.Errorf("containers left: %v", d.containers)
	}
	if _, err := os.Lstat(filepath.Join(host.Data, "devices", phoneID)); !os.IsNotExist(err) {
		t.Errorf("the session's folder is still there (%v)", err)
	}
}

// phoneProblem is err as a *devicesession.Problem whose message holds text.
func phoneProblem(t *testing.T, err error, text string) *devicesession.Problem {
	t.Helper()
	var problem *devicesession.Problem
	if !errors.As(err, &problem) {
		t.Fatalf("error = %v (%T), want a *devicesession.Problem", err, err)
	}
	if !strings.Contains(problem.Message, text) {
		t.Errorf("problem = %.500q, want %q", problem.Message, text)
	}
	return problem
}

// groupOf is a file's group as os.Stat tells it ("0" where files have none).
func groupOf(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if gid := reflect.Indirect(reflect.ValueOf(info.Sys())).FieldByName("Gid"); gid.IsValid() {
		return fmt.Sprint(gid.Uint())
	}
	return "0"
}
