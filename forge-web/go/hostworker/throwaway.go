package hostworker

import (
	"context"
	"io"
	"os"
	"time"
)

// cleanUpWait is how long removing a job's throwaway containers may take.
const cleanUpWait = 30 * time.Second

// afterJob is a context for what must still be done when the job's own has ended: it keeps ctx's values, but only
// limit ends it. Make it right before the work, since its time runs from then on.
func afterJob(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), limit)
}

// removeThrowaways removes a job's containers: neither killing the docker client nor its failure stops what it
// started. labels narrow it to the containers that carry them too.
func (r *HostRunner) removeThrowaways(ctx context.Context, jobID string, labels ...string) {
	removeLabelled(ctx, r.Docker, jobID, labels...)
}

// removeLabelled is removeThrowaways on any docker; the device sessions use it, too.
func removeLabelled(ctx context.Context, d Docker, jobID string, labels ...string) {
	fresh, cancel := afterJob(ctx, cleanUpWait)
	defer cancel()
	list := []string{"ps", "-aq", "--filter", "label=forge.job=" + jobID}
	for _, label := range labels {
		list = append(list, "--filter", "label="+label)
	}
	listed, err := dockerFor(fresh, d, dockerWait, list...)
	if err != nil || listed.Code != 0 {
		return // the clean-up at the next start finds them
	}
	if ids := splitFields(listed.Out); len(ids) > 0 {
		_, _ = dockerFor(fresh, d, dockerWait, append([]string{"rm", "-f"}, ids...)...)
	}
}

// throwaway runs one of the job's throwaway containers. Whenever that fails, the job's containers are removed:
// one that outlived its time still runs, and one that could not start (exit 125) may be left without --rm's care.
func (r *HostRunner) throwaway(ctx context.Context, jobID string, timeout time.Duration, args ...string) (DockerResult, error) {
	result, err := dockerFor(ctx, r.Docker, timeout, args...)
	if err != nil || result.Code != 0 {
		r.removeThrowaways(ctx, jobID)
	}
	return result, err
}

// throwawayOut is throwaway with stdout going to w.
func (r *HostRunner) throwawayOut(ctx context.Context, jobID string, timeout time.Duration, w io.Writer, args ...string) (DockerResult, error) {
	result, err := dockerOutFor(ctx, r.Docker, timeout, w, args...)
	if err != nil || result.Code != 0 {
		r.removeThrowaways(ctx, jobID)
	}
	return result, err
}

// freshDir makes a job's work folder, empty and only the worker's (0700).
func freshDir(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return privateDir(path)
}

// unpackWork unpacks a job's source into a fresh work folder and hands it to the containers' user.
func (r *HostRunner) unpackWork(ctx context.Context, source, work string) error {
	if err := freshDir(work); err != nil {
		return err
	}
	return r.unpackFor(ctx, source, work)
}

// unpackFor unpacks a source into folder and hands it to the containers' user.
func (r *HostRunner) unpackFor(ctx context.Context, source, folder string) error {
	if err := unpack(ctx, source, folder); err != nil {
		return err
	}
	if r.Owner != nil {
		return handOver(folder, *r.Owner)
	}
	return nil
}

// cleanUpAfter removes what a throwaway job made, however it ended, on a context of its own. The order counts:
// a cut-off job's containers may still run and write the work folder, and Docker keeps a network ("": none) that
// a container, its database <network>-db included, is on. What cannot be removed does not change the job's
// answer; CleanUp empties the work folders at the next start.
func (r *HostRunner) cleanUpAfter(ctx context.Context, jobID, work, network string) {
	if ctx.Err() != nil {
		r.removeThrowaways(ctx, jobID)
	}
	if network != "" {
		fresh, cancel := afterJob(ctx, cleanUpWait)
		defer cancel()
		_, _ = r.docker(fresh, "rm", "-f", network+"-db")
		_, _ = r.docker(fresh, "network", "rm", network)
	}
	_ = os.RemoveAll(work)
}
