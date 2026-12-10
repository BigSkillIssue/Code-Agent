package hostworker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// A blob's owner and id become folder and file names, so they are checked here as well as by the wire
// type: without both checks there is no path.
var (
	blobOwner = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	blobID    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	blobPart  = regexp.MustCompile(`^[0-9a-f]{32}\.part$`)
)

// BlobStore is a storage node's blobs: sealed files Forge Web hands over (a project's snapshots), kept at
// <Root>/<owner>/<id> and fetched and sent back only over the node's own outbound connection. The node never
// opens them. At least KeepFree of the disk stays free, and with MaxBytes the blobs take at most that much.
type BlobStore struct {
	Root     string   // <data>/blobs; a blob is <Root>/<owner>/<id> (0600, folders 0700)
	KeepFree float64  // share of the disk that stays free
	MaxBytes int64    // 0: no quota beyond KeepFree
	Disk     DiskFunc // nil: DiskUsage
}

// NewBlobStore is a store under root that keeps a tenth of the disk free and has no quota.
func NewBlobStore(root string) *BlobStore {
	return &BlobStore{Root: root, KeepFree: 0.10}
}

// Used is the bytes of all files below Root (0 when Root is missing). A file a put renames or removes
// while the walk runs is skipped, so a busy store still counts what it keeps.
func (b *BlobStore) Used() (int64, error) {
	if _, err := os.Stat(b.Root); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	var used int64
	err := filepath.WalkDir(b.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path != b.Root && errors.Is(err, fs.ErrNotExist) {
				return nil // gone during the walk
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		used += info.Size()
		return nil
	})
	return used, err
}

// Room is the bytes one more blob may take: free - total*KeepFree, at most MaxBytes-Used with a quota,
// never below 0.
func (b *BlobStore) Room() (int64, error) {
	disk := b.Disk
	if disk == nil {
		disk = DiskUsage
	}
	free, total, err := disk(existing(b.Root))
	if err != nil {
		return 0, err
	}
	room := int64(float64(free) - float64(total)*b.KeepFree)
	if b.MaxBytes > 0 {
		used, err := b.Used()
		if err != nil {
			return 0, err
		}
		room = min(room, b.MaxBytes-used)
	}
	return max(room, 0), nil
}

// existing is path, or its nearest parent that exists (the disk it will be on).
func existing(path string) string {
	for {
		if _, err := os.Stat(path); err == nil {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
		path = parent
	}
}

// Path is where a blob is kept; an error unless owner matches ^[a-z0-9][a-z0-9-]{0,63}$ and id ^[0-9a-f]{32}$.
func (b *BlobStore) Path(ref host.BlobRef) (string, error) {
	if !blobOwner.MatchString(ref.Owner) || !blobID.MatchString(ref.ID) {
		return "", errors.New("the blob's owner or id is not a plain name")
	}
	return filepath.Join(b.Root, ref.Owner, ref.ID), nil
}

// Run runs a blob job; a job without a blob is JobResult{ok:false, error:"the job names no blob"}.
func (b *BlobStore) Run(ctx context.Context, api *API, job host.HostJob) (host.JobResult, error) {
	if job.Blob == nil {
		return host.JobResult{OK: false, Error: "the job names no blob"}, nil
	}
	switch job.Kind {
	case host.BlobPut:
		return b.Put(ctx, api, *job.Blob)
	case host.BlobGet:
		return b.Get(ctx, api, *job.Blob)
	case host.BlobDelete:
		return b.Delete(*job.Blob)
	}
	return host.JobResult{}, fmt.Errorf("a %s job is no blob job", job.Kind)
}

// Put fetches a blob from Forge Web (GET /api/host/blob/{id}) and keeps it, if it fits and arrives whole.
// A blob kept already with the same SHA-256 is ok without a download: the answer to an earlier try may
// have been lost. An HTTP refusal is an error; a blob that is not as announced is a failed result.
func (b *BlobStore) Put(ctx context.Context, api *API, ref host.BlobRef) (host.JobResult, error) {
	path, err := b.Path(ref)
	if err != nil {
		return host.JobResult{}, err
	}
	if err := ref.Validate(); err != nil {
		return host.JobResult{}, fmt.Errorf("the blob is not valid: %w", err)
	}
	kept, err := keptAlready(ctx, path, ref)
	if err != nil || kept {
		return host.JobResult{OK: kept}, err
	}
	room, err := b.Room()
	if err != nil {
		return host.JobResult{}, err
	}
	// A copy that is not the blob is replaced, so its bytes are room for the blob.
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		room += info.Size()
	}
	if ref.Size > room {
		return host.JobResult{OK: false, Error: "no room for the blob on this node",
			Hint: "free disk space or give the node a larger quota"}, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return host.JobResult{}, err
	}
	partial := filepath.Join(filepath.Dir(path), ref.ID+".part")
	defer os.Remove(partial)
	problem, err := fetchBlob(ctx, api, ref, partial)
	if err != nil || problem != "" {
		return host.JobResult{OK: false, Error: problem}, err
	}
	if err := os.Rename(partial, path); err != nil {
		return host.JobResult{}, err
	}
	return host.JobResult{OK: true}, nil
}

// fetchBlob downloads a blob into target (0600) and checks size and SHA-256 while it arrives; the problem
// is why it is not the blob ("" when it is).
func fetchBlob(ctx context.Context, api *API, ref host.BlobRef, target string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, transferWait)
	defer cancel()
	resp, err := api.call(ctx, http.MethodGet, "/api/host/blob/"+ref.ID, nil, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	out, err := createPrivate(target)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	// One byte more than announced is enough to know the blob is larger, without reading all of it.
	size, err := io.Copy(io.MultiWriter(out, hasher), io.LimitReader(resp.Body, ref.Size+1))
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	switch {
	case err != nil:
		return "", err
	case size > ref.Size:
		return "the blob is larger than announced", nil
	case size != ref.Size || hexSum(hasher) != ref.SHA256:
		return "the blob arrived changed or cut off", nil
	}
	return "", nil
}

// Get sends a kept blob back to Forge Web (PUT /api/host/blob/{id}, streamed).
func (b *BlobStore) Get(ctx context.Context, api *API, ref host.BlobRef) (host.JobResult, error) {
	path, err := b.Path(ref)
	if err != nil {
		return host.JobResult{}, err
	}
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return host.JobResult{OK: false, Error: "the blob is not on this node"}, nil
	}
	if err != nil {
		return host.JobResult{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return host.JobResult{}, err
	}
	if !info.Mode().IsRegular() {
		return host.JobResult{OK: false, Error: "the blob is not on this node"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, transferWait)
	defer cancel()
	req, err := api.request(ctx, http.MethodPut, "/api/host/blob/"+ref.ID, file, "application/octet-stream")
	if err != nil {
		return host.JobResult{}, err
	}
	req.ContentLength = info.Size()
	resp, err := api.send(req)
	if err != nil {
		return host.JobResult{}, err
	}
	defer drain(resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return host.JobResult{OK: false, Error: fmt.Sprintf("Forge Web refused the blob (%d)", resp.StatusCode)}, nil
	}
	return host.JobResult{OK: true}, nil
}

// Delete removes a kept blob; one that is not there is no failure.
func (b *BlobStore) Delete(ref host.BlobRef) (host.JobResult, error) {
	path, err := b.Path(ref)
	if err != nil {
		return host.JobResult{}, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return host.JobResult{}, err
	}
	return host.JobResult{OK: true}, nil
}

// RemoveBlobParts removes <root>/*/<32 hex>.part, the leftovers of a put that was cut short (run calls it at
// its start); nothing else is touched. A missing root is no error.
func RemoveBlobParts(root string) error {
	owners, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, owner := range owners {
		if !owner.IsDir() {
			continue
		}
		dir := filepath.Join(root, owner.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !blobPart.MatchString(e.Name()) {
				continue
			}
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// keptAlready says whether the blob is kept already (the answer to an earlier try may have been lost). The
// size is compared first, so a copy of another size is never hashed; hashing stops when ctx ends.
func keptAlready(ctx context.Context, path string, ref host.BlobRef) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != ref.Size {
		return false, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return false, nil
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, ctxReader{ctx, file}); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil // an unreadable copy is replaced
	}
	return hexSum(hasher) == ref.SHA256, nil
}

// ctxReader is a reader that stops when its context ends, so hashing gigabytes heeds a job's time limit.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func hexSum(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// createPrivate opens a file for writing that only its owner may read: 0600, also set when it was there
// already or the umask is unusual, before anything is in it.
func createPrivate(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	// os.Chmod rather than File.Chmod: it also works on Windows, where the tests run too.
	if err := os.Chmod(path, 0o600); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
