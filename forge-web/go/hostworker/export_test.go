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
func Unpack(archive, target string) error { return unpack(archive, target) }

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
