package hostworker

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The restore drill proves that a backup can be read back: it is opened, its database restored into a throwaway
// PostgreSQL and its files counted. Nothing of it stays.

// errNoArchive is a backup that opens but holds no readable tar.
var errNoArchive error = &HostError{Msg: "the backup cannot be read as an archive"}

// restoreDrill opens the backup (the job's source) and restores its database into a throwaway one. Everything
// that can be wrong with the backup itself is found before any container starts.
func (r *HostRunner) restoreDrill(ctx context.Context, job host.HostJob, source string, values map[string]string) (host.JobResult, error) {
	key, err := backupKey(values)
	if err != nil {
		return host.JobResult{}, err
	}
	token, err := randomHex(6)
	if err != nil {
		return host.JobResult{}, err
	}
	network, work := "forge-drill-"+token, filepath.Join(r.Data, "drills", job.ID)
	defer r.cleanUpAfter(ctx, job.ID, work, network)
	if err := freshDir(work); err != nil {
		return host.JobResult{}, err
	}
	plain, dump := filepath.Join(work, "backup.tar"), filepath.Join(work, dumpEntry)
	err = fillPrivate(plain, func(out io.Writer) error {
		return readFile(ctx, source, func(in io.Reader) error { return fwcrypto.Decrypt(key, in, out) })
	})
	if errors.Is(err, fwcrypto.ErrBackup) {
		return host.JobResult{OK: false, Error: err.Error()}, nil
	}
	if err != nil {
		return host.JobResult{}, err
	}
	kept, err := takeDump(ctx, plain, dump)
	if err != nil {
		return host.JobResult{}, err
	}
	return r.restored(ctx, job, network, dump, kept)
}

// takeDump writes the database's dump out of the backup's archive to dump and counts the entries of the app's
// files. Nothing else of the archive is written, so no name or link in it matters. As in Python, the last of
// several entries of the same name counts.
func takeDump(ctx context.Context, plain, dump string) (kept int, err error) {
	info, err := os.Stat(plain)
	if err != nil {
		return 0, err
	}
	found, countErr := false, error(nil)
	err = readFile(ctx, plain, func(in io.Reader) error {
		return eachMember(in, func(hdr *tar.Header, body io.Reader) error {
			switch {
			case hdr.Typeflag != tar.TypeReg:
				return nil
			case hdr.Size > info.Size():
				return errNoArchive // a sparse entry that would unpack to more than the backup could hold
			case hdr.Name == dumpEntry:
				found = true
				return writeDump(dump, body)
			case hdr.Name == filesEntry:
				kept, countErr = countMembers(body, hdr.Size)
			}
			return nil
		})
	})
	switch {
	case err != nil:
		return 0, err
	case !found:
		return 0, &HostError{Msg: "the backup holds no database"}
	}
	return kept, countErr
}

// eachMember calls do for every entry of a plain tar. A tar that does not read is errNoArchive; trouble with
// the disk stays what it is.
func eachMember(in io.Reader, do func(*tar.Header, io.Reader) error) error {
	tr := tar.NewReader(in)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil {
			err = do(hdr, tr)
		}
		var disk *fs.PathError
		var known *HostError
		switch {
		case err == nil:
		case errors.As(err, &disk), errors.As(err, &known):
			return err
		default:
			return errNoArchive
		}
	}
}

// writeDump writes the dump for the throwaway database to read. It is 0644: under userns-remap the container's
// root is another user of the host than the worker; the work folder around it (0700) keeps everybody else out.
func writeDump(path string, body io.Reader) error {
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, body)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Chmod(path, 0o644) // not at the open, where the umask would take bits away
}

// countMembers is how many entries the app's files (a tar of this size) hold, read as a stream.
func countMembers(files io.Reader, size int64) (int, error) {
	if size == 0 {
		return 0, errNoArchive // even an app without files gets a tar, an empty one
	}
	count := 0
	err := eachMember(files, func(hdr *tar.Header, _ io.Reader) error {
		if hdr.Typeflag != tar.TypeXGlobalHeader { // settings for what follows, no entry of its own
			count++
		}
		return nil
	})
	return count, err
}

// restored restores the dump into a throwaway database on a network of its own and counts what came back.
func (r *HostRunner) restored(ctx context.Context, job host.HostJob, network, dump string, kept int) (host.JobResult, error) {
	if err := r.internalNetwork(ctx, job.ID, job.App, network); err != nil {
		return host.JobResult{}, err
	}
	const inside = "/restore/" + dumpEntry
	database := network + "-db"
	if _, err := r.throwawayDatabase(ctx, job.ID, database, network, job.App, []string{dump + ":" + inside + ":ro"}); err != nil {
		return host.JobResult{}, err
	}
	done, err := dockerFor(ctx, r.Docker, dumpWait, "exec", database, "pg_restore", "--no-owner", "-U", "app", "-d", "app", inside)
	if err != nil {
		return host.JobResult{}, err
	}
	if done.Code != 0 {
		return host.JobResult{OK: false, Error: "pg_restore failed", LogTail: done.Tail()}, nil
	}
	counted, err := r.docker(ctx, "exec", database, "psql", "-U", "app", "-d", "app", "-tAc",
		"select count(*) from information_schema.tables where table_schema = 'public'")
	if err != nil {
		return host.JobResult{}, err
	}
	tables := strings.TrimSpace(counted.Out)
	if tables == "" {
		tables = "0"
	}
	check := host.CheckState{Name: "restore", OK: counted.Code == 0, Detail: fmt.Sprintf("%s tables, %d entries of files", tables, kept)}
	return host.JobResult{OK: check.OK, Checks: []host.CheckState{check}, LogTail: done.Tail()}, nil
}
