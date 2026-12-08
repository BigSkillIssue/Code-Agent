package crypto

import (
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
)

// FBK1 is the backup format of forge_hostworker/wire.py (the "STREAM" construction):
//
//	"FBK1" | nonce prefix (8 random bytes) | chunk 0 | chunk 1 | ...
//
// Every chunk is up to ProductionChunk bytes of plaintext sealed with ChaCha20-Poly1305 under the backup
// key itself, with the nonce prefix || big-endian uint32 chunk counter as nonce and "more" as additional
// data, except the last chunk, which says "last". The counter stops a reordered file from opening, the
// "last" mark a cut-off one. An empty plaintext is one empty last chunk.
const (
	// Magic starts every FBK1 file.
	Magic = "FBK1"
	// ProductionChunk is the plaintext size of every chunk but the last.
	ProductionChunk = 1 << 20
	// TagSize is the Poly1305 tag that follows every chunk's ciphertext.
	TagSize = 16
)

const (
	prefixSize = 8
	headerSize = len(Magic) + prefixSize
	maxCounter = 1<<32 - 1 // the nonce holds 32 bits of counter; wrapping would reuse a nonce
)

var (
	aadMore = []byte("more")
	aadLast = []byte("last")
)

// Encrypt writes src to dst as an FBK1 backup under a 32-byte key. It reads exactly 8 bytes of
// randomness from r for the nonce prefix (crypto/rand.Reader outside tests).
func Encrypt(key []byte, src io.Reader, dst io.Writer, r io.Reader) error {
	return encryptChunks(key, src, dst, r, ProductionChunk)
}

// Decrypt writes the plaintext of the FBK1 backup src to dst. A broken backup is an ErrBackup with the
// Python worker's sentence. dst sees each chunk once it has opened, so it may hold the start of the
// plaintext when a later chunk fails; DecryptFile keeps such a start from staying behind.
func Decrypt(key []byte, src io.Reader, dst io.Writer) error {
	return decryptChunks(key, src, dst, ProductionChunk)
}

// EncryptFile encrypts the file src into the FBK1 file dst, with a nonce prefix from crypto/rand. dst
// appears only once it is complete, so a failed backup never looks like a finished one. It is written
// through a temporary file as DecryptFile describes, so it too ends with mode 0600.
func EncryptFile(key []byte, src, dst string) error {
	if len(key) != keySize {
		return ErrKeyLength
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeAtomic(dst, func(out io.Writer) error {
		return Encrypt(key, in, out, cryptorand.Reader)
	})
}

// DecryptFile decrypts the FBK1 file src into dst. It writes to a temporary file `.<dst>.<digits>.part`
// (mode 0600) next to dst and renames it only when the whole backup opened; on failure neither dst nor the
// temporary file remain. This is stronger than Python, which leaves the chunks it already wrote in the
// target. The finished dst keeps mode 0600 (Python: 0666 minus the umask), since it holds plaintext. A
// process killed while writing cannot clean up and may leave the .part file behind; RemoveStaleParts
// clears them, and the host worker calls it at startup.
func DecryptFile(key []byte, src, dst string) error {
	if len(key) != keySize {
		return ErrKeyLength
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeAtomic(dst, func(out io.Writer) error {
		return Decrypt(key, in, out)
	})
}

// encryptChunks is Encrypt with the plaintext chunk size as a parameter, so the vectors with 16-byte
// chunks can be reproduced without changing a package-wide setting.
func encryptChunks(key []byte, src io.Reader, dst io.Writer, r io.Reader, chunk int) error {
	return encryptAt(key, src, dst, r, chunk, 0)
}

// decryptChunks is Decrypt with the plaintext chunk size as a parameter.
func decryptChunks(key []byte, src io.Reader, dst io.Writer, chunk int) error {
	return decryptAt(key, src, dst, chunk, 0)
}

// partName matches the temporary files writeAtomic makes: "." + the target's name + "." + the digits
// os.CreateTemp puts in for "*" + ".part".
var partName = regexp.MustCompile(`^\..+\.[0-9]+\.part$`)

// writeAtomic lets fill write a temporary file in dst's folder and renames it to dst only when fill and
// the flush to disk succeed. The temporary file is created with mode 0600, since it may hold plaintext.
// The cleanup keys on a flag set after the rename, not on err, so a panic inside fill removes it too.
func writeAtomic(dst string, fill func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".*.part")
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := fill(tmp); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return err
	}
	done = true
	return syncDir(filepath.Dir(dst))
}

// syncDir flushes a folder, so the rename that made a file appear survives a crash. Windows cannot open a
// folder for syncing (and NTFS logs the rename itself), so it is skipped there.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return err
	}
	return d.Close()
}

// RemoveStaleParts deletes the temporary `.<name>.<digits>.part` files that EncryptFile and DecryptFile
// leave in dir when their process is killed mid-write; they may hold plaintext. Only regular files are
// removed (no links, no folders), and one that is already gone is not an error. Call it only while no
// EncryptFile or DecryptFile writes into dir, or it removes a file still being written.
func RemoveStaleParts(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if !e.Type().IsRegular() || !partName.MatchString(e.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// chunkNonce is the nonce of one chunk: the file's prefix and the counter as big-endian uint32. A counter
// past 32 bits is refused instead of wrapping to 0, which would reuse the nonce of the first chunk.
func chunkNonce(prefix []byte, counter uint64) ([]byte, bool) {
	if counter > maxCounter || len(prefix) != prefixSize {
		return nil, false
	}
	nonce := make([]byte, nonceSize)
	copy(nonce, prefix)
	nonce[8], nonce[9], nonce[10], nonce[11] = byte(counter>>24), byte(counter>>16), byte(counter>>8), byte(counter)
	return nonce, true
}

// checkChunk refuses chunk sizes the format cannot carry, before any buffer is made from them.
func checkChunk(chunk int) error {
	if chunk <= 0 || chunk > ProductionChunk {
		return errors.New("fbk1: chunk size out of range")
	}
	return nil
}

// errNoMoreNonces is the encrypting side of errTooManyChunks; it is not an ErrBackup, since no backup is
// broken: the plaintext is too long for one file.
var errNoMoreNonces = errors.New("fbk1: the plaintext has more chunks than the nonce can count")

func readErr(what string, err error) error { return fmt.Errorf("fbk1: read the %s: %w", what, err) }

func writeErr(what string, err error) error { return fmt.Errorf("fbk1: write the %s: %w", what, err) }
