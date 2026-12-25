package hostworker

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// privateDir makes a folder only the worker may enter (0700; a folder that is there stays as it is).
func privateDir(path string) error {
	return os.MkdirAll(path, 0o700)
}

// writeAtomic is replaceFile for the worker's own files: 0600, missing folders 0700.
func writeAtomic(path string, data []byte) error {
	if err := privateDir(filepath.Dir(path)); err != nil {
		return err
	}
	return replaceFile(path, data, 0o600)
}

// replaceFile writes data to path through a temporary file in the same folder, synced and renamed over
// path: a reader sees the old or the new file, never half of one, and a link at path is replaced rather
// than followed. The file gets this mode whatever the umask; a failure leaves nothing behind.
func replaceFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp") // O_EXCL, 0600
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(name, mode) // not at the creation, where the umask would take bits away
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// envValueError is the refusal of a value that would add a line to an env file. It names only the key:
// the value may be a secret.
func envValueError(key string) error {
	return &HostError{Msg: "the value of " + key + " holds a line break or a NUL"}
}

// checkEnv refuses names Docker would read otherwise and values that would add a line, in key order.
func checkEnv(env map[string]string) error {
	for _, key := range sortedKeys(env) {
		if key == "" || strings.ContainsAny(key, "=\n\r\x00") {
			return &HostError{Msg: "a setting has a name an env file cannot hold"}
		}
		if strings.ContainsAny(env[key], "\n\r\x00") {
			return envValueError(key)
		}
	}
	return nil
}

// writeEnvFile writes env as one KEY=VALUE line per key in key order to a new file at path: created with
// O_EXCL and 0600, so it never writes through a link or a file that is there. A bad value writes nothing.
func writeEnvFile(path string, env map[string]string) error {
	if err := checkEnv(env); err != nil {
		return err
	}
	var text strings.Builder
	for _, key := range sortedKeys(env) {
		text.WriteString(key + "=" + env[key] + "\n")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text.String())
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// sortedKeys are the keys of m in order.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// envPath is a fresh env file's path, <data>/tmp/<16 hex>.env; the folder is made (0700). The env files
// live outside the apps' folders, which containers see.
func envPath(data string) (string, error) {
	dir := filepath.Join(data, "tmp")
	if err := privateDir(dir); err != nil {
		return "", err
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return filepath.Join(dir, hex.EncodeToString(b[:])+".env"), nil
}

// withEnvFile writes env to a fresh env file, calls use with its path and removes the file again, whatever
// use did: docker reads it at `run` and never again.
func withEnvFile(data string, env map[string]string, use func(path string) error) error {
	path, err := envPath(data)
	if err != nil {
		return err
	}
	if err := writeEnvFile(path, env); err != nil {
		return err
	}
	defer os.Remove(path)
	return use(path)
}

// tokenURLSafe is Python's secrets.token_urlsafe(n): n random bytes, URL-safe base64 without padding.
func tokenURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// removeIfThere removes a file; one that is not there is no error.
func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
