package hostworker_test

// A storage node's blobs (forge_hostworker/blobs.py).
//
// Ported from tests/test_snapshots.py: test_a_run_is_kept_on_a_storage_node_and_restored_as_a_branch, the
// node's part (the blob is fetched, kept at <blobs>/<owner>/<id> with mode 0600 and sent back) ->
// TestAPutBlobIsKeptPrivatelyAndSentBack and roles_test.go (TestNotStorageAndBlobJobsOfAStorageNode); the
// snapshot, retention and restore parts are the server's. test_only_owners_and_editors_see_and_restore_snapshots
// (403-419) checks the server's 409 for a blob not handed over: the stand-in answers so, and
// TestAPutTheServerRefusesIsAnError covers the worker's side. Python has no unit test of blobs.py of its own;
// the other tests follow the port note, section 4 (idempotence, size and hash, quota, .part, paths).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// blobStore is a store under a fresh folder with plenty of room, and a stand-in that hands it blobs.
func blobStore(t *testing.T) (*hostworker.BlobStore, *standIn) {
	t.Helper()
	store := hostworker.NewBlobStore(filepath.Join(t.TempDir(), "blobs"))
	store.Disk = fixedDisk(1e12, 2e12)
	return store, newStandIn(t, newKey(t))
}

// handed makes the stand-in hand over this blob and returns its reference.
func handed(s *standIn, id, owner string, data []byte) host.BlobRef {
	s.set(func(s *standIn) { s.blobs[id] = data })
	return host.BlobRef{ID: id, Owner: owner, Size: int64(len(data)), SHA256: sha256Hex(data)}
}

// assertMode checks a file's permission bits (POSIX only: Windows has none to check).
func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Errorf("stat %s: %v", path, err)
		return
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode of %s = %o, want %o", path, got, want)
	}
}

// assertGone checks that nothing is at path.
func assertGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is there (err %v), want nothing", path, err)
	}
}

func TestNewBlobStoreKeepsATenthFree(t *testing.T) {
	store := hostworker.NewBlobStore("/x/blobs")
	if store.Root != "/x/blobs" || store.KeepFree != 0.10 || store.MaxBytes != 0 {
		t.Errorf("NewBlobStore = %+v, want root, keep_free 0.10, no quota", store)
	}
}

func TestAPutBlobIsKeptPrivatelyAndSentBack(t *testing.T) {
	store, s := blobStore(t)
	data := []byte("sealed snapshot bytes")
	ref := handed(s, jobC, "p-1", data)
	res, err := store.Put(context.Background(), s.api(), ref)
	if err != nil || !res.OK {
		t.Fatalf("Put = %+v, %v; want ok", res, err)
	}
	path := filepath.Join(store.Root, "p-1", jobC)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("kept %q, %v; want the blob", got, err)
	}
	assertMode(t, path, 0o600)
	assertMode(t, filepath.Dir(path), 0o700)
	assertGone(t, filepath.Join(store.Root, "p-1", jobC+".part"))
	if got, err := store.Path(ref); err != nil || got != path {
		t.Errorf("Path = %q, %v; want %q", got, err, path)
	}
	s.set(func(s *standIn) { s.wanted[jobC] = true })
	res, err = store.Get(context.Background(), s.api(), ref)
	if err != nil || !res.OK {
		t.Fatalf("Get = %+v, %v; want ok", res, err)
	}
	puts := s.seen(http.MethodPut, "/api/host/blob/"+jobC)
	if len(puts) != 1 || !bytes.Equal(puts[0].Body, data) {
		t.Fatalf("PUTs = %d, want one with the blob", len(puts))
	}
	if ct := puts[0].Header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want application/octet-stream", ct)
	}
	if puts[0].Header.Get("Authorization") != "Bearer "+testToken {
		t.Errorf("the PUT has no host token")
	}
}

// TestAKeptBlobIsNotFetchedAgain: the answer to an earlier try may have been lost; the same blob is ok.
func TestAKeptBlobIsNotFetchedAgain(t *testing.T) {
	store, s := blobStore(t)
	data := []byte("kept already")
	ref := handed(s, jobC, "p-1", data)
	if res, err := store.Put(context.Background(), s.api(), ref); err != nil || !res.OK {
		t.Fatalf("first Put = %+v, %v", res, err)
	}
	if res, err := store.Put(context.Background(), s.api(), ref); err != nil || !res.OK {
		t.Fatalf("second Put = %+v, %v", res, err)
	}
	if n := len(s.seen(http.MethodGet, "/api/host/blob/"+jobC)); n != 1 {
		t.Errorf("%d downloads, want 1", n)
	}
	path := filepath.Join(store.Root, "p-1", jobC)
	if err := os.WriteFile(path, []byte("changed on disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := store.Put(context.Background(), s.api(), ref); err != nil || !res.OK {
		t.Fatalf("Put over a changed copy = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, data) {
		t.Errorf("kept %q after a changed copy, want the blob again", got)
	}
}

func TestABlobThatIsNotAsAnnouncedIsNotKept(t *testing.T) {
	data := []byte("0123456789")
	cases := []struct {
		name, want string
		sent       []byte
	}{
		{"larger", "the blob is larger than announced", append(append([]byte{}, data...), "more"...)},
		{"cut off", "the blob arrived changed or cut off", data[:6]},
		{"changed", "the blob arrived changed or cut off", []byte("0123456780")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, s := blobStore(t)
			ref := handed(s, jobC, "p-1", tc.sent)
			ref.Size, ref.SHA256 = int64(len(data)), sha256Hex(data)
			res, err := store.Put(context.Background(), s.api(), ref)
			if err != nil || res.OK || res.Error != tc.want {
				t.Errorf("Put = %+v, %v; want %q", res, err, tc.want)
			}
			assertGone(t, filepath.Join(store.Root, "p-1", jobC))
			assertGone(t, filepath.Join(store.Root, "p-1", jobC+".part"))
		})
	}
}

func TestAPutTheServerRefusesIsAnError(t *testing.T) {
	store, s := blobStore(t)
	ref := host.BlobRef{ID: jobC, Owner: "p-1", Size: 3, SHA256: sha256Hex([]byte("abc"))} // not handed: 409
	if res, err := store.Put(context.Background(), s.api(), ref); err == nil {
		t.Errorf("Put = %+v, nil; want an error for the 409", res)
	}
	assertGone(t, filepath.Join(store.Root, "p-1", jobC))
	assertGone(t, filepath.Join(store.Root, "p-1", jobC+".part"))
}

func TestNoRoomNoBlob(t *testing.T) {
	data := []byte("0123456789")
	t.Run("disk", func(t *testing.T) {
		store, s := blobStore(t)
		store.KeepFree = 0.10
		store.Disk = fixedDisk(109, 1000) // 109 free, 100 stay free: room for 9 bytes
		ref := handed(s, jobC, "p-1", data)
		res, err := store.Put(context.Background(), s.api(), ref)
		if err != nil || res.OK || res.Error != "no room for the blob on this node" ||
			res.Hint != "free disk space or give the node a larger quota" {
			t.Errorf("Put = %+v, %v; want no room with its hint", res, err)
		}
		if n := len(s.seen(http.MethodGet, "/api/host/blob/"+jobC)); n != 0 {
			t.Errorf("%d downloads without room, want none", n)
		}
	})
	t.Run("quota", func(t *testing.T) {
		store, s := blobStore(t)
		owner := filepath.Join(store.Root, "p-2")
		if err := os.MkdirAll(owner, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(owner, jobB), make([]byte, 15), 0o600); err != nil {
			t.Fatal(err)
		}
		store.MaxBytes = 24 // 15 used: room for 9
		ref := handed(s, jobC, "p-1", data)
		if res, err := store.Put(context.Background(), s.api(), ref); err != nil || res.OK ||
			res.Error != "no room for the blob on this node" {
			t.Errorf("Put over the quota = %+v, %v; want no room", res, err)
		}
		store.MaxBytes = 25
		if res, err := store.Put(context.Background(), s.api(), ref); err != nil || !res.OK {
			t.Errorf("Put that just fits = %+v, %v; want ok", res, err)
		}
	})
}

func TestUsedAndRoom(t *testing.T) {
	store, _ := blobStore(t)
	if used, err := store.Used(); err != nil || used != 0 {
		t.Errorf("Used without a folder = %d, %v; want 0", used, err)
	}
	for owner, size := range map[string]int{"p-1": 100, "p-2": 50} {
		dir := filepath.Join(store.Root, owner)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, jobA), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if used, err := store.Used(); err != nil || used != 150 {
		t.Errorf("Used = %d, %v; want 150", used, err)
	}
	cases := []struct {
		free, total uint64
		keep        float64
		quota, want int64
	}{
		{1000, 2000, 0.10, 0, 800},
		{1000, 2000, 0, 0, 1000},
		{1000, 2000, 0.10, 400, 250},  // the quota less what the blobs take
		{1000, 2000, 0.10, 100, 0},    // over the quota already: never below 0
		{100, 2000, 0.10, 0, 0},       // the disk is fuller than keep_free allows
		{1000, 2000, 0.10, 5000, 800}, // the disk is the tighter limit
	}
	for _, tc := range cases {
		store.Disk, store.KeepFree, store.MaxBytes = fixedDisk(tc.free, tc.total), tc.keep, tc.quota
		if room, err := store.Room(); err != nil || room != tc.want {
			t.Errorf("Room(free %d, total %d, keep %v, quota %d) = %d, %v; want %d",
				tc.free, tc.total, tc.keep, tc.quota, room, err, tc.want)
		}
	}
}

func TestGetAndDelete(t *testing.T) {
	store, s := blobStore(t)
	data := []byte("to send back")
	ref := host.BlobRef{ID: jobC, Owner: "p-1", Size: int64(len(data)), SHA256: sha256Hex(data)}
	res, err := store.Get(context.Background(), s.api(), ref)
	if err != nil || res.OK || res.Error != "the blob is not on this node" {
		t.Errorf("Get of a missing blob = %+v, %v; want the blob is not on this node", res, err)
	}
	path := filepath.Join(store.Root, "p-1", jobC)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = store.Get(context.Background(), s.api(), ref) // not asked for: 409
	if err != nil || res.OK || res.Error != "Forge Web refused the blob (409)" {
		t.Errorf("Get the server refuses = %+v, %v; want Forge Web refused the blob (409)", res, err)
	}
	for range 2 { // a missing blob is no failure
		if res, err := store.Delete(ref); err != nil || !res.OK {
			t.Errorf("Delete = %+v, %v; want ok", res, err)
		}
		assertGone(t, path)
	}
}

func TestRunDispatchesBlobJobs(t *testing.T) {
	store, s := blobStore(t)
	data := []byte("by job")
	ref := handed(s, jobC, "p-1", data)
	job := func(kind host.JobKind, blob *host.BlobRef) host.HostJob {
		return host.HostJob{ID: jobA, Kind: kind, App: host.BlobApp, Environment: host.Production, Blob: blob, TimeoutS: 30}
	}
	if res, err := store.Run(context.Background(), s.api(), job(host.BlobPut, nil)); err != nil || res.OK ||
		res.Error != "the job names no blob" {
		t.Errorf("Run without a blob = %+v, %v; want the job names no blob", res, err)
	}
	if res, err := store.Run(context.Background(), s.api(), job(host.BlobPut, &ref)); err != nil || !res.OK {
		t.Fatalf("Run blob_put = %+v, %v", res, err)
	}
	s.set(func(s *standIn) { s.wanted[jobC] = true })
	if res, err := store.Run(context.Background(), s.api(), job(host.BlobGet, &ref)); err != nil || !res.OK {
		t.Errorf("Run blob_get = %+v, %v", res, err)
	}
	if res, err := store.Run(context.Background(), s.api(), job(host.BlobDelete, &ref)); err != nil || !res.OK {
		t.Errorf("Run blob_delete = %+v, %v", res, err)
	}
	assertGone(t, filepath.Join(store.Root, "p-1", jobC))
}

// TestABlobPathNeverLeavesTheStore: owner and id become folder names, so the store checks them itself.
func TestABlobPathNeverLeavesTheStore(t *testing.T) {
	store, s := blobStore(t)
	sum := sha256Hex([]byte("x"))
	bad := []host.BlobRef{
		{ID: jobC, Owner: "../evil", Size: 1, SHA256: sum},
		{ID: jobC, Owner: "..", Size: 1, SHA256: sum},
		{ID: jobC, Owner: "P-1", Size: 1, SHA256: sum},
		{ID: jobC, Owner: "", Size: 1, SHA256: sum},
		{ID: jobC, Owner: "-p", Size: 1, SHA256: sum},
		{ID: jobC, Owner: "p/1", Size: 1, SHA256: sum},
		{ID: jobC, Owner: "p-1\n", Size: 1, SHA256: sum},
		{ID: "../../etc/passwd", Owner: "p-1", Size: 1, SHA256: sum},
		{ID: strings.ToUpper(jobC), Owner: "p-1", Size: 1, SHA256: sum},
		{ID: jobC[:31], Owner: "p-1", Size: 1, SHA256: sum},
		{ID: jobC + "\n", Owner: "p-1", Size: 1, SHA256: sum},
	}
	for _, ref := range bad {
		if path, err := store.Path(ref); err == nil {
			t.Errorf("Path(%q, %q) = %q, want an error", ref.Owner, ref.ID, path)
		}
		s.set(func(s *standIn) { s.blobs[ref.ID] = []byte("x"); s.wanted[ref.ID] = true })
		for _, kind := range []host.JobKind{host.BlobPut, host.BlobGet, host.BlobDelete} {
			job := host.HostJob{ID: jobA, Kind: kind, App: host.BlobApp, Environment: host.Production, Blob: &ref, TimeoutS: 30}
			if res, err := store.Run(context.Background(), s.api(), job); err == nil && res.OK {
				t.Errorf("Run %s of owner %q id %q = ok, want a refusal", kind, ref.Owner, ref.ID)
			}
		}
	}
	if n := len(s.all()); n != 0 {
		t.Errorf("%d requests for bad blob names, want none", n)
	}
	entries, _ := os.ReadDir(filepath.Dir(store.Root))
	for _, e := range entries {
		if e.Name() != "blobs" {
			t.Errorf("%s was made next to the store", e.Name())
		}
	}
}

func TestRemoveBlobPartsLeavesTheBlobs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "blobs")
	if err := hostworker.RemoveBlobParts(root); err != nil {
		t.Errorf("RemoveBlobParts of a missing folder = %v, want nil", err)
	}
	dir := filepath.Join(root, "p-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]bool{ // name -> stays
		jobA + ".part": false,
		jobB + ".part": false,
		jobC:           true,
		"notes.part":   true,
		jobA + ".tmp":  true,
	}
	for name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	top := filepath.Join(root, jobC+".part") // not in an owner's folder
	if err := os.WriteFile(top, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := hostworker.RemoveBlobParts(root); err != nil {
		t.Fatalf("RemoveBlobParts = %v", err)
	}
	for name, stays := range files {
		_, err := os.Stat(filepath.Join(dir, name))
		if stays != (err == nil) {
			t.Errorf("%s: there = %v, want %v", name, err == nil, stays)
		}
	}
	if _, err := os.Stat(top); err != nil {
		t.Errorf("%s outside an owner's folder was removed", top)
	}
}

// TestUsedSkipsFilesThatVanishDuringTheWalk (review decision 1): a put renames or removes its .part while
// Used walks the store; that file is skipped, the rest still counts. Only a missing root is 0. There is no
// hook into the walk, so a goroutine churns .part files while Used runs many times.
func TestUsedSkipsFilesThatVanishDuringTheWalk(t *testing.T) {
	store, _ := blobStore(t)
	owner := filepath.Join(store.Root, "p-1")
	if err := os.MkdirAll(owner, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(owner, jobC), make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	churned := make(chan struct{})
	go func() {
		defer close(churned)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			part := filepath.Join(owner, fmt.Sprintf("%032x.part", i%64))
			_ = os.WriteFile(part, []byte("x"), 0o600)
			_ = os.Remove(part)
		}
	}()
	defer func() { close(stop); <-churned }()
	deadline := time.Now().Add(2 * time.Second)
	for n := 0; n < 3000 && time.Now().Before(deadline); n++ {
		used, err := store.Used()
		if err != nil || used < 1000 {
			t.Fatalf("Used = %d, %v during a put; want at least the kept 1000 bytes and no error", used, err)
		}
	}
}

// TestABadCopyMakesRoomForItsReplacement (review decision 5): an existing copy that is not the blob is
// replaced, and its bytes count as free room: quota 1000 B, a bad copy of 600 B, a blob of 600 B fits.
func TestABadCopyMakesRoomForItsReplacement(t *testing.T) {
	store, s := blobStore(t)
	data := bytes.Repeat([]byte("b"), 600)
	ref := handed(s, jobC, "p-1", data)
	path := filepath.Join(store.Root, "p-1", jobC)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 600), 0o600); err != nil {
		t.Fatal(err)
	}
	store.MaxBytes = 1000
	res, err := store.Put(context.Background(), s.api(), ref)
	if err != nil || !res.OK {
		t.Fatalf("Put over a bad copy = %+v, %v; want ok (the copy's 600 B are room for the blob)", res, err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, data) {
		t.Errorf("kept %q..., want the blob", got[:min(len(got), 8)])
	}
	short := filepath.Join(store.Root, "p-1", jobB) // a cut-off copy of another blob: other size, same rule
	if err := os.WriteFile(short, make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	other := []byte(strings.Repeat("o", 350))
	ref2 := handed(s, jobB, "p-1", other)
	// used: 600 (jobC) + 100 (bad jobB) = 700; room 300 + the bad copy's 100 = 400 >= 350
	if res, err := store.Put(context.Background(), s.api(), ref2); err != nil || !res.OK {
		t.Errorf("Put over a short bad copy = %+v, %v; want ok", res, err)
	}
}
