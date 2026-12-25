package hostworker_test

// What an emulator session never leaves behind, follows, waits for or passes on. Additions to
// test_android_device.py: the product's build and the app in the emulator are foreign code, and the agent's
// input is what a model says.

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

var _ devicesession.Device = (*hostworker.AndroidDevice)(nil)

// has makes a stuck function: the calls with this argument.
func has(sign string) func([]string) bool {
	return func(args []string) bool { return slices.Contains(args, sign) }
}

// TestACutOffStartLeavesNoContainerAndNoFiles: killing the docker client does not end its container, and the
// session's context has ended when it must be removed.
func TestACutOffStartLeavesNoContainerAndNoFiles(t *testing.T) {
	for _, stage := range []string{"unpack", "assembleDebug", "-d", "wait-for-device", "getprop sys.boot_completed",
		"install", "screencap -p"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newEmulatorDocker()
				d.stuck = has(stage)
				host := phoneHost(t, d)
				if stage == "unpack" {
					host.Unpack = func(ctx context.Context, _, target string) error {
						return errors.Join(os.MkdirAll(target, 0o755), func() error { <-ctx.Done(); return ctx.Err() }())
					}
				}
				device := hostworker.NewAndroidDevice(host, phoneOffer)
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				began := time.Now()
				if _, err := device.Start(ctx, "source.tar.gz"); err == nil || time.Since(began) != 20*time.Second {
					t.Errorf("Start = %v after %v, want an error after 20 s", err, time.Since(began))
				}
				if err := device.Close(); err != nil {
					t.Errorf("Close = %v", err)
				}
				phoneGone(t, d, host)
			})
		})
	}
}

// TestEveryDockerCallHasItsTimeLimit: Python's timeouts; a call that hangs is exit 124 with Python's text.
func TestEveryDockerCallHasItsTimeLimit(t *testing.T) {
	cases := []struct {
		sign  string
		limit time.Duration
		error string
	}{
		{"assembleDebug", 1800 * time.Second, "the Android debug build failed:\ndocker run took longer than 1800s"},
		{"-d", 120 * time.Second, "the emulator did not start: docker run took longer than 120s"},
		{"wait-for-device", 600 * time.Second, "adb wait-for-device failed: docker exec took longer than 600s"},
		{"install", 300 * time.Second, "adb install failed: docker exec took longer than 300s"},
		{"monkey -p de.lehm.shop -c android.intent.category.LAUNCHER 1", 60 * time.Second, "adb shell failed: docker exec took longer than 60s"},
		{"screencap -p", 60 * time.Second, "adb exec-out failed: docker exec took longer than 60s"},
	}
	for _, c := range cases {
		t.Run(c.sign, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newEmulatorDocker()
				d.stuck = has(c.sign)
				host := phoneHost(t, d)
				device := hostworker.NewAndroidDevice(host, phoneOffer)
				_, err := device.Start(context.Background(), "source.tar.gz")
				if p := phoneProblem(t, err, ""); p.Message != c.error {
					t.Errorf("problem = %q, want %q", p.Message, c.error)
				}
				if got := d.call(t, c.sign).limit; got != c.limit {
					t.Errorf("limit = %v, want %v", got, c.limit)
				}
				if err := device.Close(); err != nil {
					t.Errorf("Close = %v", err)
				}
				phoneGone(t, d, host)
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		d := newEmulatorDocker()
		device := startedPhone(t, d)
		if _, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Tap, Target: "menu"}); err != nil {
			t.Fatal(err)
		}
		_ = device.Close()
		for sign, want := range map[string]time.Duration{"uiautomator dump /sdcard/forge-ui.xml": 30 * time.Second,
			"cat /sdcard/forge-ui.xml": 60 * time.Second, "input tap 60 140": 60 * time.Second, "rm": 60 * time.Second} {
			if got := d.call(t, sign).limit; got != want {
				t.Errorf("%s had %v, want %v", sign, got, want)
			}
		}
	})
}

// TestTheFilesGoEvenWhenDockerDoesNotAnswer: they are a customer's code.
func TestTheFilesGoEvenWhenDockerDoesNotAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newEmulatorDocker()
		host := phoneHost(t, d)
		device := hostworker.NewAndroidDevice(host, phoneOffer)
		if _, err := device.Start(context.Background(), "source.tar.gz"); err != nil {
			t.Fatal(err)
		}
		d.stuck = has("rm")
		began := time.Now()
		if err := device.Close(); err == nil || time.Since(began) != 60*time.Second {
			t.Errorf("Close = %v after %v, want an error after 60 s: the emulator may still run", err, time.Since(began))
		}
		clear(d.containers)
		phoneGone(t, d, host)
	})
}

// TestALinkTheBuildLeftIsNeverFollowed: the worker reads as root what foreign code wrote; nor does it take what
// is no file or has no end.
func TestALinkTheBuildLeftIsNeverFollowed(t *testing.T) {
	outside := t.TempDir()
	writeAPK(outside)
	secret := filepath.Join(outside, "app", "build", "outputs", "apk", "debug", "app-debug.apk")
	link := func(t *testing.T, target, path string) {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.Symlink(target, path)); err != nil {
			t.Skipf("this machine makes no symbolic links: %v", err)
		}
	}
	cases := map[string]func(t *testing.T, app string){
		"the APK": func(t *testing.T, app string) {
			link(t, secret, filepath.Join(app, "app/build/outputs/apk/debug/app-debug.apk"))
		},
		"the first folder": func(t *testing.T, app string) { link(t, filepath.Join(outside, "app"), filepath.Join(app, "app")) },
		"a folder between": func(t *testing.T, app string) {
			link(t, filepath.Join(outside, "app/build/outputs"), filepath.Join(app, "app/build/outputs"))
		},
		"a folder instead": func(_ *testing.T, app string) {
			_ = os.MkdirAll(filepath.Join(app, "app/build/outputs/apk/debug/app-debug.apk"), 0o755)
		},
		"more than 2 GiB": func(t *testing.T, app string) {
			if runtime.GOOS != "linux" {
				t.Skip("only Linux surely keeps the hole in this file off the disk")
			}
			writeAPK(app)
			if err := os.Truncate(filepath.Join(app, "app/build/outputs/apk/debug/app-debug.apk"), 2<<30+1); err != nil {
				t.Skipf("no such large files here: %v", err)
			}
		},
		"a named pipe": func(t *testing.T, app string) { // reading it would hang for ever
			pipe := filepath.Join(app, "app/build/outputs/apk/debug/app-debug.apk")
			_ = os.MkdirAll(filepath.Dir(pipe), 0o755)
			if err := exec.Command("mkfifo", pipe).Run(); err != nil {
				t.Skipf("no named pipes here: %v", err)
			}
		},
	}
	for name, built := range cases {
		t.Run(name, func(t *testing.T) {
			d := newEmulatorDocker()
			host := phoneHost(t, d)
			built(t, filepath.Join(host.Data, "probe")) // skips here, not in the build
			d.built = func(app string) { built(t, app) }
			device := hostworker.NewAndroidDevice(host, phoneOffer)
			_, err := device.Start(context.Background(), "source.tar.gz")
			phoneProblem(t, err, "the build made no debug APK")
			if slices.Contains(d.events, "emulator") {
				t.Error("an emulator got it")
			}
			_ = device.Close()
			phoneGone(t, d, host)
			if _, err := os.Stat(secret); err != nil {
				t.Errorf("cleaning up went through the link: %v", err)
			}
		})
	}
}

// TestWhatTheEmulatorSendsIsLimited: a dump or a screen may be large (more than the text Run keeps), but not
// without end, and an answer must stay one the server takes.
func TestWhatTheEmulatorSendsIsLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newEmulatorDocker()
		device := startedPhone(t, d)
		act := func(kind devicewire.ActionKind) (devicewire.DeviceAnswer, error) {
			return device.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: kind})
		}
		row := `<node text="` + strings.Repeat("ä", 100) + `" bounds="[0,0][9,9]"/>`
		d.ui = `<h><node text="the first" bounds="[0,0][9,9]"/>` + strings.Repeat(row, 4000) + `</h>` // 1 MB
		read, err := act(devicewire.Read)
		if err != nil || !strings.HasPrefix(read.Text, "View text='the first'") || len([]rune(read.Text)) != devicewire.MaxText || read.Validate() != nil {
			t.Errorf("a long screen = %d characters %.40q, %v; want the first %d", len([]rune(read.Text)), read.Text, err, devicewire.MaxText)
		}
		d.screen = phoneScreen + strings.Repeat("x", 6_000_000-len(phoneScreen)) // just MaxImageB64
		shot, err := act(devicewire.Screenshot)
		if err != nil || len(shot.ImageB64) != devicewire.MaxImageB64 || shot.Validate() != nil {
			t.Errorf("a large screenshot = %d characters, %v", len(shot.ImageB64), err)
		}
		d.screen += "x"
		_, err = act(devicewire.Screenshot)
		phoneProblem(t, err, "the screenshot is larger than")
		d.endless = "screencap -p"
		_, err = act(devicewire.Screenshot)
		phoneProblem(t, err, "the screenshot is larger than")
		d.endless = "cat /sdcard/forge-ui.xml"
		_, err = act(devicewire.Read)
		phoneProblem(t, err, "the screen's elements are larger than")
	})
}

// TestAnActionIsNeverMoreThanItsCommand: no input becomes a docker or adb option or a second shell command.
func TestAnActionIsNeverMoreThanItsCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newEmulatorDocker()
		device := startedPhone(t, d)
		for text, want := range map[string]string{"; reboot": "input text ';%sreboot'", "$(reboot)": "input text '$(reboot)'",
			"'; reboot #": `input text ''"'"';%sreboot%s#'`, "x\nreboot": "input text 'x\nreboot'", "`reboot`": "input text '`reboot`'"} {
			d.calls = nil
			if _, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Type, Text: text}); err != nil {
				t.Errorf("%q: %v", text, err)
			}
			if got := d.shell(t); !slices.Equal(got, []string{want}) {
				t.Errorf("%q: the shell got %q, want %q", text, got, want)
			}
			d.calls = nil
			_, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Tap, Target: text})
			phoneProblem(t, err, "nothing on the screen is called")
			if got := d.shell(t); len(got) != 1 {
				t.Errorf("the target %q reached the shell: %q", text, got)
			}
		}
		d.calls = nil
		_, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Type, Text: "a\x00b"})
		phoneProblem(t, err, "NUL") // no program takes one; the session goes on
		key := devicewire.Key("4; reboot")
		if _, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Press, Key: &key}); err == nil || len(d.shell(t)) != 0 {
			t.Errorf("an unknown key = %v, the shell got %q", err, d.shell(t))
		}
	})
	for _, image := range []string{"--privileged", "-v/:/host", "forge/x y", "forge/x\n"} {
		for _, build := range []bool{true, false} {
			synctest.Test(t, func(t *testing.T) {
				d, offer := newEmulatorDocker(), phoneOffer
				if offer.DeviceImage = image; build {
					offer.BuildImage, offer.DeviceImage = image, offer.BuildImage
				}
				_, err := hostworker.NewAndroidDevice(phoneHost(t, d), offer).Start(context.Background(), "source.tar.gz")
				phoneProblem(t, err, "the server sent an image name Docker cannot take")
				if len(d.calls) != 0 {
					t.Errorf("docker got %q", d.calls[0].args)
				}
			})
		}
	}
}

// TestAProblemDoesNotRepeatWhatWasTyped: it may be a password.
func TestAProblemDoesNotRepeatWhatWasTyped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newEmulatorDocker()
		device := startedPhone(t, d)
		d.answer = func([]string) (hostworker.DockerResult, bool) { return hostworker.DockerResult{Code: 1}, true }
		_, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 1, Kind: devicewire.Type, Text: "hunter2"})
		if p := phoneProblem(t, err, "adb shell failed: "); strings.Contains(p.Message+p.Hint, "hunter2") {
			t.Errorf("problem = %+v", p)
		}
	})
}
