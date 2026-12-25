package hostworker_test

// test_android_device.py for AndroidDevice: the debug APK built in gVisor, the emulator started with KVM but
// without privileges, the app installed and started, and the agent's actions turned into adb commands.

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

var _ hostworker.DeviceDocker = (*emulatorDocker)(nil)

func ptr[T any](v T) *T { return &v }

func TestTheAppIsBuiltInstalledAndStartedOnALockedDownEmulator(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newEmulatorDocker()
		d.bootAfter = 3
		host := phoneHost(t, d)
		device := hostworker.NewAndroidDevice(host, phoneOffer)
		work := filepath.Join(host.Data, "devices", phoneID)
		writeUnderWork := filepath.Join(work, "src", "android", "old")
		if err := errors.Join(os.MkdirAll(writeUnderWork, 0o755), os.WriteFile(filepath.Join(writeUnderWork, "x"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		first, err := device.Start(context.Background(), filepath.Join("somewhere", "source.tar.gz"))
		if err != nil {
			t.Fatal(err)
		}
		want := devicewire.DeviceAnswer{OK: true, Text: "de.lehm.shop runs on the emulator", MediaType: devicewire.PNG,
			ImageB64: base64.StdEncoding.EncodeToString([]byte(phoneScreen)), Width: 1080, Height: 2400}
		if first != want {
			t.Errorf("first answer = %+v, want %+v", first, want)
		}
		if took := time.Since(began); took != 9*time.Second { // 3 x 2 s until it booted, 3 s for the app
			t.Errorf("the start took %v, want 9 s", took)
		}
		if _, err := os.Stat(writeUnderWork); err == nil {
			t.Error("the files of an earlier try are still there")
		}
		if want := []string{"unpack source.tar.gz", "hand over " + phoneID, "network", "build", "emulator"}; !slices.Equal(d.events, want) {
			t.Errorf("order = %q, want %q", d.events, want)
		}
		build := cat([]string{"run", "--rm", "--runtime=runsc", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
			"--user", "1000:1000", "--read-only", "--tmpfs", "/tmp:rw,exec,size=4096m", "--network", "forge-build"}, resolvMount(host.Data), []string{
			"--memory", "6g", "--cpus", "4", "--pids-limit", "4096", "-v", filepath.Join(work, "src", "android") + ":/app",
			"-w", "/app", "-e", "HOME=/tmp", "-e", "GRADLE_USER_HOME=/tmp/gradle", "--label", "forge.app=lehm",
			"--label", "forge.role=device-build", "--label", "forge.job=" + phoneID,
			"forge/android-build:35", "./gradlew", "--no-daemon", "assembleDebug"})
		if got := d.call(t, "assembleDebug").args; !slices.Equal(got, build) {
			t.Errorf("build =\n%q, want\n%q", got, build)
		}
		emulator := []string{"run", "-d", "--rm", "--name", phoneName, "--cap-drop", "ALL", "--security-opt",
			"no-new-privileges", "--user", "1000:1000", "--group-add", groupOf(t, host.KVM), "--device", host.KVM,
			"--read-only", "--tmpfs", "/tmp:rw,exec,size=8192m", "-e", "HOME=/tmp", "--network", "forge-build",
			"--memory", "4g", "--cpus", "4", "--pids-limit", "2048", "-v", filepath.Join(work, "apk") + ":/apk:ro",
			"--label", "forge.app=lehm", "--label", "forge.role=device", "--label", "forge.job=" + phoneID,
			"forge/android-emulator:34"}
		if got := d.call(t, "-d").args; !slices.Equal(got, emulator) {
			t.Errorf("emulator =\n%q, want\n%q", got, emulator)
		}
		adb := slices.DeleteFunc(d.adbCalls(t), func(c []string) bool { return c[len(c)-1] == "getprop sys.boot_completed" })
		if want := [][]string{{"wait-for-device"}, {"install", "-r", "/apk/app-debug.apk"},
			{"shell", "monkey -p de.lehm.shop -c android.intent.category.LAUNCHER 1"}, {"exec-out", "screencap -p"}}; !slices.EqualFunc(adb, want, slices.Equal) {
			t.Errorf("adb = %q, want %q", adb, want)
		}
		if err := device.Close(); err != nil {
			t.Errorf("Close = %v", err)
		}
		if last := d.calls[len(d.calls)-1].args; !slices.Equal(last, []string{"rm", "-f", phoneName}) {
			t.Errorf("last call = %q", last)
		}
		phoneGone(t, d, host)
	})
}

// TestThePhonesUserCanReadTheAPK: the emulator runs as an unprivileged user, whatever the worker's umask.
func TestThePhonesUserCanReadTheAPK(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newEmulatorDocker()
		host := phoneHost(t, d)
		host.HandOver = nil // nothing to hand over
		d.answer = func(args []string) (hostworker.DockerResult, bool) {
			if args[1] == "-d" {
				folder := filepath.Join(host.Data, "devices", phoneID, "apk")
				for path, want := range map[string]os.FileMode{folder: 0o005, filepath.Join(folder, "app-debug.apk"): 0o004} {
					if info, err := os.Lstat(path); err != nil || runtime.GOOS != "windows" && info.Mode()&want != want {
						t.Errorf("%s: %v, %v", filepath.Base(path), info, err)
					}
				}
				if data, _ := os.ReadFile(filepath.Join(folder, "app-debug.apk")); string(data) != "APK" {
					t.Errorf("the emulator gets %q", data)
				}
			}
			return hostworker.DockerResult{}, false
		}
		if _, err := hostworker.NewAndroidDevice(host, phoneOffer).Start(context.Background(), "source.tar.gz"); err != nil {
			t.Error(err)
		}
	})
}

// TestAnAppWithoutAKnownPackageIsLookedUp: what the phone lists is the app's own claim, so only a plain
// application ID is taken.
func TestAnAppWithoutAKnownPackageIsLookedUp(t *testing.T) {
	for listed, want := range map[string]string{
		"package:de.lehm.shop\r\n":                          "de.lehm.shop",
		"package:x;reboot\npackage:-p\npackage:de.lehm.b\n": "de.lehm.b",
		"package:$(reboot)\n":                               "",
		"":                                                  "",
	} {
		synctest.Test(t, func(t *testing.T) {
			d := newEmulatorDocker()
			d.packages = []string{"", listed} // nothing before the install
			offer := phoneOffer
			offer.Package = ""
			_, err := hostworker.NewAndroidDevice(phoneHost(t, d), offer).Start(context.Background(), "source.tar.gz")
			if want == "" {
				phoneProblem(t, err, "the app's application ID was not found")
			} else if launch := "monkey -p " + want + " -c android.intent.category.LAUNCHER 1"; err != nil || !slices.Contains(d.shell(t), launch) {
				t.Errorf("%q: %v, shell %q, want %q", listed, err, d.shell(t), launch)
			}
			if strings.Contains(strings.Join(d.shell(t), "\n"), "reboot") {
				t.Errorf("the phone's shell got %q", d.shell(t))
			}
		})
	}
}

func TestTheAgentsActionsBecomeADBCommands(t *testing.T) {
	dump := "uiautomator dump /sdcard/forge-ui.xml"
	cases := []struct {
		action devicewire.DeviceAction
		text   string
		shell  []string
	}{
		{devicewire.DeviceAction{Kind: devicewire.Tap, Target: "Sign in"}, "tapped Button 'Sign in' at 540,2070", []string{dump, "input tap 540 2070"}},
		{devicewire.DeviceAction{Kind: devicewire.Tap, X: ptr(10), Y: ptr(20)}, "tapped at 10,20", []string{"input tap 10 20"}},
		{devicewire.DeviceAction{Kind: devicewire.Tap, X: ptr(0), Y: ptr(0), Target: "Sign in"}, "tapped at 0,0", []string{"input tap 0 0"}},
		{devicewire.DeviceAction{Kind: devicewire.Tap, X: ptr(10), Target: "menu"}, "tapped ImageButton 'menu' at 60,140", []string{dump, "input tap 60 140"}},
		{devicewire.DeviceAction{Kind: devicewire.Type, Text: "maria@lehm.de", Submit: true}, "typed and pressed Enter",
			[]string{"input text maria@lehm.de", "input keyevent 66"}},
		{devicewire.DeviceAction{Kind: devicewire.Type, Text: "it's 50% off"}, "typed", []string{`input text 'it'"'"'s%s50\%%soff'`}},
		{devicewire.DeviceAction{Kind: devicewire.Swipe, Direction: ptr(devicewire.Up)}, "swiped up", []string{"input swipe 540 2000 540 400 300"}},
		{devicewire.DeviceAction{Kind: devicewire.Swipe, Direction: ptr(devicewire.Down)}, "swiped down", []string{"input swipe 540 400 540 2000 300"}},
		{devicewire.DeviceAction{Kind: devicewire.Swipe, Direction: ptr(devicewire.Left)}, "swiped left", []string{"input swipe 900 1200 180 1200 300"}},
		{devicewire.DeviceAction{Kind: devicewire.Swipe, Direction: ptr(devicewire.Right)}, "swiped right", []string{"input swipe 180 1200 900 1200 300"}},
		{devicewire.DeviceAction{Kind: devicewire.Press, Key: ptr(devicewire.KeyBack)}, "pressed back", []string{"input keyevent 4"}},
		{devicewire.DeviceAction{Kind: devicewire.Press, Key: ptr(devicewire.KeyHome)}, "pressed home", []string{"input keyevent 3"}},
		{devicewire.DeviceAction{Kind: devicewire.Press, Key: ptr(devicewire.KeyEnter)}, "pressed enter", []string{"input keyevent 66"}},
		{devicewire.DeviceAction{Kind: devicewire.Press, Key: ptr(devicewire.KeyTab)}, "pressed tab", []string{"input keyevent 61"}},
		{devicewire.DeviceAction{Kind: devicewire.Press, Key: ptr(devicewire.KeyEscape)}, "pressed escape", []string{"input keyevent 111"}},
		{devicewire.DeviceAction{Kind: devicewire.Press, Key: ptr(devicewire.KeyMenu)}, "pressed menu", []string{"input keyevent 82"}},
		{devicewire.DeviceAction{Kind: devicewire.Press, Key: ptr(devicewire.KeyDelete)}, "pressed delete", []string{"input keyevent 67"}},
		{devicewire.DeviceAction{Kind: devicewire.Press}, "", nil},
		{devicewire.DeviceAction{Kind: devicewire.Screenshot}, "", nil},
	}
	synctest.Test(t, func(t *testing.T) {
		d := newEmulatorDocker()
		device := startedPhone(t, d)
		for i, c := range cases {
			d.calls, c.action.Seq = nil, i+1
			began := time.Now()
			answer, err := device.Act(context.Background(), c.action)
			if err != nil || !answer.OK || answer.Seq != i+1 || answer.Text != c.text || answer.ImageB64 == "" || answer.Width != 1080 {
				t.Errorf("%s %s = %.200v, %v; want %q and a screen", c.action.Kind, c.text, answer, err, c.text)
			}
			if got := d.shell(t); !slices.Equal(got, c.shell) {
				t.Errorf("%q: the shell got %q, want %q", c.text, got, c.shell)
			}
			if took := time.Since(began); took != 800*time.Millisecond { // for the animations
				t.Errorf("%q took %v, want 0.8 s", c.text, took)
			}
		}
		read, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 90, Kind: devicewire.Read})
		if err != nil || !read.OK || read.Seq != 90 || !strings.Contains(read.Text, "\nImageButton name='Open menu' (0,80,120,120) tappable") ||
			read.ImageB64 != "" || read.MediaType != devicewire.PNG {
			t.Errorf("read = %+v, %v", read, err)
		}
		_, err = device.Act(context.Background(), devicewire.DeviceAction{Seq: 91, Kind: devicewire.Tap, Target: "Checkout"})
		if p := phoneProblem(t, err, "nothing on the screen is called 'Checkout'"); p.Hint != "device_read lists what is there; or tap a point x,y" {
			t.Errorf("hint = %q", p.Hint)
		}
		d.ui, d.screen = "<broken", "" // a screen that cannot be read
		read, err = device.Act(context.Background(), devicewire.DeviceAction{Seq: 92, Kind: devicewire.Read})
		if err != nil || read.Text != "no elements with text on this screen" {
			t.Errorf("read = %+v, %v", read, err)
		}
		if _, err := device.Act(context.Background(), devicewire.DeviceAction{Seq: 93, Kind: devicewire.Screenshot}); err != nil {
			t.Error(err)
		}
		d.calls = nil // the size is not known now: Python's 1080 x 1920; without a direction it is up
		_, err = device.Act(context.Background(), devicewire.DeviceAction{Seq: 94, Kind: devicewire.Swipe})
		if got := d.shell(t); err != nil || !slices.Equal(got, []string{"input swipe 540 1600 540 320 300"}) {
			t.Errorf("swipe = %q, %v", got, err)
		}
	})
}

func TestAHostWithoutKVMOrAFailingStartSaysWhy(t *testing.T) {
	failing := func(sign string, code int, out, stderr string) func(*emulatorDocker, *hostworker.AndroidHost, *devicewire.DeviceOffer) {
		return func(d *emulatorDocker, _ *hostworker.AndroidHost, _ *devicewire.DeviceOffer) {
			d.answer = func(args []string) (hostworker.DockerResult, bool) {
				return hostworker.DockerResult{Code: code, Out: out, Err: stderr}, slices.Contains(args, sign)
			}
		}
	}
	type change = func(*emulatorDocker, *hostworker.AndroidHost, *devicewire.DeviceOffer)
	cases := []struct {
		change      change
		error, hint string
	}{
		{func(_ *emulatorDocker, h *hostworker.AndroidHost, _ *devicewire.DeviceOffer) { h.KVM += "-missing" },
			"this host cannot run Android emulators: it has no /dev/kvm", "the admin turns on KVM (nested virtualisation on a VM)"},
		{func(_ *emulatorDocker, _ *hostworker.AndroidHost, o *devicewire.DeviceOffer) { o.BuildImage = "" },
			"the server sent no build or emulator image", ""},
		{func(_ *emulatorDocker, _ *hostworker.AndroidHost, o *devicewire.DeviceOffer) { o.DeviceImage = "" },
			"the server sent no build or emulator image", ""},
		{func(_ *emulatorDocker, h *hostworker.AndroidHost, _ *devicewire.DeviceOffer) {
			h.Unpack = func(context.Context, string, string) error {
				return errors.New("x: links and devices are not unpacked")
			}
		}, "the source was refused: x: links and devices are not unpacked", ""},
		{func(_ *emulatorDocker, h *hostworker.AndroidHost, _ *devicewire.DeviceOffer) {
			h.Unpack = func(_ context.Context, _, target string) error { return os.MkdirAll(target, 0o755) }
		}, "the product has no Android app (android/gradlew)", ""},
		{failing("assembleDebug", 1, "", "Compilation failed: MainActivity.kt:3"),
			"the Android debug build failed:\nCompilation failed: MainActivity.kt:3", ""},
		{failing("assembleDebug", 1, strings.Repeat("a", 9000)+"\n", strings.Repeat("ä", 2999)+"\n"),
			"the Android debug build failed:\n\n" + strings.Repeat("ä", 2999), ""}, // the last 3000 characters of both
		{func(d *emulatorDocker, _ *hostworker.AndroidHost, _ *devicewire.DeviceOffer) {
			d.built = func(string) {}
		},
			"the build made no debug APK", ""},
		{failing("-d", 125, "", "x"+strings.Repeat("ä", 500)), "the emulator did not start: " + strings.Repeat("ä", 500), ""},
		{failing("install", 1, "Failure [INSTALL_FAILED]", "adb: failed\n"), "adb install failed: Failure [INSTALL_FAILED]\nadb: failed", ""},
		{func(d *emulatorDocker, _ *hostworker.AndroidHost, _ *devicewire.DeviceOffer) { d.bootAfter = 1 << 30 },
			"Android did not finish booting in time", ""},
	}
	for _, c := range cases {
		synctest.Test(t, func(t *testing.T) {
			d := newEmulatorDocker()
			host, offer := phoneHost(t, d), phoneOffer
			c.change(d, &host, &offer)
			device, began := hostworker.NewAndroidDevice(host, offer), time.Now()
			_, err := device.Start(context.Background(), "source.tar.gz")
			if p := phoneProblem(t, err, ""); p.Message != c.error || p.Hint != c.hint {
				t.Errorf("problem = %.200q, %q; want %.200q, %q", p.Message, p.Hint, c.error, c.hint)
			}
			if took := time.Since(began); d.bootAfter > 0 && took != 600*time.Second {
				t.Errorf("gave up after %v, want 600 s", took)
			}
			if err := device.Close(); err != nil {
				t.Errorf("Close = %v", err)
			}
			phoneGone(t, d, host)
		})
	}
}
