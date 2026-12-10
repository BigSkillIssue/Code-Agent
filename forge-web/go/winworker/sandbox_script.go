package winworker

import (
	_ "embed" // the two PowerShell scripts
	"os"
	"strings"
)

// sandboxScript is the script each build sandbox runs: Python's sandbox.SCRIPT with its doubled braces
// undone and @@NONCE@@ where Python formats in {nonce}.
//
//go:embed scripts/sandbox.ps1
var sandboxScript string

// DeviceScript is the script a device session's sandbox runs: byte for byte Python's device_script.SCRIPT.
// The .ps1 files are text with LF line ends on every checkout (.gitattributes), so the bytes are the same on
// Windows and elsewhere.
//
//go:embed scripts/device.ps1
var DeviceScript string

// SandboxScript is the build sandbox's script for one command, its nonce filled in (Python's
// SCRIPT.format(nonce=nonce)).
func SandboxScript(nonce string) string {
	return strings.ReplaceAll(sandboxScript, "@@NONCE@@", nonce)
}

// writeScript writes a PowerShell script with a UTF-8 BOM: Windows PowerShell 5.1 reads a .ps1 without one
// as the machine's ANSI code page.
func writeScript(path, script string) error {
	return os.WriteFile(path, append(append([]byte{}, utf8BOM...), script...), 0o644)
}
