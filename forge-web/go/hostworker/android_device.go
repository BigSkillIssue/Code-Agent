package hostworker

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

// An Android emulator for Forge's agent: the product's Android app, built from its packed source as a debug
// APK, installed and started on an emulator and driven through adb. The emulator needs KVM, which gVisor does
// not pass on, so its container runs on Docker's default runtime: no capabilities, no new privileges, an
// unprivileged user (in the group of /dev/kvm), a read-only image, limits, and the build network. The app's own
// code runs inside the Android VM, a second wall. The APK is built like every build, in gVisor without secrets.

// KVMDevice is what an emulator needs of its host.
const KVMDevice = "/dev/kvm"

// How long each docker call of a session may take, and the waits between them.
const (
	apkWait     = 1800 * time.Second
	launchWait  = 120 * time.Second
	bootWait    = 600 * time.Second
	installWait = 300 * time.Second
	uiWait      = 30 * time.Second
	adbWait     = 60 * time.Second // every other call, and removing the emulator
	bootPause   = 2 * time.Second
	launchPause = 3 * time.Second
	settlePause = 800 * time.Millisecond // the screen after an action, once animations have run
)

// The most a session takes from the build and the emulator; what they send is foreign.
const (
	maxAPK    = 2 << 30
	maxScreen = devicewire.MaxImageB64 / 4 * 3 // bytes whose base64 an answer can still carry
	maxDump   = 8 << 20
)

const uiDump = "/sdcard/forge-ui.xml"

var (
	apkStages    = []string{"app", "build", "outputs", "apk", "debug", "app-debug.apk"}
	plainPackage = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]*$`) // needs no quoting for the phone's shell
	keyCodes     = map[devicewire.Key]string{devicewire.KeyBack: "4", devicewire.KeyHome: "3", devicewire.KeyEnter: "66",
		devicewire.KeyTab: "61", devicewire.KeyEscape: "111", devicewire.KeyMenu: "82", devicewire.KeyDelete: "67"}
)

// DeviceDocker is what a device needs of docker: a screenshot is binary, so both ways of running it.
type DeviceDocker = DockerWithStream

// AndroidHost is what an emulator session uses of its host.
type AndroidHost struct {
	Docker       DeviceDocker
	Data         string // the data folder; a session works in <Data>/devices/<id>
	User         string // "uid:gid" the containers run as
	KVM          string // "": KVMDevice
	Unpack       func(ctx context.Context, archive, target string) error
	HandOver     func(folder string) error // gives a folder to the containers' user; nil: nothing to hand over
	BuildNetwork func(ctx context.Context) error
}

// AndroidDevice is one emulator session on this host. Make one with NewAndroidDevice.
type AndroidDevice struct {
	host          AndroidHost
	offer         devicewire.DeviceOffer
	work, name    string
	launched      bool // there may be an emulator to remove
	width, height int  // of the last screenshot; 0: not known
}

// NewAndroidDevice is the session offer on host.
func NewAndroidDevice(host AndroidHost, offer devicewire.DeviceOffer) *AndroidDevice {
	if host.KVM == "" {
		host.KVM = KVMDevice
	}
	return &AndroidDevice{host: host, offer: offer, work: filepath.Join(host.Data, "devices", offer.ID),
		name: "forge-device-" + cutRunes(offer.ID, 16)}
}

// Device is the emulator session offer on this runner's host, for Client.MakeDevice.
func (r *HostRunner) Device(offer devicewire.DeviceOffer) devicesession.Device {
	host := AndroidHost{Docker: r.Docker, Data: r.Data, User: r.User, BuildNetwork: r.ensureBuildNetwork,
		Unpack: func(_ context.Context, archive, target string) error { return unpack(archive, target) }}
	if r.Owner != nil {
		host.HandOver = func(folder string) error { return handOver(folder, *r.Owner) }
	}
	return NewAndroidDevice(host, offer)
}

// problem is a *devicesession.Problem without a hint.
func problem(message string) error { return &devicesession.Problem{Message: message} }

// Start builds the APK, boots the emulator, installs and starts the app: its first screen, as answer 0.
func (d *AndroidDevice) Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error) {
	app, err := d.launch(ctx, source)
	if err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	if err := pause(ctx, launchPause); err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	return d.screen(ctx, 0, app+" runs on the emulator")
}

// launch does all of Start but the screenshot; the app's application ID.
func (d *AndroidDevice) launch(ctx context.Context, source string) (string, error) {
	group, err := d.check()
	if err != nil {
		return "", err
	}
	if err := d.build(ctx, source); err != nil {
		return "", err
	}
	if err := d.boot(ctx, group); err != nil {
		return "", err
	}
	app := d.offer.Package
	if app == "" {
		if app, err = d.installedPackage(ctx); err != nil {
			return "", err
		}
	}
	if _, err := d.adb(ctx, installWait, "install", "-r", "/apk/app-debug.apk"); err != nil {
		return "", err
	}
	if app == "" {
		if app, err = d.installedPackage(ctx); err != nil {
			return "", err
		}
	}
	if !plainPackage.MatchString(app) {
		return "", problem("the app's application ID was not found")
	}
	return app, d.shell(ctx, "monkey -p "+app+" -c android.intent.category.LAUNCHER 1")
}

// check refuses what cannot work before anything is built; the group of /dev/kvm.
func (d *AndroidDevice) check() (string, error) {
	info, err := os.Stat(d.host.KVM)
	if err != nil {
		return "", &devicesession.Problem{Message: "this host cannot run Android emulators: it has no " + KVMDevice,
			Hint: "the admin turns on KVM (nested virtualisation on a VM)"}
	}
	for _, image := range []string{d.offer.BuildImage, d.offer.DeviceImage} {
		if image == "" {
			return "", problem("the server sent no build or emulator image")
		}
		odd := func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }
		if strings.HasPrefix(image, "-") || strings.ContainsFunc(image, odd) { // docker would read an option
			return "", problem("the server sent an image name Docker cannot take")
		}
	}
	return fileGroup(info), nil
}

// build leaves the debug APK of the packed source in <work>/apk, built in gVisor without secrets.
func (d *AndroidDevice) build(ctx context.Context, source string) error {
	folder, err := d.unpack(ctx, source)
	if err != nil {
		return err
	}
	if err := d.host.BuildNetwork(ctx); err != nil {
		var known *HostError
		if errors.As(err, &known) {
			return &devicesession.Problem{Message: known.Msg, Hint: known.HintText}
		}
		return err
	}
	built, err := dockerFor(ctx, d.host.Docker, apkWait, d.buildArgs(folder)...)
	if err != nil || built.Code != 0 {
		// Only the docker client surely ended; its container may still run and write the folder.
		removeLabelled(ctx, d.host.Docker, d.offer.ID)
	}
	if err != nil {
		return err
	}
	if built.Code != 0 {
		return problem("the Android debug build failed:\n" + lastRunes(built.Tail(), 3000))
	}
	return d.takeAPK(ctx, folder)
}

// unpack unpacks the source for the containers' user; the folder of the product's Android app.
func (d *AndroidDevice) unpack(ctx context.Context, source string) (string, error) {
	if err := freshDir(d.work); err != nil { // nothing of an earlier try
		return "", err
	}
	src := filepath.Join(d.work, "src")
	if err := d.host.Unpack(ctx, source, src); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", problem("the source was refused: " + err.Error())
	}
	folder := filepath.Join(src, androidFolder)
	if !plainFolder(src, androidFolder) || !isFile(filepath.Join(folder, "gradlew")) {
		return "", problem("the product has no Android app (android/gradlew)")
	}
	if d.host.HandOver != nil {
		return folder, d.host.HandOver(d.work)
	}
	return folder, nil
}

// takeAPK copies the APK the build left in folder to <work>/apk, which the build could not write.
func (d *AndroidDevice) takeAPK(ctx context.Context, folder string) error {
	apk := openBuilt(folder, apkStages)
	if apk == nil {
		return problem("the build made no debug APK")
	}
	defer apk.Close()
	if info, err := apk.Stat(); err != nil || info.Size() > maxAPK {
		return problem(fmt.Sprintf("the build made no debug APK of at most %d bytes", maxAPK))
	}
	target := filepath.Join(d.work, "apk")
	if err := os.Mkdir(target, 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(target, "app-debug.apk"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, jobReader{ctx, apk})
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	// The emulator's user is not the worker: it must be able to read both, whatever the worker's umask.
	return errors.Join(err, os.Chmod(target, 0o755), os.Chmod(out.Name(), 0o644))
}

// buildArgs is `docker run` for the debug build.
func (d *AndroidDevice) buildArgs(folder string) []string {
	args := append([]string{"run", "--rm"}, hardened(d.host.User)...)
	return append(args, "--read-only", "--tmpfs", "/tmp:rw,exec,size=4096m", "--network", buildNetwork,
		"--memory", "6g", "--cpus", "4", "--pids-limit", "4096", // Gradle and the Kotlin compiler
		"-v", folder+":/app", "-w", "/app", "-e", "HOME=/tmp", "-e", "GRADLE_USER_HOME=/tmp/gradle",
		"--label", "forge.app="+d.offer.App, "--label", "forge.role=device-build", "--label", "forge.job="+d.offer.ID,
		d.offer.BuildImage, "./gradlew", "--no-daemon", "assembleDebug")
}

// emulatorArgs is `docker run` for the emulator, on Docker's own runtime: gVisor has no KVM.
func (d *AndroidDevice) emulatorArgs(group string) []string {
	return []string{"run", "-d", "--rm", "--name", d.name, "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--user", d.host.User, "--group-add", group, "--device", d.host.KVM,
		"--read-only", "--tmpfs", "/tmp:rw,exec,size=8192m", "-e", "HOME=/tmp", "--network", buildNetwork,
		"--memory", "4g", "--cpus", "4", "--pids-limit", "2048", "-v", filepath.Join(d.work, "apk") + ":/apk:ro",
		"--label", "forge.app=" + d.offer.App, "--label", "forge.role=device", "--label", "forge.job=" + d.offer.ID,
		d.offer.DeviceImage}
}

// boot starts the emulator and waits until Android has booted.
func (d *AndroidDevice) boot(ctx context.Context, group string) error {
	d.launched = true
	started, err := dockerFor(ctx, d.host.Docker, launchWait, d.emulatorArgs(group)...)
	if err != nil {
		return err
	}
	if started.Code != 0 {
		return problem("the emulator did not start: " + lastRunes(started.Tail(), 500))
	}
	if _, err := d.adb(ctx, bootWait, "wait-for-device"); err != nil {
		return err
	}
	for range bootWait / bootPause {
		booted, err := d.try(ctx, adbWait, "shell", "getprop sys.boot_completed")
		if err != nil {
			return err
		}
		if strings.TrimSpace(booted.Out) == "1" {
			return nil
		}
		if err := pause(ctx, bootPause); err != nil {
			return err
		}
	}
	return problem("Android did not finish booting in time")
}

// installedPackage is the one app installed besides Android's own ("": none with a plain name).
func (d *AndroidDevice) installedPackage(ctx context.Context) (string, error) {
	listed, err := d.try(ctx, adbWait, "shell", "pm list packages -3")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(listed.Out) {
		if name := strings.TrimSpace(strings.TrimPrefix(line, "package:")); plainPackage.MatchString(name) {
			return name, nil
		}
	}
	return "", nil
}

// Act does one action and shows the screen afterwards (a read: the screen's elements instead).
func (d *AndroidDevice) Act(ctx context.Context, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error) {
	if action.Kind == devicewire.Read {
		return d.read(ctx, action.Seq)
	}
	note, err := d.do(ctx, action)
	if err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	if err := pause(ctx, settlePause); err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	return d.screen(ctx, action.Seq, note)
}

// read is the screen's elements as text, as many as an answer carries.
func (d *AndroidDevice) read(ctx context.Context, seq int) (devicewire.DeviceAnswer, error) {
	items, err := d.ui(ctx)
	if err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	lines := make([]string, len(items))
	for i, item := range items {
		lines[i] = item.Line()
	}
	text := strings.Join(lines, "\n")
	if text == "" {
		text = "no elements with text on this screen"
	}
	return devicewire.DeviceAnswer{Seq: seq, OK: true, Text: cutRunes(text, devicewire.MaxText), MediaType: devicewire.PNG}, nil
}

// do is the action itself; what it did, in a few words.
func (d *AndroidDevice) do(ctx context.Context, action devicewire.DeviceAction) (string, error) {
	switch action.Kind {
	case devicewire.Tap:
		return d.tap(ctx, action)
	case devicewire.Type:
		return d.write(ctx, action)
	case devicewire.Swipe:
		direction := devicewire.Up
		if action.Direction != nil {
			direction = *action.Direction
		}
		return "swiped " + string(direction), d.shell(ctx, "input swipe "+d.swipe(direction)+" 300")
	case devicewire.Press:
		if action.Key == nil {
			return "", nil
		}
		code, ok := keyCodes[*action.Key]
		if !ok {
			return "", problem("the emulator has no key " + pyRepr(string(*action.Key)))
		}
		return "pressed " + string(*action.Key), d.shell(ctx, "input keyevent "+code)
	}
	return "", nil // a screenshot: the answer shows it
}

// tap taps the point given, or else the middle of the element with that text or name.
func (d *AndroidDevice) tap(ctx context.Context, action devicewire.DeviceAction) (string, error) {
	if action.X != nil && action.Y != nil {
		at := fmt.Sprintf("at %d,%d", *action.X, *action.Y)
		return "tapped " + at, d.shell(ctx, fmt.Sprintf("input tap %d %d", *action.X, *action.Y))
	}
	items, err := d.ui(ctx)
	if err != nil {
		return "", err
	}
	found, ok := FindElement(items, action.Target)
	if !ok {
		return "", &devicesession.Problem{Message: "nothing on the screen is called " + pyRepr(action.Target),
			Hint: "device_read lists what is there; or tap a point x,y"}
	}
	x, y := found.Center()
	return fmt.Sprintf("tapped %s %s at %d,%d", found.Kind, pyRepr(action.Target), x, y),
		d.shell(ctx, fmt.Sprintf("input tap %d %d", x, y))
}

// write types the action's text. What it says never repeats the text, which may be a password.
func (d *AndroidDevice) write(ctx context.Context, action devicewire.DeviceAction) (string, error) {
	if strings.Contains(action.Text, "\x00") {
		return "", problem("a text with a NUL character cannot be typed")
	}
	if err := d.shell(ctx, "input text "+TypedText(action.Text)); err != nil || !action.Submit {
		return "typed", err
	}
	return "typed and pressed Enter", d.shell(ctx, "input keyevent "+keyCodes[devicewire.KeyEnter])
}

// swipe is where a swipe across the middle of the screen begins and ends.
func (d *AndroidDevice) swipe(direction devicewire.Direction) string {
	width, height := d.width, d.height
	if width == 0 && height == 0 {
		width, height = 1080, 1920
	}
	x, y, dx, dy := width/2, height/2, 0, 0
	switch direction {
	case devicewire.Down:
		dy = height / 3
	case devicewire.Left:
		dx = -(width / 3)
	case devicewire.Right:
		dx = width / 3
	default:
		dy = -(height / 3)
	}
	return fmt.Sprintf("%d %d %d %d", x-dx, y-dy, x+dx, y+dy)
}

// ui is the screen's elements now.
func (d *AndroidDevice) ui(ctx context.Context) ([]Element, error) {
	if _, err := d.adb(ctx, uiWait, "shell", "uiautomator dump "+uiDump); err != nil {
		return nil, err
	}
	dumped, err := d.capture(ctx, "cat "+uiDump, maxDump, "the screen's elements are")
	if err != nil {
		return nil, err
	}
	return Elements(strings.ToValidUTF8(string(dumped), "\uFFFD")), nil
}

// screen is a screenshot as the answer to action seq.
func (d *AndroidDevice) screen(ctx context.Context, seq int, note string) (devicewire.DeviceAnswer, error) {
	data, err := d.capture(ctx, "screencap -p", maxScreen, "the screenshot is")
	if err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	d.width, d.height = PNGSize(data)
	// The note may hold an element's class, which the app chose: an answer over the limit would be refused.
	return devicewire.DeviceAnswer{Seq: seq, OK: true, Text: cutRunes(note, devicewire.MaxText), MediaType: devicewire.PNG,
		ImageB64: base64.StdEncoding.EncodeToString(data), Width: d.width, Height: d.height}, nil
}

// Close removes the emulator and the session's files. It has a time of its own, since the session's may have
// ended; the files go even when docker does not answer, but that is an error: the emulator may still run.
func (d *AndroidDevice) Close() error {
	var stopped error
	if d.launched {
		done, err := dockerFor(context.Background(), d.host.Docker, adbWait, "rm", "-f", d.name)
		if err == nil && done.Code != 0 && !strings.Contains(done.Err, "No such container") {
			err = errors.New("the emulator was not removed: " + lastRunes(done.Tail(), 500))
		}
		stopped = err
	}
	return errors.Join(stopped, os.RemoveAll(d.work))
}
