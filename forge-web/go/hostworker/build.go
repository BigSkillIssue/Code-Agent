package hostworker

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The limits of a packed source: what Forge Web packs is far below them, and anything above is refused
// before a byte is written.
const (
	maxSourceBytes   = 2 << 30
	maxSourceEntries = 100_000
	maxSourcePath    = 4096
)

// buildWait is how long one service's build may take (Python's BUILD_TIMEOUT_S).
const buildWait = 1800 * time.Second

// buildNetwork is the only network builds may use: the firewall lets it reach package registries only.
const (
	buildNetwork = "forge-build"
	buildSubnet  = "10.89.0.0/24"
)

// SourceError says the packed source cannot be unpacked safely; Run reports "the source was refused: <Reason>".
type SourceError struct {
	Reason string
}

// Error is the reason.
func (e *SourceError) Error() string { return e.Reason }

// refused is a *SourceError.
func refused(reason string) error { return &SourceError{Reason: reason} }

// unpack unpacks a release's .tar.gz into target. Every entry is checked before anything is written:
// links, devices and paths that leave target are refused, as are sources over the size, entry and path
// limits. Files get Python's filter="data" modes; owners are ignored. Errors are *SourceError.
func unpack(archive, target string) error {
	if err := scanSource(archive); err != nil {
		return err
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	return eachEntry(archive, func(hdr *tar.Header, body io.Reader) error {
		return extract(root, hdr, body)
	})
}

// eachEntry calls do for every entry of the .tar.gz at archive, in order, with the entry's data.
func eachEntry(archive string, do func(*tar.Header, io.Reader) error) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return refused("the source is no readable .tar.gz")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return refused("the source is no readable .tar.gz")
		}
		if err := do(hdr, tr); err != nil {
			return err
		}
	}
}

// scanSource checks every entry's header against the limits and the rules, before anything is unpacked.
func scanSource(archive string) error {
	entries, size := 0, int64(0)
	return eachEntry(archive, func(hdr *tar.Header, _ io.Reader) error {
		if hdr.Typeflag == tar.TypeXGlobalHeader {
			return nil // pax settings for what follows (git archive writes one), no entry of its own
		}
		entries++
		size += max(hdr.Size, 0)
		switch {
		case entries > maxSourceEntries:
			return refused("the source has more than 100000 entries")
		case len(hdr.Name) > maxSourcePath:
			return refused("the source has a path longer than 4096 characters")
		case hdr.Size < 0 || size > maxSourceBytes:
			return refused("the source is larger than 2 GB")
		}
		return checkEntry(hdr)
	})
}

// checkEntry refuses an entry that is no plain file or folder, or whose path leaves the release's folder.
func checkEntry(hdr *tar.Header) error {
	switch hdr.Typeflag {
	case tar.TypeReg, tar.TypeDir:
	case tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
		return refused(hdr.Name + ": links and devices are not unpacked")
	default:
		return refused(hdr.Name + ": only files and folders are unpacked")
	}
	name := hdr.Name
	if strings.HasPrefix(name, "/") || strings.Contains(name, `\`) || slices.Contains(strings.Split(name, "/"), "..") {
		return refused(name + ": leaves the release's folder")
	}
	return nil
}

// extract writes one checked entry under root.
func extract(root *os.Root, hdr *tar.Header, body io.Reader) error {
	name := path.Clean(hdr.Name)
	if name == "." || hdr.Typeflag == tar.TypeXGlobalHeader {
		return nil
	}
	if hdr.Typeflag == tar.TypeDir {
		return root.MkdirAll(name, 0o755)
	}
	if hdr.Typeflag != tar.TypeReg {
		return refused(hdr.Name + ": only files and folders are unpacked") // scanSource saw the same
	}
	if dir := path.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	// The header was checked; the bytes are counted too, in case the archive holds more than it says.
	written, err := io.Copy(out, io.LimitReader(body, maxSourceBytes+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	switch {
	case err != nil:
		return err
	case written > maxSourceBytes:
		return refused("the source is larger than 2 GB")
	}
	return root.Chmod(name, dataMode(hdr.Mode))
}

// dataMode is Python's tarfile filter="data" mode of a file: no setuid, setgid, sticky or write bits for
// others, no execute bits when the owner has none, and always owner read and write.
func dataMode(mode int64) fs.FileMode {
	m := fs.FileMode(mode) & 0o755
	if m&0o100 == 0 {
		m &^= 0o111
	}
	return m | 0o600
}

// fileDigest is the lower-case hex SHA-256 of a file (which source a build was made from).
func fileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// handOver gives a release folder and everything below it to the host user the containers run as, so
// builds can write it (under userns-remap that user is a subordinate id, not the worker's). Links are
// changed themselves, never followed. Windows has no owners to change.
func handOver(folder string, owner UserIDs) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return filepath.WalkDir(folder, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, owner.UID, owner.GID)
	})
}

// buildArgs is `docker run` for one service's build: no secrets, no app network, nothing kept, and the
// job's label so a cancelled job can remove it.
func buildArgs(plan *host.DeployPlan, service host.ServicePlan, releaseDir, user, jobID string) []string {
	args := []string{"run", "--rm"}
	args = append(args, hardened(user)...)
	args = append(args, "--read-only", "--tmpfs", "/tmp:rw,exec,size=1024m", "--network", plan.BuildImageNetwork,
		"--memory", "2048m", "--cpus", "2", "--pids-limit", "1024",
		"-v", filepath.Join(releaseDir, service.Root)+":/app", "-w", "/app", "-e", "HOME=/tmp",
		"--label", "forge.app="+plan.App, "--label", "forge.role=build", "--label", "forge.job="+jobID,
		service.Image)
	return append(args, service.Build...)
}

// buildRelease builds every service that has a build; the first one that fails, with what it printed
// (nil: all built).
func (r *HostRunner) buildRelease(ctx context.Context, jobID string, plan *host.DeployPlan, releaseDir string) (*host.ServicePlan, DockerResult, error) {
	for i := range plan.Services {
		service := plan.Services[i]
		if len(service.Build) == 0 {
			continue
		}
		if !plainFolder(releaseDir, service.Root) {
			return nil, DockerResult{}, unmountable(service.Name)
		}
		result, err := r.throwaway(ctx, jobID, buildWait, buildArgs(plan, service, releaseDir, r.User, jobID)...)
		if err != nil {
			return nil, DockerResult{}, err
		}
		if result.Code != 0 {
			return &service, result, nil
		}
	}
	return nil, DockerResult{}, nil
}

// ensureBuildNetwork makes the network builds run on, in the subnet the firewall knows. It is host-wide,
// so two builds at once wait for each other here instead of both trying to make it.
func (r *HostRunner) ensureBuildNetwork(ctx context.Context) error {
	unlock, err := acquire(ctx, r.gate(buildNetworkGate))
	if err != nil {
		return err
	}
	defer unlock()
	found, err := r.docker(ctx, "network", "inspect", buildNetwork)
	if err != nil || found.Code == 0 {
		return err
	}
	made, err := r.docker(ctx, "network", "create", "--driver", "bridge", "--subnet", buildSubnet, buildNetwork)
	if err != nil {
		return err
	}
	if made.Code != 0 {
		return &HostError{Msg: "the build network could not be made: " + lastRunes(made.Tail(), 300),
			HintText: "see the Docker daemon's log"}
	}
	return nil
}

// mountable says whether a folder can stand in `-v <src>:<dst>:ro`: Docker reads ":" and "," as more than
// a path, and control characters have no business in one.
func mountable(folder string) bool {
	return !strings.ContainsFunc(folder, func(c rune) bool { return c == ':' || c == ',' || c < 0x20 || c == 0x7f })
}

// unmountable is the refusal of a service whose root or output cannot be bind-mounted safely.
func unmountable(service string) error {
	return &HostError{Msg: "the service " + service + " has a root or output Docker cannot mount"}
}

// plainFolder says whether the folders of rel below base are real folders or not there yet; a link or a
// file on the way is refused. Docker resolves a bind mount's source on the host, and a build that may
// write base (a service whose root is ".") could put a link to / where another service's root or output
// will be mounted. Nothing writes base between this check and the mount: builds run one after another.
func plainFolder(base string, rel ...string) bool {
	path := base
	for _, part := range strings.Split(filepath.ToSlash(filepath.Join(rel...)), "/") {
		if part == "" || part == "." {
			continue
		}
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return true // docker makes it; nothing can be behind it
		}
		if err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}
