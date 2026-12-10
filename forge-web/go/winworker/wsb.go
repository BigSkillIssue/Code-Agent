package winworker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// What a sandbox sees: the job's folder at SandboxJob, the tools' folders read only at SandboxTools\<n>.
const (
	SandboxJob      = `C:\job`
	SandboxTools    = `C:\forge-tools`
	DefaultMemoryMB = 8192
)

// sandboxControl is the folder, in the job's folder, of each command's script, request and result.
const sandboxControl = ".sandbox"

// ToolFolders are the folders of dotnet and vpk on this machine (links resolved), dotnet's first and each
// once: the sandbox gets them read only. A tool lookPath does not find is left out.
func ToolFolders(lookPath func(string) (string, error)) []string {
	var folders []string
	for _, tool := range []string{"dotnet", "vpk"} {
		found, err := lookPath(tool)
		if err != nil || found == "" {
			continue
		}
		if real, err := filepath.EvalSymlinks(found); err == nil {
			found = real
		}
		if abs, err := filepath.Abs(found); err == nil {
			found = abs
		}
		folder := filepath.Dir(found)
		if !contains(folders, folder) {
			folders = append(folders, folder)
		}
	}
	return folders
}

func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// Inside is a path in the job's folder as the sandbox sees it (under SandboxJob, with backslashes); any
// other value, a neighbour like <job>x included, stays as it is.
func Inside(value, job string) string {
	if value != job && !strings.HasPrefix(value, job+string(os.PathSeparator)) {
		return value
	}
	rest := strings.TrimLeft(value[len(job):], `\/`)
	if rest == "" {
		return SandboxJob
	}
	return SandboxJob + `\` + strings.ReplaceAll(rest, "/", `\`)
}

// xmlEscape escapes as Python's xml.sax.saxutils.escape: &, < and >, not the quotes.
var xmlEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// WsbConfig is the .wsb of one build command, on one line: the job's folder (read and write) and the tools
// (read only) shared, nothing else of this machine; networking on (NuGet), every redirection off.
func WsbConfig(job string, tools []string, nonce string, memoryMB int) string {
	return wsbConfig(job, tools, SandboxJob+`\`+sandboxControl+`\`+nonce+".ps1", memoryMB)
}

// wsbConfig is a .wsb that shares folder as SandboxJob and the tools, and runs script at logon.
func wsbConfig(folder string, tools []string, script string, memoryMB int) string {
	var mapped strings.Builder
	share := func(host, there string, readOnly bool) {
		fmt.Fprintf(&mapped, "<MappedFolder><HostFolder>%s</HostFolder><SandboxFolder>%s</SandboxFolder>"+
			"<ReadOnly>%t</ReadOnly></MappedFolder>", xmlEscape(host), xmlEscape(there), readOnly)
	}
	share(folder, SandboxJob, false)
	for n, tool := range tools {
		share(tool, fmt.Sprintf(`%s\%d`, SandboxTools, n), true)
	}
	command := "powershell.exe -NoProfile -ExecutionPolicy Bypass -File " + script
	return "<Configuration><Networking>Enable</Networking><vGPU>Disable</vGPU>" +
		"<AudioInput>Disable</AudioInput><VideoInput>Disable</VideoInput>" +
		"<PrinterRedirection>Disable</PrinterRedirection>" +
		"<ClipboardRedirection>Disable</ClipboardRedirection>" +
		fmt.Sprintf("<ProtectedClient>Enable</ProtectedClient><MemoryInMB>%d</MemoryInMB>", memoryMB) +
		"<MappedFolders>" + mapped.String() + "</MappedFolders>" +
		"<LogonCommand><Command>" + xmlEscape(command) + "</Command></LogonCommand></Configuration>"
}

// sandboxRequest is <nonce>.json, what the sandbox's script runs.
type sandboxRequest struct {
	Argv []string          `json:"argv"`
	Cwd  string            `json:"cwd"`
	Env  map[string]string `json:"env"`
	Path []string          `json:"path"`
}

// SandboxRequest is the JSON the sandbox's script reads: the command and its folder as the sandbox sees
// them, the quiet variables, NuGet's packages in the job's folder, and the tools' folders for PATH.
func SandboxRequest(argv []string, cwd, job string, tools []string) []byte {
	env := map[string]string{"NUGET_PACKAGES": SandboxJob + `\.nuget`, "DOTNET_ROOT": SandboxTools + `\0`}
	for name, value := range Quiet {
		env[name] = value
	}
	request := sandboxRequest{Argv: make([]string, 0, len(argv)), Cwd: Inside(cwd, job), Env: env,
		Path: make([]string, 0, len(tools))}
	for _, part := range argv {
		request.Argv = append(request.Argv, Inside(part, job))
	}
	for n := range tools {
		request.Path = append(request.Path, fmt.Sprintf(`%s\%d`, SandboxTools, n))
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(request) // strings, a map of strings and lists of strings always encode
	return bytes.TrimSuffix(out.Bytes(), []byte("\n"))
}

// LinksIn lists what under folder is no plain file or folder: symbolic links, junctions and other reparse
// points, devices and pipes. None is followed. A sandbox must not leave any: one could point at this
// machine's files.
func LinksIn(folder string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == folder {
			return nil
		}
		if kind := entry.Type(); kind&^fs.ModeDir != 0 || kind.IsDir() && reparsePoint(path) {
			found = append(found, path)
			if kind.IsDir() {
				return fs.SkipDir
			}
		}
		return nil
	})
	return found, err
}
