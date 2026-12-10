package winworker_test

// The two Windows Sandbox stand-ins, as in test_winworker_sandbox.py (SANDBOX) and test_windows_device.py
// (STANDIN): each reads the .wsb the worker wrote and plays the PowerShell script's side of the protocol
// through the shared folder. Environment: SANDBOX_RECORD (a JSON line per launch), SANDBOX_PID (the
// sandbox's pid, for the stop command), SANDBOX_MODE (never, fail, hang, linger, link), SANDBOX_EXIT (the text
// written as the exit code), SANDBOX_AFTER_STOP (a job folder whose .out and .exit the stop
// command rewrites); DEVICE_RECORD (each request's raw JSON, a line each).

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var bom = []byte{0xEF, 0xBB, 0xBF}

// png is the stand-in's screenshot.
var png = []byte("\x89PNG\r\n\x1a\nscreen")

// wsbFile is a .wsb, read as the real Windows Sandbox would.
type wsbFile struct {
	XMLName              xml.Name `xml:"Configuration"`
	Networking           string   `xml:"Networking"`
	VGPU                 string   `xml:"vGPU"`
	AudioInput           string   `xml:"AudioInput"`
	VideoInput           string   `xml:"VideoInput"`
	PrinterRedirection   string   `xml:"PrinterRedirection"`
	ClipboardRedirection string   `xml:"ClipboardRedirection"`
	ProtectedClient      string   `xml:"ProtectedClient"`
	MemoryInMB           int      `xml:"MemoryInMB"`
	Folders              []struct {
		Host     string `xml:"HostFolder"`
		There    string `xml:"SandboxFolder"`
		ReadOnly string `xml:"ReadOnly"`
	} `xml:"MappedFolders>MappedFolder"`
	Command string `xml:"LogonCommand>Command"`
}

// sandboxRequest is <nonce>.json.
type sandboxRequest struct {
	Argv []string          `json:"argv"`
	Cwd  string            `json:"cwd"`
	Env  map[string]string `json:"env"`
	Path []string          `json:"path"`
}

// sandboxSeen is what the stand-in notes per launch.
type sandboxSeen struct {
	Wsb     string          `json:"wsb"`
	Env     []string        `json:"env"` // names only
	Request json.RawMessage `json:"request"`
	Ps1     string          `json:"ps1"` // without its BOM
	Ps1BOM  bool            `json:"ps1_bom"`
}

func sandboxStandIn(wsbPath string) int {
	raw, err := os.ReadFile(wsbPath)
	if err != nil {
		return 90
	}
	var wsb wsbFile
	if err := xml.Unmarshal(raw, &wsb); err != nil {
		return 91
	}
	mapped := map[string]string{}
	for _, f := range wsb.Folders {
		mapped[f.There] = f.Host
	}
	job := mapped[`C:\job`]
	nonce := strings.TrimSuffix(wsb.Command[strings.LastIndex(wsb.Command, `\`)+1:], ".ps1")
	control := filepath.Join(job, ".sandbox")
	request, _ := os.ReadFile(filepath.Join(control, nonce+".json"))
	ps1, _ := os.ReadFile(filepath.Join(control, nonce+".ps1"))
	var names []string
	for _, kv := range os.Environ() {
		names = append(names, strings.SplitN(kv, "=", 2)[0])
	}
	sort.Strings(names)
	line, _ := json.Marshal(sandboxSeen{Wsb: string(raw), Env: names, Request: request,
		Ps1: string(bytes.TrimPrefix(ps1, bom)), Ps1BOM: bytes.HasPrefix(ps1, bom)})
	appendLine(os.Getenv("SANDBOX_RECORD"), string(line))
	mode := os.Getenv("SANDBOX_MODE")
	switch mode {
	case "never":
		return 0
	case "fail":
		return 1
	}
	os.WriteFile(filepath.Join(control, nonce+".started"), nil, 0o644)
	os.WriteFile(os.Getenv("SANDBOX_PID"), []byte(strconv.Itoa(os.Getpid())), 0o644)
	if mode == "hang" {
		time.Sleep(600 * time.Second)
		return 0
	}
	if mode == "linger" { // the command's result is there, but the sandbox is still up until stopped
		os.WriteFile(filepath.Join(control, nonce+".out"), []byte("before the stop"), 0o644)
		os.WriteFile(filepath.Join(control, nonce+".exit"), []byte("0"), 0o644)
		time.Sleep(600 * time.Second)
		return 0
	}
	var req sandboxRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return 92
	}
	host := func(value string) string {
		for there, here := range mapped {
			if value == there || strings.HasPrefix(value, there+`\`) {
				return here + filepath.FromSlash(strings.ReplaceAll(value[len(there):], `\`, "/"))
			}
		}
		return value
	}
	code, output := 9009, "not found: "+req.Argv[0]
	for _, tools := range req.Path { // the tool must be in a folder the sandbox was given
		if exists(filepath.Join(host(tools), req.Argv[0])) {
			code = 0
		}
	}
	if code == 0 {
		if mode == "link" {
			os.MkdirAll(filepath.Join(job, "publish"), 0o755)
			os.Symlink(os.TempDir(), filepath.Join(job, "publish", "secrets"))
		}
		argv := []string{req.Argv[0]}
		for _, a := range req.Argv[1:] {
			argv = append(argv, host(a))
		}
		if info, err := os.Stat(host(req.Cwd)); err != nil || !info.IsDir() {
			code, output = 3, "no such folder: "+req.Cwd
		} else {
			code, output = playTool(argv, knobs{})
		}
	}
	// PowerShell 5.1's Out-File -Encoding utf8 writes a BOM; Set-Content ends the line
	os.WriteFile(filepath.Join(control, nonce+".out"), append(append([]byte{}, bom...), output+"\r\n"...), 0o644)
	exit := strconv.Itoa(code) + "\r\n"
	if text, ok := os.LookupEnv("SANDBOX_EXIT"); ok {
		exit = text
	}
	os.WriteFile(filepath.Join(control, nonce+".exit"), []byte(exit), 0o644)
	return 0
}

var hostFolder = regexp.MustCompile(`<HostFolder>(.*?)</HostFolder>`)

func deviceStandIn(wsbPath string) int {
	raw, err := os.ReadFile(wsbPath)
	if err != nil {
		return 90
	}
	found := hostFolder.FindStringSubmatch(string(raw))
	if found == nil {
		return 91
	}
	folder := found[1]
	control := filepath.Join(folder, ".device")
	var job struct{ Project, Exe string }
	data, _ := os.ReadFile(filepath.Join(control, "device.json"))
	if err := json.Unmarshal(data, &job); err != nil {
		return 92
	}
	modeRaw, _ := os.ReadFile(filepath.Join(folder, "src", "mode"))
	mode := strings.TrimSpace(string(modeRaw))
	answer := func(seq int, fields map[string]any, screen []byte) {
		os.WriteFile(filepath.Join(control, fmt.Sprintf("screen-%d.png", seq)), screen, 0o644)
		fields["seq"] = seq
		body, _ := json.Marshal(fields)
		tmp := filepath.Join(control, fmt.Sprintf("res-%d.tmp", seq))
		os.WriteFile(tmp, append(append([]byte{}, bom...), body...), 0o644)
		os.Rename(tmp, filepath.Join(control, fmt.Sprintf("res-%d.json", seq)))
	}
	switch mode {
	case "broken":
		answer(0, map[string]any{"ok": false, "error": "the Windows app did not build",
			"text": "App.cs(3): error CS1002"}, png)
		return 0
	case "crash":
		return 1
	}
	answer(0, map[string]any{"ok": true, "text": job.Exe + " runs", "width": 1280, "height": 800}, png)
	deadline := time.Now().Add(120 * time.Second)
	for !exists(filepath.Join(control, "stop")) && time.Now().Before(deadline) {
		requests, _ := filepath.Glob(filepath.Join(control, "req-*.json"))
		sort.Strings(requests)
		for _, path := range requests {
			body, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			os.Remove(path)
			if record := os.Getenv("DEVICE_RECORD"); record != "" {
				appendLine(record, string(body))
			}
			var action map[string]any
			json.Unmarshal(body, &action)
			seq := int(action["seq"].(float64))
			res := filepath.Join(control, fmt.Sprintf("res-%d.json", seq))
			switch mode {
			case "link": // dangles, as on macOS
				os.Symlink(filepath.Join(folder, "nowhere"), res)
				continue
			case "mute":
				continue
			case "garbage":
				os.WriteFile(res, []byte("not json"), 0o644)
				continue
			case "odd":
				answer(seq, map[string]any{"ok": true, "text": strings.Repeat("t", 60_000),
					"error": strings.Repeat("e", 3_000), "width": 30_000, "height": -3},
					bytes.Repeat([]byte{1}, 6<<20+1))
				continue
			}
			target, _ := action["target"].(string)
			text := fmt.Sprintf("did %s %s", action["kind"], target)
			if action["kind"] == "read" {
				text = "Button 'Sign in' (40,60,120,32)"
			}
			answer(seq, map[string]any{"ok": true, "text": text, "width": 1280, "height": 800}, png)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return 0
}

// pngB64 is the stand-in's screenshot as an answer carries it.
var pngB64 = base64.StdEncoding.EncodeToString(png)
