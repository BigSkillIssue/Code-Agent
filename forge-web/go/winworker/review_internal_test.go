package winworker

// UW08 review round 1, fixes 1 and 7 on the package's own helpers: readTail never returns what a link swapped
// in points to (Open, then Stat of the open file and os.SameFile against the Lstat), and badPart knows the
// device names Windows reserves besides CON, PRN, AUX, NUL, COM0-9 and LPT0-9.

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadTailNeverFollowsALink(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	os.WriteFile(secret, []byte("TOKEN=s3cr3t"), 0o600)
	out := filepath.Join(dir, "x.out")
	if err := os.Symlink(secret, out); err != nil {
		t.Skipf("this machine makes no symbolic links: %v", err)
	}
	if text, err := readTail(out, 1000); err == nil || strings.Contains(text, "s3cr3t") {
		t.Errorf("readTail of a link = %q, %v; want it refused", text, err)
	}
	os.Remove(out)
	os.WriteFile(out, []byte("harmless"), 0o644)
	if text, err := readTail(out, 1000); err != nil || !strings.Contains(text, "harmless") {
		t.Errorf("readTail of a plain file = %q, %v", text, err)
	}
	// the sandbox swaps the file for a link between the check and the read, again and again
	var stop atomic.Bool
	var swapping sync.WaitGroup
	swapping.Add(1)
	go func() {
		defer swapping.Done()
		for !stop.Load() {
			os.Remove(out)
			os.WriteFile(out, []byte("harmless"), 0o644)
			os.Remove(out)
			os.Symlink(secret, out)
		}
	}()
	leaked, tries := 0, 0
	for began := time.Now(); time.Since(began) < 3*time.Second; tries++ {
		if text, err := readTail(out, 1000); err == nil && strings.Contains(text, "s3cr3t") {
			leaked++
		}
	}
	stop.Store(true)
	swapping.Wait()
	if leaked > 0 {
		t.Errorf("readTail returned the link's target %d times in %d reads", leaked, tries)
	}
}

func TestBadPartKnowsAllReservedNames(t *testing.T) {
	reserved := []string{"COM\u00b9", "COM\u00b2", "COM\u00b3", "LPT\u00b9", "LPT\u00b2", "LPT\u00b3",
		"com\u00b9", "Lpt\u00b2.txt", "COM\u00b3.tar.gz", "CONIN$", "CONOUT$", "conin$", "ConOut$.log",
		"CON", "nul.txt", "COM0", "lpt9.dll"}
	for _, part := range reserved {
		if !badPart(part) {
			t.Errorf("badPart(%q) = false, want it reserved", part)
		}
	}
	for _, part := range []string{"COM10", "CONIN", "CONOUT", "CONINx$", "COM\u00b4", "LPT\u2074", "Shop.dll", "CONSOLE.txt"} {
		if badPart(part) {
			t.Errorf("badPart(%q) = true, want it allowed", part)
		}
	}
}
