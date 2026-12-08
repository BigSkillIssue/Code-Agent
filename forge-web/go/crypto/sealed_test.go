package crypto

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/iotest"
)

// lowOrderPoints are X25519 public keys whose shared secret is all zeros (or that reduce to such a point);
// cryptography 50 (OpenSSL) refuses every one of them with "Error computing shared key".
var lowOrderPoints = map[string]string{
	"0":               "0000000000000000000000000000000000000000000000000000000000000000",
	"1":               "0100000000000000000000000000000000000000000000000000000000000000",
	"order 8 (a)":     "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
	"order 8 (b)":     "5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
	"p-1":             "ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"p":               "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"p+1":             "eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"0, high bit set": "0000000000000000000000000000000000000000000000000000000000000080",
	"1, high bit set": "0100000000000000000000000000000000000000000000000000000000000080",
	"a, high bit set": "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b880",
}

func TestPublicKeysMatchTheVectors(t *testing.T) {
	v := loadSealed(t)
	for _, c := range []struct{ priv, pub string }{
		{v.RecipientPrivateHex, v.RecipientPublicB64},
		{v.EphemeralPrivateHex, v.EphemeralPublicB64},
	} {
		pub, err := PublicKey(key32(t, c.priv))
		if err != nil {
			t.Fatalf("PublicKey: %v", err)
		}
		if got := b64(pub[:]); got != c.pub {
			t.Errorf("PublicKey(%s…) = %s, want %s", c.priv[:8], got, c.pub)
		}
	}
}

func TestGenerateKeyReadsExactly32Bytes(t *testing.T) {
	v := loadSealed(t)
	want := unhex(t, v.RecipientPrivateHex)
	r := exactReader(want)
	got, err := GenerateKey(r)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if !bytes.Equal(got[:], want) {
		t.Errorf("GenerateKey = %x, want the 32 bytes read: %x", got, want)
	}
	assertConsumed(t, r)
	for name, r := range map[string]*bytes.Reader{"empty": exactReader(), "31 bytes": exactReader(want[:31])} {
		noPanic(t, name, func() {
			if _, err := GenerateKey(r); err == nil {
				t.Errorf("GenerateKey with %s of randomness: no error", name)
			}
		})
	}
	if _, err := GenerateKey(iotest.ErrReader(errors.New("no entropy"))); err == nil {
		t.Errorf("GenerateKey with a failing reader: no error")
	}
}

func TestSharedSecretAndKeyMatchTheVectors(t *testing.T) {
	v := loadSealed(t)
	recipient, ephemeral := key32(t, v.RecipientPrivateHex), key32(t, v.EphemeralPrivateHex)
	ephPub, recPub := mustB64(t, v.EphemeralPublicB64), mustB64(t, v.RecipientPublicB64)
	for _, c := range v.Generate {
		for name, got := range map[string]func() ([]byte, error){
			"recipient side": func() ([]byte, error) { return sharedSecret(recipient, ephPub) },
			"sender side":    func() ([]byte, error) { return sharedSecret(ephemeral, recPub) },
		} {
			shared, err := got()
			if err != nil {
				t.Fatalf("sharedSecret (%s): %v", name, err)
			}
			if hex.EncodeToString(shared) != c.SharedSecretHex {
				t.Errorf("sharedSecret (%s) = %x, want %s", name, shared, c.SharedSecretHex)
			}
		}
		key, err := deriveKey(unhex(t, c.SharedSecretHex), ephPub, recPub)
		if err != nil {
			t.Fatalf("deriveKey: %v", err)
		}
		if hex.EncodeToString(key) != c.KeyHex {
			t.Errorf("deriveKey = %x, want %s", key, c.KeyHex)
		}
	}
}

// TestSealMatchesTheVectors: with the one-time key and the nonce of the vector, Seal gives the recorded box.
func TestSealMatchesTheVectors(t *testing.T) {
	v := loadSealed(t)
	for _, c := range v.Generate {
		r := exactReader(unhex(t, v.EphemeralPrivateHex), unhex(t, c.NonceHex))
		box, err := Seal(v.RecipientPublicB64, []byte(c.PlaintextUTF8), r)
		if err != nil {
			t.Fatalf("Seal(%q): %v", c.PlaintextUTF8, err)
		}
		if box != c.Box {
			t.Errorf("Seal(%q) = %+v, want %+v", c.PlaintextUTF8, box, c.Box)
		}
		if box.Ephemeral != v.EphemeralPublicB64 {
			t.Errorf("box.Ephemeral = %s, want the one-time public key %s", box.Ephemeral, v.EphemeralPublicB64)
		}
		assertConsumed(t, r)
	}
}

// TestSealedVectorsOpenWithTheHostKey ports test_sealed_vectors_open_with_the_host_key.
func TestSealedVectorsOpenWithTheHostKey(t *testing.T) {
	v := loadSealed(t)
	priv := key32(t, v.RecipientPrivateHex)
	for _, c := range v.Generate {
		got, err := Open(priv, c.Box)
		if err != nil {
			t.Fatalf("Open(%q): %v", c.PlaintextUTF8, err)
		}
		if string(got) != c.PlaintextUTF8 {
			t.Errorf("Open = %q, want %q", got, c.PlaintextUTF8)
		}
	}
	errs := map[string]bool{}
	for _, c := range v.Reject {
		errs[c.Error] = true
		noPanic(t, c.Why, func() {
			got, err := Open(priv, c.Box)
			if !errors.Is(err, ErrSealed) {
				t.Errorf("%s: Open = (%q, %v), want ErrSealed", c.Why, got, err)
			}
			assertNoSecret(t, err, priv[:], mustHex(c0(v).SharedSecretHex), mustHex(c0(v).KeyHex),
				[]byte(c0(v).PlaintextUTF8))
		})
	}
	if len(errs) != 2 || !errs["InvalidTag"] || !errs["ValueError"] {
		t.Errorf("reject error classes = %v, want InvalidTag and ValueError", errs)
	}
}

func TestOpenRefusesOtherBrokenBoxes(t *testing.T) {
	v := loadSealed(t)
	priv, good := key32(t, v.RecipientPrivateHex), c0(v).Box
	flipNonce := mustB64(t, good.Nonce)
	flipNonce[0] ^= 1
	// Base64 is strict (orchestrator decision): a space or the URL alphabet is refused, where Python's
	// b64decode would skip the stray bytes. Line breaks and non-canonical padding bits: see
	// TestOpenRefusesNonCanonicalBase64.
	cases := map[string]struct {
		priv [32]byte
		box  Box
	}{
		"another host key":           {key32(t, v.EphemeralPrivateHex), good},
		"nonce changed":              {priv, Box{good.Ephemeral, b64(flipNonce), good.Sealed}},
		"nonce of 13 bytes":          {priv, Box{good.Ephemeral, b64(make([]byte, 13)), good.Sealed}},
		"ephemeral of 33 bytes":      {priv, Box{b64(make([]byte, 33)), good.Nonce, good.Sealed}},
		"empty box":                  {priv, Box{}},
		"ephemeral not base64":       {priv, Box{"not base64!", good.Nonce, good.Sealed}},
		"ephemeral without padding":  {priv, Box{strings.TrimRight(good.Ephemeral, "="), good.Nonce, good.Sealed}},
		"sealed with a space":        {priv, Box{good.Ephemeral, good.Nonce, good.Sealed[:8] + " " + good.Sealed[8:]}},
		"sealed in the URL alphabet": {priv, Box{good.Ephemeral, good.Nonce, urlAlphabet(good.Sealed)}},
	}
	if urlAlphabet(good.Sealed) == good.Sealed {
		t.Fatal("vector box has no + or /; the URL alphabet case would not test anything")
	}
	for name, c := range cases {
		noPanic(t, name, func() {
			got, err := Open(c.priv, c.box)
			if !errors.Is(err, ErrSealed) {
				t.Errorf("%s: Open = (%q, %v), want ErrSealed", name, got, err)
			}
			assertNoSecret(t, err, c.priv[:], []byte(c0(v).PlaintextUTF8))
		})
	}
}

// TestLowOrderPointsAreRefused: an ephemeral key (or a recipient) of low order would give an all-zero
// shared secret, and with it a key anyone can compute.
func TestLowOrderPointsAreRefused(t *testing.T) {
	v := loadSealed(t)
	priv, good := key32(t, v.RecipientPrivateHex), c0(v).Box
	for name, point := range lowOrderPoints {
		raw := mustHex(point)
		noPanic(t, name, func() {
			if shared, err := sharedSecret(priv, raw); err == nil {
				t.Errorf("sharedSecret with low-order point %s = %x, want an error", name, shared)
			}
			if _, err := Open(priv, Box{b64(raw), good.Nonce, good.Sealed}); !errors.Is(err, ErrSealed) {
				t.Errorf("Open with low-order ephemeral %s: %v, want ErrSealed", name, err)
			}
			r := exactReader(unhex(t, v.EphemeralPrivateHex), unhex(t, c0(v).NonceHex))
			if box, err := Seal(b64(raw), []byte("secret"), r); err == nil {
				t.Errorf("Seal to low-order recipient %s = %+v, want an error", name, box)
			}
		})
	}
}

func TestSealRefusesBadRecipientsAndRandomness(t *testing.T) {
	v := loadSealed(t)
	eph, nonce := unhex(t, v.EphemeralPrivateHex), unhex(t, c0(v).NonceHex)
	recipients := map[string]string{
		"not base64":         "not base64!",
		"31 bytes":           b64(make([]byte, 31)),
		"33 bytes":           b64(make([]byte, 33)),
		"empty":              "",
		"missing padding":    strings.TrimRight(v.RecipientPublicB64, "="),
		"all zeros, 32 byte": b64(make([]byte, 32)),
	}
	for name, recipient := range recipients {
		noPanic(t, name, func() {
			box, err := Seal(recipient, []byte("secret"), exactReader(eph, nonce))
			if err == nil {
				t.Errorf("Seal to recipient %s = %+v, want an error", name, box)
			}
			assertNoSecret(t, err, eph)
		})
	}
	randoms := map[string]func() *bytes.Reader{
		"no randomness":        func() *bytes.Reader { return exactReader() },
		"only the key":         func() *bytes.Reader { return exactReader(eph) },
		"key and half a nonce": func() *bytes.Reader { return exactReader(eph, nonce[:6]) },
	}
	for name, r := range randoms {
		noPanic(t, name, func() {
			if box, err := Seal(v.RecipientPublicB64, []byte("secret"), r()); err == nil {
				t.Errorf("Seal with %s = %+v, want an error", name, box)
			}
		})
	}
	if _, err := Seal(v.RecipientPublicB64, []byte("secret"), iotest.ErrReader(errors.New("no entropy"))); err == nil {
		t.Errorf("Seal with a failing reader: no error")
	}
}

// TestSealRoundTripsWithRealRandomness: a fresh host key, real randomness, then only that key opens the box.
func TestSealRoundTripsWithRealRandomness(t *testing.T) {
	priv, err := GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := PublicKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	other, err := GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	big := make([]byte, 100_000)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, []byte(`{"BACKUP_KEY": "c2VjcmV0"}`), big} {
		first, err := Seal(b64(pub[:]), data, rand.Reader)
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}
		second, err := Seal(b64(pub[:]), data, rand.Reader)
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}
		if first.Ephemeral == second.Ephemeral || first.Nonce == second.Nonce || first.Sealed == second.Sealed {
			t.Errorf("two sealings of the same data share a one-time key, nonce or ciphertext")
		}
		for _, box := range []Box{first, second} {
			got, err := Open(priv, box)
			if err != nil || !bytes.Equal(got, data) {
				t.Errorf("Open after Seal of %d bytes = (%d bytes, %v)", len(data), len(got), err)
			}
			if _, err := Open(other, box); !errors.Is(err, ErrSealed) {
				t.Errorf("Open with another key: %v, want ErrSealed", err)
			}
		}
		if len(data) >= 8 && strings.Contains(first.Sealed, b64(data)[:8]) {
			t.Errorf("the sealed box shows the plaintext")
		}
	}
}

// c0 is the first generate case, whose box the broken-box tests start from.
func c0(v sealedVectors) sealedCase { return v.Generate[0] }

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("bad base64 in vectors: %v", err)
	}
	return b
}

func urlAlphabet(s string) string {
	return strings.NewReplacer("+", "-", "/", "_").Replace(s)
}

// nonCanonical sets the lowest unused bit of the last base64 character before the padding, so the lenient
// decoder still gives the same bytes; ok is false when the encoding has no unused bits (no padding).
func nonCanonical(s string) (string, bool) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	trimmed := strings.TrimRight(s, "=")
	if trimmed == s || trimmed == "" {
		return s, false
	}
	last := strings.IndexByte(alphabet, trimmed[len(trimmed)-1])
	return trimmed[:len(trimmed)-1] + string(alphabet[last|1]) + s[len(trimmed):], last&1 == 0
}

// TestOpenRefusesNonCanonicalBase64 (security review): a box field is accepted in exactly one spelling, so
// no two different boxes open to the same secret; line breaks inside a field are refused as well.
func TestOpenRefusesNonCanonicalBase64(t *testing.T) {
	v := loadSealed(t)
	priv := key32(t, v.RecipientPrivateHex)
	cases := map[string]Box{}
	for i, c := range v.Generate {
		good := c.Box
		fields := map[string]func(Box, string) Box{
			"ephemeral": func(b Box, s string) Box { b.Ephemeral = s; return b },
			"nonce":     func(b Box, s string) Box { b.Nonce = s; return b },
			"sealed":    func(b Box, s string) Box { b.Sealed = s; return b },
		}
		values := map[string]string{"ephemeral": good.Ephemeral, "nonce": good.Nonce, "sealed": good.Sealed}
		for field, set := range fields {
			value := values[field]
			if odd, ok := nonCanonical(value); ok {
				lenient, err := base64.StdEncoding.DecodeString(odd)
				if err != nil || !bytes.Equal(lenient, mustB64(t, value)) {
					t.Fatalf("case %d %s: %q is not the same bytes as %q to the lenient decoder", i, field, odd, value)
				}
				cases[fmt.Sprintf("case %d: %s with non-canonical padding bits", i, field)] = set(good, odd)
			}
			if len(value) >= 8 {
				cases[fmt.Sprintf("case %d: %s with CRLF inside", i, field)] = set(good, value[:4]+"\r\n"+value[4:])
				cases[fmt.Sprintf("case %d: %s with a trailing LF", i, field)] = set(good, value+"\n")
			}
		}
	}
	if !hasKey(cases, "case 0: ephemeral with non-canonical padding bits") ||
		!hasKey(cases, "case 2: sealed with non-canonical padding bits") {
		t.Fatalf("the vectors no longer give non-canonical cases for ephemeral and the empty sealed box")
	}
	for name, box := range cases {
		noPanic(t, name, func() {
			got, err := Open(priv, box)
			if !errors.Is(err, ErrSealed) {
				t.Errorf("%s: Open = (%q, %v), want ErrSealed", name, got, err)
			}
		})
	}
}

func hasKey(m map[string]Box, k string) bool { _, ok := m[k]; return ok }

// TestSealKeepsWithinTheBoxLimit (security review): SealedSecrets.sealed holds at most 200000 base64
// characters, that is 150000 bytes of ciphertext and 149984 bytes of plaintext. One byte more is an error.
func TestSealKeepsWithinTheBoxLimit(t *testing.T) {
	const maxPlain = 200_000/4*3 - TagSize
	priv, err := GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := PublicKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, maxPlain+1)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	box, err := Seal(b64(pub[:]), data[:maxPlain], rand.Reader)
	if err != nil {
		t.Fatalf("Seal of %d bytes (the maximum): %v", maxPlain, err)
	}
	if len(box.Sealed) != 200_000 {
		t.Errorf("sealed box of the maximum has %d base64 characters, want 200000", len(box.Sealed))
	}
	if got, err := Open(priv, box); err != nil || !bytes.Equal(got, data[:maxPlain]) {
		t.Errorf("Open of the maximum = (%d bytes, %v)", len(got), err)
	}
	noPanic(t, "one byte over", func() {
		if box, err := Seal(b64(pub[:]), data, rand.Reader); err == nil {
			t.Errorf("Seal of %d bytes gave a box of %d characters, want an error", len(data), len(box.Sealed))
		}
	})
}
