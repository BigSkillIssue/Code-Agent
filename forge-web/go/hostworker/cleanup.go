package hostworker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
)

// jobLabel is on every container and network that no job outlives, and on nothing else.
const jobLabel = "forge.job"

// CleanUp removes what no job outlives, at the start of `run`: <data>/tmp, checks, drills, android,
// archives and devices entirely, and the half-written files in <data>/outgoing and in the apps' backups.
// Everything else stays; missing folders are no error.
func CleanUp(data string) error {
	var errs []error
	for _, name := range []string{"tmp", "checks", "drills", "android", "archives", "devices"} {
		errs = append(errs, os.RemoveAll(filepath.Join(data, name)))
	}
	if err := fwcrypto.RemoveStaleParts(filepath.Join(data, "outgoing")); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	apps, err := os.ReadDir(filepath.Join(data, "apps"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, app := range apps {
		errs = append(errs, removeDumpParts(filepath.Join(data, "apps", app.Name(), "backups")))
	}
	return errors.Join(errs...)
}

// removeDumpParts removes the dumps in backups that were never finished (see dumpTo); no folder is no error.
func removeDumpParts(backups string) error {
	entries, err := os.ReadDir(backups)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), ".dump-") && strings.HasSuffix(e.Name(), ".part") {
			errs = append(errs, removeIfThere(filepath.Join(backups, e.Name())))
		}
	}
	return errors.Join(errs...)
}

// CleanUp removes what the jobs of a worker that ended suddenly left: CleanUp's files, then their containers,
// then the networks those were on. A part that fails does not keep the others back. Call it before the first job.
func (r *HostRunner) CleanUp(ctx context.Context) error {
	return errors.Join(
		CleanUp(r.Data),
		r.removeListed(ctx, "containers", []string{"ps", "-aq", "--filter", "label=" + jobLabel}, "rm", "-f"),
		r.removeListed(ctx, "networks", []string{"network", "ls", "-q", "--filter", "label=" + jobLabel}, "network", "rm"),
	)
}

// removeListed hands the ids that the docker command list prints to the docker command remove, if there are any.
func (r *HostRunner) removeListed(ctx context.Context, what string, list []string, remove ...string) error {
	listed, err := r.docker(ctx, list...)
	if err != nil {
		return err
	}
	if listed.Code != 0 {
		return errors.New("the " + what + " of cut-off jobs could not be listed: " + lastRunes(listed.Tail(), 300))
	}
	ids := splitFields(listed.Out)
	if len(ids) == 0 {
		return nil
	}
	removed, err := r.docker(ctx, append(remove, ids...)...)
	if err != nil {
		return err
	}
	if removed.Code != 0 {
		return errors.New("the " + what + " of cut-off jobs could not be removed: " + lastRunes(removed.Tail(), 300))
	}
	return nil
}
