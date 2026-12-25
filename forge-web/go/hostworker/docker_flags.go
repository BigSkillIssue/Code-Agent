package hostworker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// infoWait is how long `docker info` may take (Python's timeout=60).
const infoWait = 60 * time.Second

// remapUser is the user Docker's userns-remap "default" maps containers to.
const remapUser = "dockremap"

// startDocker is what to do about a Docker that does not answer.
const startDocker = "start Docker, and add the worker's user to the docker group"

// hardened are the flags every app and build container gets: gVisor, no capabilities, no new privileges,
// an unprivileged user. The apps' code is foreign code.
func hardened(user string) []string {
	return []string{"--runtime=runsc", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", user}
}

// RequireRunsc refuses to go on without gVisor: `docker info` must list the runsc runtime. Docker that does
// not answer or a missing runsc is a *HostError with its hint; a docker program that cannot run is the
// error as it is.
func RequireRunsc(ctx context.Context, d Docker) error {
	found, err := dockerFor(ctx, d, infoWait, "info", "--format", "{{json .Runtimes}}")
	if err != nil {
		return err
	}
	if found.Code != 0 {
		return &HostError{
			Msg:      "Docker does not answer: " + lastRunes(found.Tail(), 300),
			HintText: startDocker,
		}
	}
	out := found.Out
	if out == "" {
		out = "{}"
	}
	var runtimes any
	if json.Unmarshal([]byte(out), &runtimes) != nil {
		runtimes = nil
	}
	if listed, ok := runtimes.(map[string]any); ok {
		if _, ok := listed["runsc"]; ok {
			return nil
		}
	}
	return &HostError{
		Msg:      "gVisor (runsc) is not a Docker runtime on this host",
		HintText: "install gVisor and register it (`sudo runsc install`, then restart Docker); see docs/EINRICHTUNG.md §11",
	}
}

// UsesUserns says whether Docker remaps container users to the host's subordinate ids (userns-remap). A
// docker info that fails says no, as in Python.
func UsesUserns(ctx context.Context, d Docker) (bool, error) {
	found, err := dockerFor(ctx, d, infoWait, "info", "--format", "{{json .SecurityOptions}}")
	if err != nil {
		return false, err
	}
	return found.Code == 0 && strings.Contains(found.Out, "name=userns"), nil
}

// MappedID is the host id a container id becomes under userns-remap: start+id of the first line
// `name:start:count` of subids (/etc/subuid's or /etc/subgid's text) with id < count. Malformed lines are
// skipped; no such line is a *HostError.
func MappedID(containerID int, subids, name string) (int, error) {
	for _, line := range strings.Split(subids, "\n") {
		parts := strings.Split(strings.TrimSpace(line), ":")
		if len(parts) != 3 || parts[0] != name || !digits(parts[1]) || !digits(parts[2]) {
			continue
		}
		start, err1 := strconv.Atoi(parts[1])
		count, err2 := strconv.Atoi(parts[2])
		if err1 == nil && err2 == nil && containerID < count {
			return start + containerID, nil
		}
	}
	return 0, &HostError{
		Msg:      "/etc/subuid or /etc/subgid has no range for " + name,
		HintText: `set "userns-remap": "default" in /etc/docker/daemon.json and restart Docker`,
	}
}

// digits says whether s is one or more ASCII digits (Python's isdigit for what subuid files hold).
func digits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// UserIDs are a host uid and gid.
type UserIDs struct {
	UID, GID int
}

// ContainerOwner is the host uid and gid of the containers' user, when the worker (root) must hand release
// folders to it; nil when the folders are already the worker's own (it is that user). A worker that is not
// root under userns-remap is a *HostError: it could not hand anything over.
func ContainerOwner(ctx context.Context, d Docker, user string, root bool, etc string) (*UserIDs, error) {
	userns, err := UsesUserns(ctx, d)
	if err != nil {
		return nil, err
	}
	if !root {
		if userns {
			return nil, &HostError{
				Msg:      "Docker remaps users (userns-remap), so the worker must run as root",
				HintText: "start it with deploy/host/forge-host-worker.service",
			}
		}
		return nil, nil
	}
	ids, err := parseUser(user)
	if err != nil || !userns {
		return ids, err
	}
	return remapped(*ids, etc)
}

// parseUser reads "uid:gid".
func parseUser(user string) (*UserIDs, error) {
	uidText, gidText, ok := strings.Cut(user, ":")
	uid, err1 := strconv.Atoi(uidText)
	gid, err2 := strconv.Atoi(gidText)
	if !ok || err1 != nil || err2 != nil {
		return nil, fmt.Errorf("the containers' user %q is not uid:gid", user)
	}
	return &UserIDs{UID: uid, GID: gid}, nil
}

// remapped are the ids Docker gives ids under userns-remap, from <etc>/subuid and <etc>/subgid.
func remapped(ids UserIDs, etc string) (*UserIDs, error) {
	subuid, err := os.ReadFile(filepath.Join(etc, "subuid"))
	if err != nil {
		return nil, err
	}
	subgid, err := os.ReadFile(filepath.Join(etc, "subgid"))
	if err != nil {
		return nil, err
	}
	uid, err := MappedID(ids.UID, string(subuid), remapUser)
	if err != nil {
		return nil, err
	}
	gid, err := MappedID(ids.GID, string(subgid), remapUser)
	if err != nil {
		return nil, err
	}
	return &UserIDs{UID: uid, GID: gid}, nil
}

// DefaultUser is the user containers run as: the worker's own uid:gid (it owns the release folders), or
// 1000:1000 for root and where there are no uids (Windows).
func DefaultUser() string {
	uid := os.Getuid()
	if uid <= 0 {
		return "1000:1000"
	}
	return fmt.Sprintf("%d:%d", uid, os.Getgid())
}

// HostPreflight is `run`'s check of the host (cli.py serve): RequireRunsc, then ContainerOwner of the
// runner's user; on success it sets r.Owner. Call it before r runs any job.
func HostPreflight(r *HostRunner, root bool, etc string) Preflight {
	return func(ctx context.Context) error {
		if err := RequireRunsc(ctx, r.Docker); err != nil {
			return err
		}
		owner, err := ContainerOwner(ctx, r.Docker, r.User, root, etc)
		if err != nil {
			return err
		}
		r.Owner = owner
		return nil
	}
}
