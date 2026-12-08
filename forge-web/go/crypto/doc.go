// Package crypto implements sealed secrets and the FBK1 backup format byte for byte like the Python
// server, checked against the test vectors in forge-web/contracts/vectors.
//
// Sealed secrets (sealed.json): the server seals a release's secrets to one host's X25519 key. A box holds
// a one-time public key, a 12-byte nonce and the ChaCha20-Poly1305 ciphertext; the key is HKDF-SHA256 over
// the X25519 shared secret, salted with both public keys, with the info "forge-hostworker secrets v1".
// Open is what the host worker needs; Seal exists for tests and for checking the server's boxes.
//
// FBK1 (fbk1.json): app backups, encrypted in chunks so neither a cut-off nor a reordered file opens. See
// fbk1.go for the layout.
//
// Rules this package keeps, because its errors travel to the server and its inputs come from the network:
// lengths and base64 (canonical: standard alphabet, padding, zero padding bits, no line breaks) are checked before any cipher sees an input,
// so broken input is an error and never a panic; no error text holds a key, a shared secret or plaintext;
// all randomness comes from a reader the caller passes (crypto/rand.Reader outside tests), and no nonce
// can be passed in. Shared secrets and derived keys are wiped after use, best effort only: Go may have
// copied them, and the AEAD keeps its own copy of the key.
//
// The package is named crypto like the standard library's; callers import it under an alias.
package crypto
