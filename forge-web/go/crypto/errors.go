package crypto

import "errors"

// ErrSealed is every failure of Open: errors.Is(err, ErrSealed) holds for all of them. A structural error
// (a field that is not canonical base64, too long, or of the wrong length) is wrapped with the field's name,
// since that is public input. Every cryptographic failure (a low-order key, another host's key, a changed
// box) is ErrSealed itself, the same value each time, so no one learns which secret-dependent step refused.
var ErrSealed = errors.New("sealed box does not open")

// ErrBackup is every failure of reading an FBK1 backup that the backup itself causes: errors.Is(err,
// ErrBackup) holds for them, and their text is the sentence the Python worker raises, because the host
// worker sends it to the server as JobResult.error. I/O errors of the reader or writer are passed on as
// they are instead, as in Python, where they are OSError rather than BackupError.
var ErrBackup = errors.New("the backup does not open")

// ErrKeyLength is a backup key that is not 32 bytes. It is a caller's mistake, not a broken backup, so it is
// not an ErrBackup (Python raises ValueError before it reads anything).
var ErrKeyLength = errors.New("a backup key must be 32 bytes")

// backupError is an ErrBackup with the exact Python sentence as its text.
type backupError struct{ text string }

func (e *backupError) Error() string { return e.text }

// Is makes errors.Is(err, ErrBackup) true without putting ErrBackup's own text in front of the sentence.
func (e *backupError) Is(target error) bool { return target == ErrBackup }

// The sentences of forge_hostworker/wire.py, word for word; tooManyChunks has no Python twin (Python fails
// with struct.error at chunk 2^32, after 4 PiB) and only says what is wrong.
var (
	errNotFBK1       error = &backupError{"not a Forge backup"}
	errMoreAfterLast error = &backupError{"there is more after the last chunk"}
	errCutOff        error = &backupError{"the backup is cut off"}
	errChanged       error = &backupError{"the backup does not open (wrong key, or changed)"}
	errTooManyChunks error = &backupError{"the backup has more chunks than its nonce can count"}
)
