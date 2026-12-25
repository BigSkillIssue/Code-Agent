package hostworker

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// Backups that leave the host: the app's database (`pg_dump -Fc`) and its files, packed and encrypted here
// (FBK1) before they go to Forge Web. The key is the app's own, made and kept by Forge Web and sealed to this
// host for each job.

// keySecret is the app's backup key (base64) among a job's sealed values.
const keySecret = "BACKUP_KEY"

// The two entries of a backup's archive.
const (
	dumpEntry  = "db.dump"
	filesEntry = "files.tar"
)

// backupKey is the app's backup key from the job's sealed values: 32 bytes of standard base64.
func backupKey(values map[string]string) ([]byte, error) {
	text := values[keySecret]
	key, err := base64.StdEncoding.DecodeString(text)
	// Go's decoder skips line breaks, Python's b64decode(validate=True) refuses them. The decoder's own error
	// is dropped: it says where the value is wrong, and nothing about a key belongs in a result.
	if err != nil || strings.ContainsAny(text, "\r\n") || len(key) != 32 {
		return nil, &HostError{Msg: "the job came without the app's backup key", HintText: "ask Forge Web again"}
	}
	return key, nil
}

// archive leaves the app's encrypted backup in <data>/outgoing/<job id>.fbk for the client to upload.
func (r *HostRunner) archive(ctx context.Context, job host.HostJob, values map[string]string) (host.JobResult, error) {
	state, err := r.State(job.App, job.Environment)
	if err != nil {
		return host.JobResult{}, err
	}
	plan, err := r.savedPlan(job.App, job.Environment, state.Live)
	if err != nil {
		return host.JobResult{}, err
	}
	if plan == nil || len(plan.Services) == 0 {
		return host.JobResult{OK: false, Error: noLiveRelease}, nil
	}
	key, err := backupKey(values)
	if err != nil {
		return host.JobResult{}, err
	}
	work := filepath.Join(r.Data, "archives", job.ID)
	defer r.cleanUpAfter(ctx, job.ID, work, "")
	if err := freshDir(work); err != nil {
		return host.JobResult{}, err
	}
	packed, err := r.packApp(ctx, job, plan.Services[0].Image, work)
	if err != nil {
		return host.JobResult{}, err
	}
	size, err := r.leave(ctx, job.ID+".fbk", func(out io.Writer) error {
		return readFile(ctx, packed, func(in io.Reader) error { return fwcrypto.Encrypt(key, in, out, rand.Reader) })
	})
	if err != nil {
		return host.JobResult{}, err
	}
	made := host.CheckState{Name: "archive", OK: true, Detail: fmt.Sprintf("%d bytes", size)}
	return host.JobResult{OK: true, Release: orZero(state.Live), Checks: []host.CheckState{made}}, nil
}

// packApp packs the app's database and files, still readable, as backup.tar in work; its path.
func (r *HostRunner) packApp(ctx context.Context, job host.HostJob, image, work string) (string, error) {
	name := dbContainer(job.App, job.Environment)
	state, err := r.docker(ctx, "container", "inspect", "-f", "{{.State.Running}}", name)
	if err != nil {
		return "", err
	}
	if state.Code != 0 {
		return "", &HostError{Msg: "the app has no database on this host", HintText: "nothing to back up"}
	}
	if err := waitReady(ctx, r.Docker, name, readyWait); err != nil {
		return "", err
	}
	if err := r.dumpTo(ctx, name, filepath.Join(work, dumpEntry)); err != nil {
		return "", err
	}
	if err := r.packFiles(ctx, job, image, filepath.Join(work, filesEntry)); err != nil {
		return "", err
	}
	packed := filepath.Join(work, "backup.tar")
	return packed, fillPrivate(packed, func(out io.Writer) error { return packTar(ctx, out, work, dumpEntry, filesEntry) })
}

// packFiles writes the app's files volume to target as a tar, an empty one when the app keeps no files. The
// tar program is the app's own image's, so it runs like the app: in gVisor, without a network or rights.
func (r *HostRunner) packFiles(ctx context.Context, job host.HostJob, image, target string) error {
	volume := filesVolume(job.App, job.Environment)
	found, err := r.docker(ctx, "volume", "inspect", volume)
	if err != nil {
		return err
	}
	return fillPrivate(target, func(out io.Writer) error {
		if found.Code != 0 {
			return packTar(ctx, out, "")
		}
		packed, err := r.throwawayOut(ctx, job.ID, dumpWait, out, "run", "--rm", "--runtime=runsc", "--cap-drop", "ALL",
			"--network", "none", "--security-opt", "no-new-privileges", "-v", volume+":/data:ro",
			"--label", "forge.job="+job.ID, image, "tar", "-C", "/data", "-cf", "-", ".")
		if err != nil {
			return err
		}
		if packed.Code != 0 {
			return &HostError{Msg: "the app's files could not be packed: " + lastRunes(packed.Tail(), 300),
				HintText: "see the Docker daemon's log"}
		}
		return nil
	})
}

// packTar writes the files called names in folder to out as a tar, in this order.
func packTar(ctx context.Context, out io.Writer, folder string, names ...string) error {
	tw := tar.NewWriter(out)
	for _, name := range names {
		path := filepath.Join(folder, name)
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: info.Size(), Mode: 0o600, ModTime: info.ModTime().Truncate(time.Second)}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		err = readFile(ctx, path, func(in io.Reader) error {
			_, err := io.Copy(tw, in)
			return err
		})
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

// leave makes <data>/outgoing/<name> (0600) for the client to upload; its size. fill writes a temporary file
// beside it, named like the crypto package's, so CleanUp removes what a crash left. It is renamed only when it
// is complete and the job was not cut off: whatever is in outgoing under a job's name is whole.
func (r *HostRunner) leave(ctx context.Context, name string, fill func(io.Writer) error) (int64, error) {
	dir := filepath.Join(r.Data, "outgoing")
	if err := privateDir(dir); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, "."+name+".*.part") // O_EXCL, 0600
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name()) // a no-op once it is renamed
	err = fill(tmp)
	if err == nil {
		err = tmp.Sync()
	}
	info, statErr := tmp.Stat()
	closeErr := tmp.Close()
	for _, e := range []error{err, statErr, closeErr, ctx.Err()} {
		if e != nil {
			return 0, e
		}
	}
	return info.Size(), os.Rename(tmp.Name(), filepath.Join(dir, name))
}

// fillPrivate makes a new file (0600) at path and lets fill write it. What a failed fill leaves goes with the
// job's work folder.
func fillPrivate(path string, fill func(io.Writer) error) error {
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = fill(out)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

// readFile lets use read the file at path, until ctx ends.
func readFile(ctx context.Context, path string, use func(io.Reader) error) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	return use(jobReader{ctx, in})
}

// jobReader reads until its job's context ends: copying and encrypting gigabytes must not outlive a job that
// was cut off.
type jobReader struct {
	ctx context.Context
	in  io.Reader
}

// Read reads on, or says that the job has ended.
func (j jobReader) Read(p []byte) (int, error) {
	if err := j.ctx.Err(); err != nil {
		return 0, err
	}
	return j.in.Read(p)
}
