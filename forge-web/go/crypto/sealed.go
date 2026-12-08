package crypto

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

// sealInfo is SEAL_INFO of forge_hostworker/wire.py: it binds the derived key to this one use.
const sealInfo = "forge-hostworker secrets v1"

// The longest fields SealedSecrets accepts in Python (pydantic max_length). Checking them before decoding
// keeps a hostile server from making the worker decode megabytes it would refuse anyway.
const (
	maxEphemeralChars = 100
	maxNonceChars     = 40
	maxSealedChars    = 200_000
	// maxSealedPlain is the longest plaintext whose box still fits maxSealedChars: 149984 bytes plus the
	// 16-byte tag are 150000 bytes, 200000 base64 characters.
	maxSealedPlain = maxSealedChars/4*3 - chacha20poly1305.Overhead
)

const (
	keySize   = 32 // X25519 keys, shared secrets and ChaCha20-Poly1305 keys alike
	nonceSize = chacha20poly1305.NonceSize
)

// Box is a value sealed to one host's X25519 key: the JSON the server sends as SealedSecrets.
type Box struct {
	Ephemeral string `json:"ephemeral"` // the sender's one-time X25519 public key, standard base64
	Nonce     string `json:"nonce"`     // 12 bytes, standard base64
	Sealed    string `json:"sealed"`    // ChaCha20-Poly1305 ciphertext || 16-byte tag, standard base64
}

var errLowOrder = errors.New("x25519: the peer's key is of low order")

// GenerateKey reads a new X25519 private key from r (crypto/rand.Reader outside tests). The 32 bytes are
// returned unchanged; X25519 clamps them when it uses them, as OpenSSL does.
func GenerateKey(r io.Reader) ([32]byte, error) {
	var priv [32]byte
	if _, err := io.ReadFull(r, priv[:]); err != nil {
		return [32]byte{}, fmt.Errorf("read randomness for a key: %w", err)
	}
	return priv, nil
}

// PublicKey is the X25519 public key of a private key, as the host registers it with the server.
func PublicKey(priv [32]byte) ([32]byte, error) {
	key, err := ecdh.X25519().NewPrivateKey(priv[:])
	if err != nil {
		return [32]byte{}, err
	}
	return [32]byte(key.PublicKey().Bytes()), nil
}

// Seal seals data to a host's public key (standard base64), like the server does once per deploy. All
// randomness comes from r: first 32 bytes for the one-time key, then 12 for the nonce, the order Python
// draws them in. A fresh one-time key per box is what makes the nonce safe, so no nonce can be passed in.
// Data longer than 149984 bytes is refused before any randomness is read: its box would be longer than
// SealedSecrets allows, and Open would refuse it.
func Seal(recipientB64 string, data []byte, r io.Reader) (Box, error) {
	recipient, err := decodeExact(recipientB64, keySize, maxEphemeralChars)
	if err != nil {
		return Box{}, fmt.Errorf("the recipient is not an X25519 public key: %w", err)
	}
	if len(data) > maxSealedPlain {
		return Box{}, fmt.Errorf("seal: %d bytes are more than a box holds (%d)", len(data), maxSealedPlain)
	}
	ephPriv, err := GenerateKey(r)
	defer clear(ephPriv[:])
	if err != nil {
		return Box{}, err
	}
	ephemeral, err := PublicKey(ephPriv)
	if err != nil {
		return Box{}, err
	}
	shared, err := sharedSecret(ephPriv, recipient)
	defer clear(shared)
	if err != nil {
		return Box{}, fmt.Errorf("seal: %w", err)
	}
	var nonce [nonceSize]byte
	if _, err := io.ReadFull(r, nonce[:]); err != nil {
		return Box{}, fmt.Errorf("read randomness for a nonce: %w", err)
	}
	key, err := deriveKey(shared, ephemeral[:], recipient)
	defer clear(key)
	if err != nil {
		return Box{}, err
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return Box{}, err
	}
	enc := base64.StdEncoding
	return Box{
		Ephemeral: enc.EncodeToString(ephemeral[:]),
		Nonce:     enc.EncodeToString(nonce[:]),
		Sealed:    enc.EncodeToString(aead.Seal(nil, nonce[:], data, nil)),
	}, nil
}

// Open opens a box with the host's private key. Every failure is ErrSealed; the lengths are checked
// before any cipher sees the input, since chacha20poly1305 panics on a nonce of the wrong size.
func Open(priv [32]byte, box Box) ([]byte, error) {
	ephemeral, err := decodeExact(box.Ephemeral, keySize, maxEphemeralChars)
	if err != nil {
		return nil, fmt.Errorf("%w: ephemeral key: %w", ErrSealed, err)
	}
	nonce, err := decodeExact(box.Nonce, nonceSize, maxNonceChars)
	if err != nil {
		return nil, fmt.Errorf("%w: nonce: %w", ErrSealed, err)
	}
	sealed, err := decodeLimited(box.Sealed, maxSealedChars)
	if err != nil || len(sealed) < chacha20poly1305.Overhead {
		return nil, fmt.Errorf("%w: the sealed value is not base64 of at least %d bytes",
			ErrSealed, chacha20poly1305.Overhead)
	}
	recipient, err := PublicKey(priv)
	if err != nil {
		return nil, ErrSealed
	}
	shared, err := sharedSecret(priv, ephemeral)
	defer clear(shared)
	if err != nil {
		return nil, ErrSealed
	}
	key, err := deriveKey(shared, ephemeral, recipient[:])
	defer clear(key)
	if err != nil {
		return nil, ErrSealed
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, ErrSealed
	}
	plain, err := aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		// A wrong host key and a changed box look the same on purpose.
		return nil, ErrSealed
	}
	return plain, nil
}

// sharedSecret is X25519(priv, pub). A low-order pub gives the all-zero secret, a key anyone can compute,
// so it is refused like OpenSSL refuses it; crypto/ecdh checks this already, and the extra constant-time
// comparison keeps the guarantee here should that ever change.
func sharedSecret(priv [32]byte, pub []byte) ([]byte, error) {
	if len(pub) != keySize {
		return nil, fmt.Errorf("x25519: a public key of %d bytes, want %d", len(pub), keySize)
	}
	curve := ecdh.X25519()
	key, err := curve.NewPrivateKey(priv[:])
	if err != nil {
		return nil, err
	}
	peer, err := curve.NewPublicKey(pub)
	if err != nil {
		return nil, err
	}
	shared, err := key.ECDH(peer)
	if err != nil {
		return nil, errLowOrder
	}
	if subtle.ConstantTimeCompare(shared, make([]byte, keySize)) == 1 {
		clear(shared)
		return nil, errLowOrder
	}
	return shared, nil
}

// deriveKey is the symmetric key of one sealing: HKDF-SHA256 over the shared secret, salted with both
// public keys so the key belongs to this pair of keys only.
func deriveKey(shared, ephemeral, recipient []byte) ([]byte, error) {
	if len(shared) != keySize || len(ephemeral) != keySize || len(recipient) != keySize {
		return nil, errors.New("hkdf: the shared secret and both public keys must be 32 bytes")
	}
	salt := make([]byte, 0, 2*keySize)
	salt = append(append(salt, ephemeral...), recipient...)
	return hkdf.Key(sha256.New, shared, salt, sealInfo, keySize)
}

// decodeExact decodes strict standard base64 (with padding, no stray characters) of exactly size bytes.
func decodeExact(s string, size, maxChars int) ([]byte, error) {
	raw, err := decodeLimited(s, maxChars)
	if err != nil {
		return nil, err
	}
	if len(raw) != size {
		return nil, fmt.Errorf("%d bytes, not %d", len(raw), size)
	}
	return raw, nil
}

// decodeLimited decodes canonical standard base64 of at most maxChars characters. Python's b64decode skips
// characters outside the alphabet; the server only ever sends canonical base64, so anything else is
// refused: Strict() refuses padding bits that are not zero, and line breaks, which even Strict() skips,
// are refused before it, so every box has exactly one spelling.
func decodeLimited(s string, maxChars int) ([]byte, error) {
	if len(s) > maxChars {
		return nil, fmt.Errorf("longer than %d characters", maxChars)
	}
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("not standard base64 (line break)")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, errors.New("not standard base64")
	}
	return raw, nil
}
