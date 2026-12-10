package winworker

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// The files of a job's folder, and the limits on what a job unpacks.
const (
	SourceFile        = "source.tar.gz" // what a build job gets: the packed commit
	AppZip            = "app.zip"       // what a pack job gets: the published app (app/...) and its icon
	UploadZip         = "upload.zip"    // what the worker sends: the published app, or the release
	MaxUnpacked int64 = 4 << 30         // bytes of a commit or a published app, unpacked
	MaxEntries        = 200_000         // entries of a packed commit
	MaxIcon     int64 = 1 << 20         // bytes of the app's icon
	TailChars         = 20_000          // characters of a command's output in a result's log_tail
)

// The app's project, its tests and its icon, as `forge app new --windows` makes them (slash paths).
const (
	appProject   = "windows/App/App.csproj"
	testsProject = "windows/Tests/Tests.csproj"
	appIcon      = "windows/App/App.ico"
)

// SourceError says that the packed commit or the published app cannot be used.
type SourceError struct {
	Message string
}

// Error is the message, ready for a result.
func (e *SourceError) Error() string { return e.Message }

func sourceError(format string, args ...any) error {
	return &SourceError{Message: fmt.Sprintf(format, args...)}
}

// reserved are the names Windows keeps for devices (the superscript digits ¹²³ too), in any case and with
// any extension.
var reserved = func() map[string]bool {
	names := map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true}
	for _, n := range []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "\u00b9", "\u00b2", "\u00b3"} {
		names["COM"+n] = true
		names["LPT"+n] = true
	}
	return names
}()

// badName reports whether a name has what no path on Windows may have: a backslash (a second separator)
// or a colon (a drive or an alternate data stream).
func badName(name string) bool {
	return strings.ContainsAny(name, `\:`)
}

// badPart reports whether one part of a path is no plain name on Windows: "..", a device's name, or a name
// Windows would cut short (ending in a space or a dot).
func badPart(part string) bool {
	device, _, _ := strings.Cut(part, ".")
	return part == ".." || reserved[strings.ToUpper(device)] || strings.HasSuffix(part, " ") ||
		strings.HasSuffix(part, ".")
}

// Unpack unpacks the packed commit at archive into target, within the limits MaxUnpacked and MaxEntries.
func Unpack(archive, target string) error {
	return UnpackLimited(archive, target, MaxUnpacked, MaxEntries)
}

// UnpackLimited unpacks a tar.gz into target: only plain files and folders, each inside target and with a
// name Windows takes as it is (Python's tarfile "data" filter, and more: no link of any kind, no reserved
// name), at most maxBytes of files and maxEntries files and folders. Files get 0644, folders 0755.
func UnpackLimited(archive, target string, maxBytes int64, maxEntries int) error {
	const failed = "the packed commit cannot be unpacked: "
	if err := os.MkdirAll(target, 0o755); err != nil {
		return sourceError(failed+"%v", err)
	}
	file, err := os.Open(archive)
	if err != nil {
		return sourceError(failed+"%v", err)
	}
	defer file.Close()
	unzipped, err := gzip.NewReader(bufio.NewReader(file))
	if err != nil {
		return sourceError(failed+"%v", err)
	}
	if err := unpackTar(tar.NewReader(unzipped), target, maxBytes, maxEntries); err != nil {
		return sourceError(failed+"%v", err)
	}
	return nil
}

// unpackTar writes the archive's entries under target.
func unpackTar(archive *tar.Reader, target string, maxBytes int64, maxEntries int) error {
	var total int64
	entries := 0
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name, err := entryName(header.Name)
		if err != nil {
			return err
		}
		if name == "" || header.Typeflag == tar.TypeXGlobalHeader { // the folder itself, git archive's commit id
			continue
		}
		if entries++; entries > maxEntries {
			return fmt.Errorf("it has more than %d entries", maxEntries)
		}
		if header.Typeflag == tar.TypeReg {
			if total += header.Size; total > maxBytes || header.Size < 0 {
				return fmt.Errorf("it is larger than %d bytes", maxBytes)
			}
		}
		if err := writeTarEntry(header, filepath.Join(target, filepath.FromSlash(name)), archive); err != nil {
			return err
		}
	}
}

// writeTarEntry makes one folder or file of the archive at dest; anything else is refused.
func writeTarEntry(header *tar.Header, dest string, archive io.Reader) error {
	switch header.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(dest, 0o755)
	case tar.TypeReg:
		return writeEntry(dest, archive)
	}
	return fmt.Errorf("%s is a link or a special file, which is refused", firstRunes(header.Name, 200))
}

// entryName is an archive entry's name, cleaned ("" for the archive's own folder), or why it is refused.
func entryName(raw string) (string, error) {
	name := path.Clean(raw)
	if name == "." {
		return "", nil
	}
	refused := fmt.Errorf("%s is outside the folder or no name Windows takes", firstRunes(raw, 200))
	if badName(name) || !filepath.IsLocal(filepath.FromSlash(name)) || strings.HasPrefix(raw, "/") {
		return "", refused
	}
	for _, part := range strings.Split(name, "/") {
		if badPart(part) {
			return "", refused
		}
	}
	return name, nil
}

// writeEntry writes one file of the archive.
func writeEntry(dest string, source io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, source); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// pySpace is what Python's \s matches in a str pattern: Unicode white space, not only ASCII's.
const pySpace = `[\t-\r\x{1C}-\x{1F}\x{85}\p{Z}]`

var packID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,39}$`)

// AssemblyName is the app's assembly name in its project file: the name of its .exe and the name Velopack
// installs it under. It must be letters and digits (a SourceError if not).
func AssemblyName(project string) (string, error) {
	data, err := os.ReadFile(project)
	if err != nil {
		return "", err
	}
	name := ""
	if found := assemblyName.FindStringSubmatch(decodeReplacing(data)); found != nil {
		name = found[1]
	}
	if !packID.MatchString(name) {
		return "", sourceError("windows/App/App.csproj needs an <AssemblyName> of letters and digits")
	}
	return name, nil
}

// assemblyName is Python's <AssemblyName>\s*([^<\s]+)\s*</AssemblyName>, with Python's \s.
var assemblyName = regexp.MustCompile(`<AssemblyName>` + pySpace + `*([^<\t-\r\x{1C}-\x{1F}\x{85}\p{Z}]+)` +
	pySpace + `*</AssemblyName>`)

// Counted sums the passed and failed tests in the TRX files dotnet test wrote directly into results (none
// when there is no such folder); only plain files count, never a link. A TRX file that is no XML is an error.
func Counted(results string) (passed, failed int64, err error) {
	entries, err := os.ReadDir(results)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !trxName(entry.Name()) { // a link could lead to any file of this machine
			continue
		}
		p, f, err := countedIn(filepath.Join(results, entry.Name()))
		if err != nil {
			return 0, 0, fmt.Errorf("%s: %w", entry.Name(), err)
		}
		passed, failed = passed+p, failed+f
	}
	return passed, failed, nil
}

// trxName reports whether a file name is a TRX file's (Python's glob "*.trx", which ignores case on Windows).
func trxName(name string) bool {
	if filepath.Separator == '\\' {
		return len(name) >= 4 && strings.EqualFold(name[len(name)-4:], ".trx")
	}
	return strings.HasSuffix(name, ".trx")
}

// countedIn reads the Counters elements of one TRX file, in any namespace.
func countedIn(file string) (passed, failed int64, err error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	decoder := xml.NewDecoder(bufio.NewReader(f))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return passed, failed, nil
		}
		if err != nil {
			return 0, 0, err
		}
		start, ok := token.(xml.StartElement)
		if !ok || !strings.HasSuffix(start.Name.Local, "Counters") {
			continue
		}
		p, f, err := counters(start.Attr)
		if err != nil {
			return 0, 0, err
		}
		passed, failed = passed+p, failed+f
	}
}

// counters are the passed and failed attributes of a Counters element (0 when missing).
func counters(attrs []xml.Attr) (passed, failed int64, err error) {
	for _, attr := range attrs {
		if attr.Name.Space != "" || attr.Name.Local != "passed" && attr.Name.Local != "failed" {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(attr.Value), 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("counter %s is no number: %q", attr.Name.Local, attr.Value)
		}
		if attr.Name.Local == "passed" {
			passed += n
		} else {
			failed += n
		}
	}
	return passed, failed, nil
}

// SafeParts are the parts of a ZIP entry's path inside "app/", or a SourceError for anything that would
// leave it or that Windows would read as something else. Empty and "." parts drop out, as in Python's
// PurePosixPath.
func SafeParts(name string) ([]string, error) {
	var parts []string
	for _, part := range strings.Split(name, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	bad := !strings.HasPrefix(name, "app/") || badName(name) || len(parts) < 2
	for _, part := range parts {
		bad = bad || badPart(part)
	}
	if bad {
		return nil, sourceError("the published app has a file outside its folder: %s", firstRunes(name, 200))
	}
	return parts[1:], nil
}
