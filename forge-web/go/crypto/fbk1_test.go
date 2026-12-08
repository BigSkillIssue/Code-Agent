package crypto

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/iotest"
)

// rejectTexts is what the Python reader says for each reject vector (recorded with
// forge_hostworker.wire.decrypt_chunks at chunk size 16). A header shorter than 12 bytes that starts with
// the magic is "cut off" in Python, not "not a Forge backup".
var rejectTexts = map[string]string{
	"empty file":                           backupNotFBK1,
	"header of 11 bytes":                   backupCut,
	"magic and half a nonce prefix":        backupCut,
	"header only, no chunk at all":         backupCut,
	"a chunk shorter than the 16-byte tag": backupChanged,
	"wrong magic":                          backupNotFBK1,
	"cut off after the first chunk":        backupCut,
	"last chunk missing a byte":            backupChanged,
	"chunks swapped":                       backupChanged,
	"data after the last chunk":            backupChanged,
	"another key":                          backupChanged,
}

func TestFBK1SmallVectorsEncrypt(t *testing.T) {
	v := loadFBK1(t)
	key := unhex(t, v.KeyHex)
	for _, c := range v.Small {
		plain, prefix := unhex(t, c.PlaintextHex), unhex(t, c.NoncePrefixHex)
		sources := map[string]io.Reader{
			"whole":              bytes.NewReader(plain),
			"one byte at a time": iotest.OneByteReader(bytes.NewReader(plain)),
		}
		for name, src := range sources {
			var out bytes.Buffer
			r := exactReader(prefix)
			if err := encryptChunks(key, src, &out, r, c.ChunkSize); err != nil {
				t.Fatalf("%s (%s): encryptChunks: %v", c.Name, name, err)
			}
			if got := hex.EncodeToString(out.Bytes()); got != c.FileHex {
				t.Errorf("%s (%s): file %s, want %s", c.Name, name, got, c.FileHex)
			}
			assertConsumed(t, r)
		}
	}
}

// TestFBK1VectorsOpenWithTheBackupReader ports test_fbk1_vectors_open_with_the_backup_reader.
func TestFBK1VectorsOpenWithTheBackupReader(t *testing.T) {
	v := loadFBK1(t)
	key := unhex(t, v.KeyHex)
	for _, c := range v.Small {
		file := unhex(t, c.FileHex)
		if !bytes.HasPrefix(file, []byte(Magic)) {
			t.Errorf("%s: vector file does not start with %s", c.Name, Magic)
		}
		for _, src := range []io.Reader{
			bytes.NewReader(file),
			iotest.OneByteReader(bytes.NewReader(file)),
			iotest.DataErrReader(bytes.NewReader(file)),
		} {
			var out bytes.Buffer
			err := decryptChunks(key, src, &out, c.ChunkSize)
			if err != nil {
				t.Fatalf("%s: decryptChunks: %v", c.Name, err)
			}
			if got := hex.EncodeToString(out.Bytes()); got != c.PlaintextHex {
				t.Errorf("%s: plaintext %s, want %s", c.Name, got, c.PlaintextHex)
			}
		}
	}
	for _, c := range v.Reject {
		if c.Error != "BackupError" {
			t.Errorf("%s: vector error %q, want BackupError", c.Why, c.Error)
		}
		text, ok := rejectTexts[c.Why]
		if !ok {
			t.Errorf("reject vector %q has no recorded Python text", c.Why)
			continue
		}
		file, key := unhex(t, c.FileHex), unhex(t, c.KeyHex)
		for _, oneByte := range []bool{false, true} {
			noPanic(t, c.Why, func() {
				var src io.Reader = bytes.NewReader(file)
				if oneByte {
					src = iotest.OneByteReader(src)
				}
				err := decryptChunks(key, src, &bytes.Buffer{}, c.ChunkSize)
				wantBackupError(t, c.Why, err, text)
				assertNoSecret(t, err, key)
			})
		}
	}
}

// TestFBK1NothingAfterTheLastChunk: a whole chunk after the last one is refused as such; bytes that merge
// into a short last chunk break its tag instead (both as the Python reader says).
func TestFBK1NothingAfterTheLastChunk(t *testing.T) {
	v := loadFBK1(t)
	key := unhex(t, v.KeyHex)
	for _, c := range v.Small {
		text := backupChanged
		if c.Name == "exactly one chunk" {
			text = backupMore
		}
		for _, extra := range []int{1, 5, 16, 32} {
			file := append(unhex(t, c.FileHex), make([]byte, extra)...)
			noPanic(t, c.Name, func() {
				err := decryptChunks(key, bytes.NewReader(file), &bytes.Buffer{}, c.ChunkSize)
				wantBackupError(t, c.Name+" + extra bytes", err, text)
			})
		}
	}
}

// TestFBK1PublicAPIMatchesTheSingleChunkVectors: a plaintext that fits one 16-byte chunk is one chunk at
// the production size too, so Encrypt and Decrypt reproduce those vectors byte for byte.
func TestFBK1PublicAPIMatchesTheSingleChunkVectors(t *testing.T) {
	v := loadFBK1(t)
	key := unhex(t, v.KeyHex)
	tested := 0
	for _, c := range v.Small {
		plain := unhex(t, c.PlaintextHex)
		if len(plain) > c.ChunkSize {
			continue
		}
		tested++
		var file, back bytes.Buffer
		r := exactReader(unhex(t, c.NoncePrefixHex))
		if err := Encrypt(key, bytes.NewReader(plain), &file, r); err != nil {
			t.Fatalf("%s: Encrypt: %v", c.Name, err)
		}
		if got := hex.EncodeToString(file.Bytes()); got != c.FileHex {
			t.Errorf("%s: Encrypt = %s, want %s", c.Name, got, c.FileHex)
		}
		assertConsumed(t, r)
		if err := Decrypt(key, bytes.NewReader(unhex(t, c.FileHex)), &back); err != nil {
			t.Fatalf("%s: Decrypt: %v", c.Name, err)
		}
		if !bytes.Equal(back.Bytes(), plain) {
			t.Errorf("%s: Decrypt = %x, want %x", c.Name, back.Bytes(), plain)
		}
	}
	if tested != 3 {
		t.Errorf("%d single-chunk vectors, want 3", tested)
	}
}

// TestFBK1LargeVectorMatchesItsDigests ports test_fbk1_large_vector_matches_its_digests.
func TestFBK1LargeVectorMatchesItsDigests(t *testing.T) {
	v := loadFBK1(t)
	key, large := unhex(t, v.KeyHex), v.Large
	plain := pattern(large.PlaintextSize)
	if sha(plain) != large.PlaintextSHA256 {
		t.Fatalf("pattern(%d) has SHA-256 %s, want %s", large.PlaintextSize, sha(plain), large.PlaintextSHA256)
	}
	var file bytes.Buffer
	r := exactReader(unhex(t, large.NoncePrefixHex))
	if err := Encrypt(key, bytes.NewReader(plain), &file, r); err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	assertConsumed(t, r)
	if file.Len() != large.FileSize || sha(file.Bytes()) != large.FileSHA256 {
		t.Errorf("file (%d bytes, %s), want (%d, %s)", file.Len(), sha(file.Bytes()), large.FileSize, large.FileSHA256)
	}
	var back bytes.Buffer
	if err := Decrypt(key, bytes.NewReader(file.Bytes()), &back); err != nil || sha(back.Bytes()) != large.PlaintextSHA256 {
		t.Errorf("Decrypt = (%d bytes, %v), want the pattern back", back.Len(), err)
	}
	dir := t.TempDir()
	sealed, out := filepath.Join(dir, "large.fbk"), filepath.Join(dir, "plain")
	if err := os.WriteFile(sealed, file.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := DecryptFile(key, sealed, out); err != nil {
		t.Fatalf("DecryptFile: %v", err)
	}
	if got, _ := os.ReadFile(out); sha(got) != large.PlaintextSHA256 {
		t.Errorf("DecryptFile wrote %d bytes that are not the pattern", len(got))
	}
}

var roundTripSizes = func(chunk int) []int { return []int{0, 10, chunk, 2 * chunk, 2*chunk + 7} }

// TestFBK1EncryptionRoundTripsInChunks ports test_encryption_round_trips_in_chunks (production chunk size,
// through the files), and also checks the file's size and that the decrypted target replaces an old one.
func TestFBK1EncryptionRoundTripsInChunks(t *testing.T) {
	key := randomBytes(t, 32)
	for _, size := range roundTripSizes(ProductionChunk) {
		dir := t.TempDir()
		plain, sealed, back := filepath.Join(dir, "plain"), filepath.Join(dir, "sealed"), filepath.Join(dir, "back")
		data := randomBytes(t, size)
		if err := os.WriteFile(plain, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(back, []byte("stale"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := EncryptFile(key, plain, sealed); err != nil {
			t.Fatalf("EncryptFile(%d bytes): %v", size, err)
		}
		if err := DecryptFile(key, sealed, back); err != nil {
			t.Fatalf("DecryptFile(%d bytes): %v", size, err)
		}
		file, _ := os.ReadFile(sealed)
		got, _ := os.ReadFile(back)
		if !bytes.Equal(got, data) {
			t.Errorf("size %d: round trip gave %d different bytes", size, len(got))
		}
		if !bytes.HasPrefix(file, []byte(Magic)) || len(file) != sealedSize(size, ProductionChunk) {
			t.Errorf("size %d: file of %d bytes starting %q, want %d starting FBK1",
				size, len(file), file[:min(4, len(file))], sealedSize(size, ProductionChunk))
		}
		if size > 0 && bytes.Contains(file[12:], data[:min(64, size)]) {
			t.Errorf("size %d: the encrypted file shows the plaintext", size)
		}
		if names := listDir(t, dir); !slices.Equal(names, []string{"back", "plain", "sealed"}) {
			t.Errorf("size %d: folder holds %v, want only back, plain, sealed", size, names)
		}
	}
}

func TestFBK1RoundTripsWithSmallChunks(t *testing.T) {
	key := randomBytes(t, 32)
	const chunk = 16
	for _, size := range roundTripSizes(chunk) {
		data := randomBytes(t, size)
		var file, back bytes.Buffer
		if err := encryptChunks(key, bytes.NewReader(data), &file, rand.Reader, chunk); err != nil {
			t.Fatalf("encryptChunks(%d bytes): %v", size, err)
		}
		if file.Len() != sealedSize(size, chunk) {
			t.Errorf("size %d: file of %d bytes, want %d", size, file.Len(), sealedSize(size, chunk))
		}
		if err := decryptChunks(key, bytes.NewReader(file.Bytes()), &back, chunk); err != nil || !bytes.Equal(back.Bytes(), data) {
			t.Errorf("size %d: round trip = (%x, %v), want %x", size, back.Bytes(), err, data)
		}
	}
	for _, size := range []int{0, ProductionChunk + 7} {
		data := randomBytes(t, size)
		var file, back bytes.Buffer
		if err := Encrypt(key, bytes.NewReader(data), &file, rand.Reader); err != nil {
			t.Fatalf("Encrypt(%d bytes): %v", size, err)
		}
		if err := Decrypt(key, iotest.OneByteReader(bytes.NewReader(file.Bytes())), &back); err != nil || !bytes.Equal(back.Bytes(), data) {
			t.Errorf("Encrypt/Decrypt of %d bytes: %v", size, err)
		}
	}
}

// TestFBK1ChangedCutOffOrWronglyKeyedBackupDoesNotOpen ports
// test_a_changed_cut_off_or_wrongly_keyed_backup_does_not_open, with the Python sentences, and checks that a
// failed DecryptFile leaves no target and no temporary file (stronger than Python, which keeps the chunks
// it already wrote).
func TestFBK1ChangedCutOffOrWronglyKeyedBackupDoesNotOpen(t *testing.T) {
	dir := t.TempDir()
	key := randomBytes(t, 32)
	plain, sealed := filepath.Join(dir, "plain"), filepath.Join(dir, "sealed")
	data := randomBytes(t, 2*ProductionChunk+100)
	if err := os.WriteFile(plain, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EncryptFile(key, plain, sealed); err != nil {
		t.Fatalf("EncryptFile: %v", err)
	}
	whole, _ := os.ReadFile(sealed)
	chunk := ProductionChunk + TagSize
	flip := func(at int) []byte {
		b := slices.Clone(whole)
		b[at] ^= 1
		return b
	}
	cat := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	variants := []struct {
		name string
		key  []byte
		data []byte
		text string
	}{
		{"wrong-key", randomBytes(t, 32), whole, backupChanged},
		{"cut-off", key, whole[:12+2*chunk], backupCut}, // the last chunk is missing
		{"changed", key, flip(500), backupChanged},
		{"reordered", key, cat(whole[:12], whole[12+chunk:12+2*chunk], whole[12:12+chunk], whole[12+2*chunk:]), backupChanged},
		{"not-a-backup", key, cat([]byte("PK\x03\x04"), whole[4:]), backupNotFBK1},
		// two good chunks are written before the third fails: none of them may stay behind
		{"last-chunk-changed", key, flip(len(whole) - 5), backupChanged},
	}
	files := []string{"plain", "sealed"}
	for _, c := range variants {
		broken, out := filepath.Join(dir, c.name), filepath.Join(dir, "out")
		if err := os.WriteFile(broken, c.data, 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, c.name)
		noPanic(t, c.name, func() {
			err := DecryptFile(c.key, broken, out)
			wantBackupError(t, c.name, err, c.text)
			assertNoSecret(t, err, key, c.key, data[:64])
		})
		slices.Sort(files)
		if names := listDir(t, dir); !slices.Equal(names, files) {
			t.Errorf("%s: folder holds %v after the failure, want %v", c.name, names, files)
		}
	}
}

func TestFBK1FreshNoncePrefixPerFile(t *testing.T) {
	dir := t.TempDir()
	key, plain := randomBytes(t, 32), filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("the same data twice"), 0o600); err != nil {
		t.Fatal(err)
	}
	var files [][]byte
	for _, name := range []string{"a", "b"} {
		if err := EncryptFile(key, plain, filepath.Join(dir, name)); err != nil {
			t.Fatalf("EncryptFile: %v", err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, name))
		files = append(files, b)
	}
	if bytes.Equal(files[0][4:12], files[1][4:12]) || bytes.Equal(files[0][12:], files[1][12:]) {
		t.Errorf("two files share their nonce prefix or ciphertext")
	}
}

// TestFBK1CounterOverflowIsAnError: the chunk counter is 32 bits in the nonce; it must stop at 2^32 - 1
// instead of wrapping to 0 and reusing a nonce.
func TestFBK1CounterOverflowIsAnError(t *testing.T) {
	key, prefix := pattern(32), bytes.Repeat([]byte{9}, 8)
	const last = 1<<32 - 1
	data := pattern(32) // two chunks of 16
	var file, back bytes.Buffer
	if err := encryptAt(key, bytes.NewReader(data), &file, exactReader(prefix), 16, last-1); err != nil {
		t.Fatalf("the last two counters: encryptAt: %v", err)
	}
	if err := decryptAt(key, bytes.NewReader(file.Bytes()), &back, 16, last-1); err != nil || !bytes.Equal(back.Bytes(), data) {
		t.Errorf("the last two counters: decryptAt = (%x, %v)", back.Bytes(), err)
	}
	err := decryptChunks(key, bytes.NewReader(file.Bytes()), &bytes.Buffer{}, 16)
	wantBackupError(t, "counters 2^32-2 read from 0", err, backupChanged)
	noPanic(t, "encrypt past 2^32-1", func() {
		if err := encryptAt(key, bytes.NewReader(pattern(17)), &bytes.Buffer{}, exactReader(prefix), 16, last); err == nil {
			t.Errorf("encryptAt with a second chunk at counter 2^32: no error")
		}
		if err := encryptAt(key, bytes.NewReader(nil), &bytes.Buffer{}, exactReader(prefix), 16, last+1); err == nil {
			t.Errorf("encryptAt starting at counter 2^32: no error")
		}
	})
	var zero bytes.Buffer // one chunk at counter 0: a reader that wraps 2^32 to 0 would open it
	if err := encryptChunks(key, bytes.NewReader(pattern(16)), &zero, exactReader(prefix), 16); err != nil {
		t.Fatalf("encryptChunks: %v", err)
	}
	noPanic(t, "decrypt at 2^32", func() {
		if err := decryptAt(key, bytes.NewReader(zero.Bytes()), &bytes.Buffer{}, 16, last+1); !errors.Is(err, ErrBackup) {
			t.Errorf("decryptAt starting at counter 2^32: %v, want ErrBackup", err)
		}
	})
}

func TestFBK1KeyMustBe32Bytes(t *testing.T) {
	v := loadFBK1(t)
	file := unhex(t, v.Small[1].FileHex)
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, file, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 16, 31, 33, 64} {
		key := pattern(n)
		calls := map[string]func() error{
			"Encrypt": func() error { return Encrypt(key, bytes.NewReader(file), &bytes.Buffer{}, rand.Reader) },
			"Decrypt": func() error { return Decrypt(key, bytes.NewReader(file), &bytes.Buffer{}) },
			"encryptChunks": func() error {
				return encryptChunks(key, bytes.NewReader(file), &bytes.Buffer{}, rand.Reader, 16)
			},
			"decryptChunks": func() error { return decryptChunks(key, bytes.NewReader(file), &bytes.Buffer{}, 16) },
			"EncryptFile":   func() error { return EncryptFile(key, src, filepath.Join(dir, "enc")) },
			"DecryptFile":   func() error { return DecryptFile(key, src, filepath.Join(dir, "dec")) },
		}
		for name, call := range calls {
			noPanic(t, name, func() {
				err := call()
				if err == nil {
					t.Errorf("%s with a %d-byte key: no error", name, n)
				}
				assertNoSecret(t, err, key)
			})
		}
		if _, err := os.Stat(filepath.Join(dir, "dec")); !os.IsNotExist(err) {
			t.Errorf("DecryptFile with a %d-byte key left a target", n)
		}
	}
}

func TestFBK1ReportsIOErrors(t *testing.T) {
	key, broken := randomBytes(t, 32), errors.New("broken")
	calls := map[string]func() error{
		"no randomness":  func() error { return Encrypt(key, bytes.NewReader(nil), &bytes.Buffer{}, exactReader()) },
		"7 random bytes": func() error { return Encrypt(key, bytes.NewReader(nil), &bytes.Buffer{}, exactReader(pattern(7))) },
		"failing random": func() error { return Encrypt(key, bytes.NewReader(nil), &bytes.Buffer{}, iotest.ErrReader(broken)) },
		"failing source": func() error { return Encrypt(key, iotest.ErrReader(broken), &bytes.Buffer{}, rand.Reader) },
		"failing target": func() error { return Encrypt(key, bytes.NewReader(pattern(10)), failingWriter{}, rand.Reader) },
		"failing sealed": func() error { return Decrypt(key, iotest.ErrReader(broken), &bytes.Buffer{}) },
		"missing source": func() error {
			return EncryptFile(key, filepath.Join(t.TempDir(), "none"), filepath.Join(t.TempDir(), "x"))
		},
		"missing backup": func() error {
			return DecryptFile(key, filepath.Join(t.TempDir(), "none"), filepath.Join(t.TempDir(), "x"))
		},
		"target is a dir": func() error { return EncryptFile(key, writeTemp(t, "plain"), t.TempDir()) },
	}
	for name, call := range calls {
		noPanic(t, name, func() {
			err := call()
			if err == nil {
				t.Errorf("%s: no error", name)
			}
			assertNoSecret(t, err, key)
		})
	}
	var file bytes.Buffer
	if err := Encrypt(key, bytes.NewReader(pattern(10)), &file, rand.Reader); err != nil {
		t.Fatal(err)
	}
	if err := Decrypt(key, bytes.NewReader(file.Bytes()), failingWriter{}); err == nil {
		t.Errorf("Decrypt into a failing writer: no error")
	}
}

// TestWriteAtomicLeavesNothingBehind (security review): when filling the target fails or panics, neither
// the target nor a ".part" file remains in the folder (writeAtomic is what EncryptFile and DecryptFile use).
func TestWriteAtomicLeavesNothingBehind(t *testing.T) {
	fills := map[string]func(io.Writer) error{
		"panic": func(w io.Writer) error {
			if _, err := w.Write([]byte("plaintext written before the panic")); err != nil {
				return err
			}
			panic("fill broke")
		},
		"error": func(w io.Writer) error {
			if _, err := w.Write([]byte("plaintext written before the error")); err != nil {
				return err
			}
			return errors.New("fill failed")
		},
	}
	for name, fill := range fills {
		dir := t.TempDir()
		dst := filepath.Join(dir, "target")
		var err error
		panicked := func() (p any) {
			defer func() { p = recover() }()
			err = writeAtomic(dst, fill)
			return nil
		}()
		if panicked == nil && err == nil {
			t.Errorf("%s: writeAtomic returned no error", name)
		}
		if names := listDir(t, dir); len(names) != 0 {
			t.Errorf("%s: folder holds %v after the failure, want nothing", name, names)
		}
	}
}
