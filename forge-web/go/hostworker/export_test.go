package hostworker

// Hands the runner's unexported helpers to the tests in package hostworker_test (API-UW06a.md, Internal).

import (
	"context"
	"time"
)

// DockerFor is dockerFor: one docker command under its own deadline.
func DockerFor(ctx context.Context, d Docker, timeout time.Duration, args ...string) (DockerResult, error) {
	return dockerFor(ctx, d, timeout, args...)
}

// WriteAtomic is writeAtomic.
func WriteAtomic(path string, data []byte) error { return writeAtomic(path, data) }

// WriteEnvFile is writeEnvFile.
func WriteEnvFile(path string, env map[string]string) error { return writeEnvFile(path, env) }

// Unpack is unpack.
func Unpack(archive, target string) error {
	return UnpackCtx(context.Background(), archive, target)
}

// UnpackCtx is unpack with the job's context (round 1). The switch lets the tests compile before unpack takes
// one; without it the context is not used, and the test of a cut-off unpack fails.
func UnpackCtx(ctx context.Context, archive, target string) error {
	switch f := any(unpack).(type) {
	case func(context.Context, string, string) error:
		return f(ctx, archive, target)
	case func(string, string) error:
		return f(archive, target)
	}
	panic("unpack has another signature than API-UW06a.md says")
}

// CleanUpHost is (*HostRunner).CleanUp (round 1): what CleanUp removes, and the containers of cut-off jobs.
// Before the method is there, it is CleanUp alone, and the tests of the containers fail.
func CleanUpHost(ctx context.Context, r *HostRunner) error {
	if c, ok := any(r).(interface{ CleanUp(context.Context) error }); ok {
		return c.CleanUp(ctx)
	}
	return CleanUp(r.Data)
}

// FileDigest is fileDigest.
func FileDigest(path string) (string, error) { return fileDigest(path) }

// HandOver is handOver.
func HandOver(folder string, owner UserIDs) error { return handOver(folder, owner) }

// WaitReady is waitReady.
func WaitReady(ctx context.Context, d Docker, name string, timeout time.Duration) error {
	return waitReady(ctx, d, name, timeout)
}

// ThrowawayDatabase is throwawayDatabase.
func (r *HostRunner) ThrowawayDatabase(ctx context.Context, jobID, name, network, app string, mounts []string) (string, error) {
	return r.throwawayDatabase(ctx, jobID, name, network, app, mounts)
}
