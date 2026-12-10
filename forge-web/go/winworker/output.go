package winworker

import (
	"bytes"
	"strings"
	"sync"
	"unicode/utf8"
)

// utf8BOM starts the files PowerShell 5.1 writes as UTF-8, and the scripts it must read as UTF-8.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// decodeReplacing reads bytes as Python's decode("utf-8", "replace") does: one U+FFFD for each maximal
// ill-formed subsequence (Unicode's "best practice"), so a cut multi-byte character gives one U+FFFD and
// each stray byte its own. strings.ToValidUTF8 would merge a run of bad bytes into one.
func decodeReplacing(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var b strings.Builder
	b.Grow(len(data))
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		if r != utf8.RuneError || size > 1 {
			b.Write(data[i : i+size])
			i += size
			continue
		}
		b.WriteRune(utf8.RuneError)
		i += badPrefix(data[i:])
	}
	return b.String()
}

// badPrefix is the length of the maximal ill-formed subsequence at the start of data: the lead byte and the
// continuation bytes that still fit it.
func badPrefix(data []byte) int {
	lead := data[0]
	var need int
	low, high := byte(0x80), byte(0xBF) // the range of the second byte
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		need = 2
	case lead == 0xE0:
		need, low = 3, 0xA0
	case lead == 0xED:
		need, high = 3, 0x9F
	case lead >= 0xE1 && lead <= 0xEF:
		need = 3
	case lead == 0xF0:
		need, low = 4, 0x90
	case lead == 0xF4:
		need, high = 4, 0x8F
	case lead >= 0xF1 && lead <= 0xF3:
		need = 4
	default:
		return 1
	}
	n := 1
	for n < need && n < len(data) {
		c := data[n]
		if n == 1 && (c < low || c > high) || n > 1 && (c < 0x80 || c > 0xBF) {
			break
		}
		n++
	}
	return n
}

// lastRunes is the end of s, at most n characters (Python's s[-n:]).
func lastRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s)
	for count := 0; count < n && i > 0; count++ {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
	}
	return s[i:]
}

// firstRunes is the start of s, at most n characters (Python's s[:n]).
func firstRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

// Tail is the end of a command's output that a result carries: its last TailChars characters.
func Tail(output string) string {
	return lastRunes(output, TailChars)
}

// tailBytes is how many bytes keep MaxOutput characters: four per character at most, and three more for a
// character cut at the front.
const tailBytes = 4*MaxOutput + 3

// ring keeps the last bytes written to it, so a command that writes without end cannot fill the worker's
// memory; stdout and stderr share one, which keeps their order.
type ring struct {
	mu      sync.Mutex
	data    []byte
	keep    int
	dropped bool
}

func newRing(keep int) *ring {
	return &ring{keep: keep}
}

// Write keeps p, dropping what lies more than keep bytes back.
func (r *ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) >= r.keep {
		r.data = append(r.data[:0], p[len(p)-r.keep:]...)
		r.dropped = true
		return len(p), nil
	}
	r.data = append(r.data, p...)
	if len(r.data) > 2*r.keep { // compact now and then, not on every write
		r.data = append(r.data[:0], r.data[len(r.data)-r.keep:]...)
		r.dropped = true
	}
	return len(p), nil
}

// text is the kept output as text: its last MaxOutput characters.
func (r *ring) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	data := r.data
	dropped := r.dropped
	if len(data) > r.keep {
		data, dropped = data[len(data)-r.keep:], true
	}
	return outputText(data, dropped)
}

// outputText decodes a command's output and keeps its last MaxOutput characters. When its front was dropped,
// the continuation bytes of a character cut there go too, so the cut does not show as U+FFFD.
func outputText(data []byte, cut bool) string {
	for i := 0; cut && i < 3 && len(data) > 0 && data[0]&0xC0 == 0x80; i++ {
		data = data[1:]
	}
	return lastRunes(decodeReplacing(data), MaxOutput)
}

// withoutBOM is data without the UTF-8 BOM PowerShell 5.1 puts in front (Python's "utf-8-sig").
func withoutBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, utf8BOM)
}
