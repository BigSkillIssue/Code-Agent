package crypto

import (
	"bufio"
	"crypto/cipher"
	"errors"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
)

// newBackupAEAD checks the key length itself, so a wrong key is ErrKeyLength and never reaches a cipher.
func newBackupAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != keySize {
		return nil, ErrKeyLength
	}
	return chacha20poly1305.New(key)
}

// encryptAt writes one FBK1 file whose chunk counter starts at first (0 for every real backup; the tests
// start near 2^32 to reach the overflow). The last chunk is found by reading one byte ahead after every
// full chunk, not by a size taken before reading as in Python: for a file that does not change while it
// is read both give the same bytes, and a growing file still ends in a proper "last" chunk.
func encryptAt(key []byte, src io.Reader, dst io.Writer, r io.Reader, chunk int, first uint64) error {
	if err := checkChunk(chunk); err != nil {
		return err
	}
	aead, err := newBackupAEAD(key)
	if err != nil {
		return err
	}
	header := make([]byte, headerSize)
	copy(header, Magic)
	if _, err := io.ReadFull(r, header[len(Magic):]); err != nil {
		return readErr("randomness for the nonce prefix", err)
	}
	if _, err := dst.Write(header); err != nil {
		return writeErr("backup", err)
	}
	prefix := header[len(Magic):]
	in := bufio.NewReader(src)
	buf := make([]byte, chunk, chunk+TagSize)
	defer clear(buf)
	for counter := first; ; counter++ {
		n, last, err := readPlainChunk(in, buf)
		if err != nil {
			return err
		}
		nonce, ok := chunkNonce(prefix, counter)
		if !ok {
			return errNoMoreNonces
		}
		aad := aadMore
		if last {
			aad = aadLast
		}
		// Sealing in place: the AEAD allows dst to be exactly the plaintext's start, and buf has room
		// for the tag, so one buffer serves the whole file.
		if _, err := dst.Write(aead.Seal(buf[:0], nonce, buf[:n], aad)); err != nil {
			return writeErr("backup", err)
		}
		if last {
			return nil
		}
	}
}

// readPlainChunk fills buf from in and says whether this is the last chunk: a short read is, and so is a
// full one that nothing follows.
func readPlainChunk(in *bufio.Reader, buf []byte) (int, bool, error) {
	n, err := io.ReadFull(in, buf)
	switch {
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return n, true, nil
	case err != nil:
		return 0, false, readErr("plain file", err)
	}
	if _, err := in.Peek(1); errors.Is(err, io.EOF) {
		return n, true, nil
	} else if err != nil {
		return 0, false, readErr("plain file", err)
	}
	return n, false, nil
}

// decryptAt reads one FBK1 file whose chunk counter starts at first and writes every chunk once it has
// opened. It follows decrypt_chunks of wire.py step by step, so a broken file gives the same sentence:
// a header that does not start with the magic is "not a Forge backup", a short header or a file without
// a "last" chunk is "cut off", anything after the last chunk is "more after the last chunk", and a chunk
// that opens neither as "more" nor as "last" is "does not open".
func decryptAt(key []byte, src io.Reader, dst io.Writer, chunk int, first uint64) error {
	if err := checkChunk(chunk); err != nil {
		return err
	}
	aead, err := newBackupAEAD(key)
	if err != nil {
		return err
	}
	header := make([]byte, headerSize)
	n, err := io.ReadFull(src, header)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return readErr("backup", err)
	}
	if n < len(Magic) || string(header[:len(Magic)]) != Magic {
		return errNotFBK1
	}
	if n < headerSize {
		// Python reads on after a short header, finds nothing and calls the file cut off.
		return errCutOff
	}
	prefix := header[len(Magic):]
	sealed := make([]byte, chunk+TagSize)
	// Opening goes to a buffer of its own: the AEAD wipes its output when the tag is wrong, and the
	// sealed chunk must survive the first try ("more") for the second ("last").
	plain := make([]byte, 0, chunk)
	defer clear(plain[:cap(plain)])
	ended := false
	for counter := first; ; counter++ {
		n, err := io.ReadFull(src, sealed)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return readErr("backup", err)
		}
		if ended {
			return errMoreAfterLast
		}
		nonce, ok := chunkNonce(prefix, counter)
		if !ok {
			return errTooManyChunks
		}
		opened, last, ok := openChunk(aead, plain, nonce, sealed[:n])
		if !ok {
			return errChanged
		}
		if _, err := dst.Write(opened); err != nil {
			return writeErr("plain file", err)
		}
		ended = last
	}
	if !ended {
		return errCutOff
	}
	return nil
}

// openChunk opens one chunk as a middle chunk first, then as the last one, in Python's order. Trying both
// tells nothing about the key, only where the chunk stands, which the reader learns anyway.
func openChunk(aead cipher.AEAD, plain, nonce, sealed []byte) ([]byte, bool, bool) {
	if opened, err := aead.Open(plain[:0], nonce, sealed, aadMore); err == nil {
		return opened, false, true
	}
	if opened, err := aead.Open(plain[:0], nonce, sealed, aadLast); err == nil {
		return opened, true, true
	}
	return nil, false, false
}
