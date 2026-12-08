package crypto

// The tests of this package check sealed secrets and the FBK1 backup format byte for byte against the
// vectors the Python server exported (forge-web/contracts/vectors/{sealed,fbk1}.json, never edited by hand)
// and port forge-web/tests/test_contracts_export.py (sealed/fbk1) and tests/test_host_ops.py (FBK1).
//
// Interface these tests fix (package crypto; the unexported names are for these internal tests only):
//
//	type Box struct {
//		Ephemeral string `json:"ephemeral"` // the sender's one-time X25519 public key, standard base64
//		Nonce     string `json:"nonce"`     // 12 bytes, standard base64
//		Sealed    string `json:"sealed"`    // ChaCha20-Poly1305 ciphertext || 16-byte tag, standard base64
//	}
//	var ErrSealed error // every Open failure: errors.Is(err, ErrSealed)
//	var ErrBackup error // every FBK1 read failure: errors.Is(err, ErrBackup), and err.Error() is exactly
//	                    // the sentence of forge_hostworker/wire.py (see backup* constants below)
//	func GenerateKey(r io.Reader) ([32]byte, error) // reads exactly 32 bytes and returns them unchanged
//	func PublicKey(priv [32]byte) ([32]byte, error)
//	func Seal(recipientB64 string, data []byte, r io.Reader) (Box, error)
//	        // reads exactly 32 bytes (one-time private key), then exactly 12 bytes (nonce) from r, no more
//	func Open(priv [32]byte, box Box) ([]byte, error) // strict base64.StdEncoding, lengths checked first
//	func sharedSecret(priv [32]byte, pub []byte) ([]byte, error) // X25519; low-order points are errors
//	func deriveKey(shared, ephemeral, recipient []byte) ([]byte, error)
//	        // HKDF-SHA256, salt ephemeral||recipient, info "forge-hostworker secrets v1", 32 bytes
//
//	const Magic = "FBK1"
//	const ProductionChunk = 1 << 20
//	const TagSize = 16
//	func Encrypt(key []byte, src io.Reader, dst io.Writer, r io.Reader) error // reads exactly 8 bytes from r
//	func Decrypt(key []byte, src io.Reader, dst io.Writer) error
//	func EncryptFile(key []byte, src, dst string) error // nonce prefix from crypto/rand
//	func DecryptFile(key []byte, src, dst string) error // on failure no dst and no temporary file remain
//	func encryptChunks(key []byte, src io.Reader, dst io.Writer, r io.Reader, chunk int) error
//	func decryptChunks(key []byte, src io.Reader, dst io.Writer, chunk int) error
//	func encryptAt(key []byte, src io.Reader, dst io.Writer, r io.Reader, chunk int, first uint64) error
//	func decryptAt(key []byte, src io.Reader, dst io.Writer, chunk int, first uint64) error
//	        // as encryptChunks/decryptChunks, but the chunk counter starts at first (counter overflow tests);
//	        // a counter of 2^32 or more is an error, never a wrap-around
//
// Wrong key lengths, short readers and broken inputs give errors, never panics; no error text contains a
// key, a shared secret or the plaintext.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The sentences forge_hostworker/wire.py raises BackupError with; the Go errors say exactly the same, since
// the host worker reports them to the server (JobResult.error). TestBackupTextsMatchPython checks them
// against the Python source while it exists.
const (
	backupNotFBK1 = "not a Forge backup"
	backupMore    = "there is more after the last chunk"
	backupCut     = "the backup is cut off"
	backupChanged = "the backup does not open (wrong key, or changed)"
)

const vectorDir = "../../contracts/vectors"

type sealedVectors struct {
	How                 string       `json:"how"`
	Info                string       `json:"info"`
	RecipientPrivateHex string       `json:"recipient_private_hex"`
	RecipientPublicB64  string       `json:"recipient_public_b64"`
	EphemeralPrivateHex string       `json:"ephemeral_private_hex"`
	EphemeralPublicB64  string       `json:"ephemeral_public_b64"`
	Generate            []sealedCase `json:"generate"`
	Reject              []struct {
		Why   string `json:"why"`
		Box   Box    `json:"box"`
		Error string `json:"error"`
	} `json:"reject"`
}

type sealedCase struct {
	PlaintextUTF8   string `json:"plaintext_utf8"`
	NonceHex        string `json:"nonce_hex"`
	SharedSecretHex string `json:"shared_secret_hex"`
	KeyHex          string `json:"key_hex"`
	Box             Box    `json:"box"`
}

type fbk1Vectors struct {
	How                 string `json:"how"`
	KeyHex              string `json:"key_hex"`
	Magic               string `json:"magic"`
	ProductionChunkSize int    `json:"production_chunk_size"`
	TagSize             int    `json:"tag_size"`
	Small               []struct {
		Name           string `json:"name"`
		ChunkSize      int    `json:"chunk_size"`
		NoncePrefixHex string `json:"nonce_prefix_hex"`
		PlaintextHex   string `json:"plaintext_hex"`
		FileHex        string `json:"file_hex"`
	} `json:"small"`
	Large struct {
		ChunkSize        int    `json:"chunk_size"`
		NoncePrefixHex   string `json:"nonce_prefix_hex"`
		PlaintextPattern string `json:"plaintext_pattern"`
		PlaintextSize    int    `json:"plaintext_size"`
		PlaintextSHA256  string `json:"plaintext_sha256"`
		FileSize         int    `json:"file_size"`
		FileSHA256       string `json:"file_sha256"`
	} `json:"large"`
	Reject []struct {
		Why       string `json:"why"`
		ChunkSize int    `json:"chunk_size"`
		FileHex   string `json:"file_hex"`
		KeyHex    string `json:"key_hex"`
		Error     string `json:"error"`
	} `json:"reject"`
}

// loadVectors reads one vector file; a missing or broken file fails the test instead of skipping it.
func loadVectors(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(vectorDir, name))
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
}

func loadSealed(t *testing.T) sealedVectors {
	t.Helper()
	var v sealedVectors
	loadVectors(t, "sealed.json", &v)
	if len(v.Generate) != 3 || len(v.Reject) != 6 {
		t.Fatalf("sealed.json: %d generate, %d reject cases, want 3 and 6", len(v.Generate), len(v.Reject))
	}
	return v
}

func loadFBK1(t *testing.T) fbk1Vectors {
	t.Helper()
	var v fbk1Vectors
	loadVectors(t, "fbk1.json", &v)
	if len(v.Small) != 4 || len(v.Reject) != 11 {
		t.Fatalf("fbk1.json: %d small, %d reject cases, want 4 and 11", len(v.Small), len(v.Reject))
	}
	return v
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex in vectors: %v", err)
	}
	return b
}

func key32(t *testing.T, s string) [32]byte {
	t.Helper()
	b := unhex(t, s)
	if len(b) != 32 {
		t.Fatalf("key of %d bytes in vectors", len(b))
	}
	return [32]byte(b)
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// exactReader hands out the given bytes once, like the scripted os.urandom of the Python exporter; the test
// checks afterwards that all of them, and no more, were read.
func exactReader(parts ...[]byte) *bytes.Reader {
	return bytes.NewReader(bytes.Join(parts, nil))
}

func assertConsumed(t *testing.T, r *bytes.Reader) {
	t.Helper()
	if r.Len() != 0 {
		t.Errorf("%d random bytes left unread", r.Len())
	}
}

// noPanic runs f and turns a panic into a test failure, so one broken case does not hide the others.
func noPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("%s: panic: %v", what, p)
		}
	}()
	f()
}

// assertNoSecret fails when an error text shows any of the secrets, raw, as hex or as base64. Secrets
// shorter than 8 bytes are skipped (they would match by chance).
func assertNoSecret(t *testing.T, err error, secrets ...[]byte) {
	t.Helper()
	if err == nil {
		return
	}
	text := err.Error()
	for _, s := range secrets {
		if len(s) < 8 {
			continue
		}
		forms := []string{string(s), hex.EncodeToString(s), strings.ToUpper(hex.EncodeToString(s)),
			b64(s), base64.RawStdEncoding.EncodeToString(s), base64.URLEncoding.EncodeToString(s)}
		for _, f := range forms {
			if strings.Contains(text, f) {
				t.Errorf("error text %q shows secret material", text)
				return
			}
		}
	}
}

func TestVectorFilesLoad(t *testing.T) {
	s := loadSealed(t)
	if s.Info != "forge-hostworker secrets v1" {
		t.Errorf("sealed.json info = %q", s.Info)
	}
	f := loadFBK1(t)
	if f.Magic != Magic || f.ProductionChunkSize != ProductionChunk || f.TagSize != TagSize {
		t.Errorf("fbk1.json constants (%q, %d, %d) != Go (%q, %d, %d)",
			f.Magic, f.ProductionChunkSize, f.TagSize, Magic, ProductionChunk, TagSize)
	}
	if f.Large.ChunkSize != ProductionChunk {
		t.Errorf("large vector chunk size %d != ProductionChunk", f.Large.ChunkSize)
	}
}

// TestBackupTextsMatchPython keeps the expected sentences above tied to the Python reader they come from.
func TestBackupTextsMatchPython(t *testing.T) {
	src, err := os.ReadFile("../../packages/hostworker/src/forge_hostworker/wire.py")
	if os.IsNotExist(err) {
		t.Skip("the Python host worker is gone; the sentences stay as recorded here")
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{backupNotFBK1, backupMore, backupCut, backupChanged} {
		if !bytes.Contains(src, []byte(`BackupError("`+text+`")`)) {
			t.Errorf("wire.py no longer raises BackupError(%q)", text)
		}
	}
}

func TestBoxJSONFieldNames(t *testing.T) {
	got, err := json.Marshal(Box{Ephemeral: "e", Nonce: "n", Sealed: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"ephemeral":"e","nonce":"n","sealed":"s"}`; string(got) != want {
		t.Errorf("Box JSON = %s, want %s", got, want)
	}
}

// pattern is the plaintext of the large vector: byte i is i mod 251.
func pattern(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// sealedSize is the FBK1 size of a plaintext: header, then every chunk with its tag (at least one chunk).
func sealedSize(size, chunk int) int {
	chunks := max(1, (size+chunk-1)/chunk)
	return len(Magic) + 8 + size + chunks*TagSize
}

// wantBackupError checks the class and the exact Python sentence of a reader failure.
func wantBackupError(t *testing.T, what string, err error, text string) {
	t.Helper()
	if !errors.Is(err, ErrBackup) {
		t.Errorf("%s: error %v, want ErrBackup", what, err)
		return
	}
	if err.Error() != text {
		t.Errorf("%s: error text %q, want %q", what, err.Error(), text)
	}
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
