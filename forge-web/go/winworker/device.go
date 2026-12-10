package winworker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

// MaxScreen is the most bytes of one screenshot an answer carries.
const MaxScreen int64 = 6 << 20

// The device's control folder and its waits.
const (
	deviceControl        = ".device"
	defaultAnswerTimeout = 60 * time.Second
	defaultDevicePoll    = 200 * time.Millisecond
	stopGrace            = time.Second // for the script to see "stop" before the sandbox is closed
)

// DeviceProblem says the device could not do what was asked; Hint says what may help.
type DeviceProblem struct {
	Message, Hint string
}

// Error is the message.
func (p *DeviceProblem) Error() string { return p.Message }

func deviceProblem(message string) error { return &DeviceProblem{Message: message} }

// DeviceConfig is the .wsb of a device session, on one line: the session's folder (read and write) and
// the tools (read only) shared, a desktop for the app, nothing else of this machine.
func DeviceConfig(folder string, tools []string, memoryMB int) string {
	return wsbConfig(folder, tools, SandboxJob+`\`+deviceControl+`\device.ps1`, memoryMB)
}

// PlainFile reads a file the sandbox left, at most limit+1 bytes, if it is a plain file and neither it nor
// its folder is a link or a junction (false otherwise, also when it is missing).
func PlainFile(path string, limit int64) ([]byte, bool) {
	for _, part := range []string{filepath.Dir(path), path} {
		info, err := os.Lstat(part)
		if err == nil && (info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || reparsePoint(part)) {
			return nil, false
		}
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return nil, false
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	opened, err := file.Stat()
	// the same file as looked at: nothing swapped a link in between
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, false
	}
	return data, true
}

// WindowsDevice is one device session in a Windows Sandbox on this machine: the product's Windows app,
// published and started in the sandbox and driven by DeviceScript there. It holds the machine's one sandbox
// for the whole session, so builds wait meanwhile. Make one with NewWindowsDevice.
type WindowsDevice struct {
	AnswerTimeout time.Duration // how long one action may take
	Poll          time.Duration // the pause between looks for an answer
	sandbox       *SandboxRunner
	offer         devicewire.DeviceOffer
	folder        string
	launched      *launch
	holding       bool
}

// NewWindowsDevice is the session offer on the machine's sandbox, in <sandbox.Work>/devices/<id>.
func NewWindowsDevice(sandbox *SandboxRunner, offer devicewire.DeviceOffer) *WindowsDevice {
	return &WindowsDevice{AnswerTimeout: defaultAnswerTimeout, Poll: defaultDevicePoll, sandbox: sandbox,
		offer: offer, folder: filepath.Join(sandbox.Work, "devices", offer.ID)}
}

// Folder is the session's folder, which the sandbox shares.
func (d *WindowsDevice) Folder() string { return d.folder }

// Control is the folder of the script, its requests and its answers.
func (d *WindowsDevice) Control() string { return filepath.Join(d.folder, deviceControl) }

// Start unpacks the app, opens the sandbox and waits for the app's first screen (answer 0).
func (d *WindowsDevice) Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error) {
	wsb, err := d.prepare(source)
	if err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	if err := d.sandbox.Acquire(ctx); err != nil { // the machine's one sandbox, for the whole session
		return devicewire.DeviceAnswer{}, err
	}
	d.holding = true
	d.launched, err = startLauncher(d.sandbox.Launcher, wsb)
	if err != nil {
		return devicewire.DeviceAnswer{}, deviceProblem("Windows Sandbox cannot be started here: " + err.Error())
	}
	first, err := d.answer(ctx, 0, seconds(d.offer.StartTimeoutS))
	if err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	if !first.OK {
		message := first.Error
		if message == "" {
			message = "the app did not start"
		}
		return devicewire.DeviceAnswer{}, &DeviceProblem{Message: message, Hint: lastRunes(first.Text, 2000)}
	}
	return first, nil
}

// prepare unpacks the commit and writes the session's request, script and .wsb; the .wsb's path.
func (d *WindowsDevice) prepare(source string) (string, error) {
	if err := os.RemoveAll(d.folder); err != nil {
		return "", err
	}
	if err := Unpack(source, filepath.Join(d.folder, "src")); err != nil {
		return "", deviceProblem("the source was refused: " + err.Error())
	}
	project := filepath.Join(d.folder, "src", filepath.FromSlash(appProject))
	if !isFile(project) {
		return "", deviceProblem("the product has no Windows app (windows/App)")
	}
	control := d.Control()
	if err := os.MkdirAll(control, 0o755); err != nil {
		return "", err
	}
	name, err := AssemblyName(project)
	if err != nil {
		return "", err
	}
	request, _ := json.Marshal(map[string]string{"project": strings.ReplaceAll(appProject, "/", `\`),
		"exe": name + ".exe"})
	if err := os.WriteFile(filepath.Join(control, "device.json"), request, 0o644); err != nil {
		return "", err
	}
	if err := writeScript(filepath.Join(control, "device.ps1"), DeviceScript); err != nil {
		return "", err
	}
	wsb := filepath.Join(control, "device.wsb")
	config := DeviceConfig(d.folder, d.sandbox.Tools, d.sandbox.MemoryMB)
	return wsb, os.WriteFile(wsb, []byte(config), 0o644)
}

// Act hands one action to the script in the sandbox (req-<seq>.json, written whole: first as .tmp); its
// answer and the screen afterwards.
func (d *WindowsDevice) Act(ctx context.Context, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error) {
	if err := d.controlLinked(); err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	request, err := actionJSON(action)
	if err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	base := filepath.Join(d.Control(), "req-"+strconv.Itoa(action.Seq))
	if err := os.WriteFile(base+".tmp", request, 0o644); err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	if err := os.Rename(base+".tmp", base+".json"); err != nil {
		return devicewire.DeviceAnswer{}, err
	}
	return d.answer(ctx, action.Seq, d.AnswerTimeout)
}

// controlLinked is a DeviceProblem when the control folder became a link or a junction: the sandbox can
// change it, and a write through it would land outside the session's folder.
func (d *WindowsDevice) controlLinked() error {
	control := d.Control()
	info, err := os.Lstat(control)
	if err == nil && (info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !info.IsDir() || reparsePoint(control)) {
		return deviceProblem("the sandbox made the session's control folder a link, which is refused")
	}
	return nil
}

// actionJSON is the action without its unset fields (Python's exclude_none).
func actionJSON(action devicewire.DeviceAction) ([]byte, error) {
	full, err := json.Marshal(action)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(full, &fields); err != nil {
		return nil, err
	}
	for name, value := range fields {
		if string(value) == "null" {
			delete(fields, name)
		}
	}
	return json.Marshal(fields)
}

// answer waits for the script's answer to seq. Anything at res-<seq>.json ends the wait, a link (even a
// dangling one) too: it is refused when read.
func (d *WindowsDevice) answer(ctx context.Context, seq int, wait time.Duration) (devicewire.DeviceAnswer, error) {
	path := filepath.Join(d.Control(), fmt.Sprintf("res-%d.json", seq))
	deadline := time.Now().Add(wait)
	for {
		if _, err := os.Lstat(path); err == nil {
			return d.readAnswer(seq)
		}
		if d.launched != nil && d.launched.failed() {
			return devicewire.DeviceAnswer{}, deviceProblem("Windows Sandbox stopped (is the Windows Sandbox feature on?)")
		}
		if time.Now().After(deadline) {
			return devicewire.DeviceAnswer{}, deviceProblem("the app in the sandbox did not answer in time")
		}
		if err := sleep(ctx, d.Poll); err != nil {
			return devicewire.DeviceAnswer{}, err
		}
	}
}

// readAnswer reads the script's answer to seq and its screenshot, holds them within the wire's limits, and
// deletes both files.
func (d *WindowsDevice) readAnswer(seq int) (devicewire.DeviceAnswer, error) {
	control := d.Control()
	res := filepath.Join(control, fmt.Sprintf("res-%d.json", seq))
	screen := filepath.Join(control, fmt.Sprintf("screen-%d.png", seq))
	raw, ok := PlainFile(res, 2*devicewire.MaxText)
	if !ok {
		return devicewire.DeviceAnswer{}, deviceProblem("the sandbox left something other than an answer")
	}
	decoder := json.NewDecoder(strings.NewReader(decodeReplacing(withoutBOM(raw))))
	decoder.UseNumber()
	var found map[string]any
	var extra any
	if err := decoder.Decode(&found); err != nil || found == nil || decoder.Decode(&extra) != io.EOF {
		return devicewire.DeviceAnswer{}, deviceProblem("the sandbox's answer is not JSON")
	}
	image, _ := PlainFile(screen, MaxScreen)
	os.Remove(res)
	os.Remove(screen)
	answer := devicewire.DeviceAnswer{Seq: seq, OK: truthy(found["ok"]), MediaType: devicewire.PNG,
		Text:  firstRunes(pyText(found["text"]), devicewire.MaxText),
		Error: firstRunes(pyText(found["error"]), 2000),
		Width: pixels(found["width"]), Height: pixels(found["height"])}
	if int64(len(image)) <= MaxScreen {
		answer.ImageB64 = base64.StdEncoding.EncodeToString(image)
	}
	return answer, nil
}

// truthy is Python's bool() of a JSON value.
func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case json.Number:
		f, err := v.Float64()
		return err != nil || f != 0
	case float64:
		return v != 0
	case string:
		return v != ""
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

// pyText is Python's str(value or ""): text as it is; another value that is not empty, as JSON.
func pyText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if !truthy(value) {
		return ""
	}
	if b, ok := value.(bool); ok {
		return map[bool]string{true: "True", false: "False"}[b]
	}
	data, _ := json.Marshal(value)
	return string(bytes.TrimSpace(data))
}

// pixels is a screen size from the answer, held within 0..20000; anything but a whole number is 0
// (Python's isinstance(value, int), which takes true as 1).
func pixels(value any) int {
	switch v := value.(type) {
	case bool:
		if v {
			return 1
		}
	case json.Number:
		text := v.String()
		if strings.ContainsAny(text, ".eE") {
			return 0
		}
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil { // too long for int64: its sign says which end it is held at
			if strings.HasPrefix(text, "-") {
				return 0
			}
			return 20_000
		}
		return int(min(max(n, 0), 20_000))
	}
	return 0
}

// Close asks the script to stop, closes the sandbox, gives the machine's sandbox back and deletes the
// session's files.
func (d *WindowsDevice) Close() error {
	if d.controlLinked() == nil {
		_ = os.WriteFile(filepath.Join(d.Control(), "stop"), nil, 0o644)
	}
	if d.launched != nil {
		time.Sleep(stopGrace)
		d.sandbox.Stop()
		d.launched.reap()
		d.launched = nil
	}
	if d.holding {
		d.sandbox.Release()
		d.holding = false
	}
	err := os.RemoveAll(d.folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// seconds is a wire's float seconds as a duration.
func seconds(s float64) time.Duration {
	return time.Duration(s * float64(time.Second))
}
