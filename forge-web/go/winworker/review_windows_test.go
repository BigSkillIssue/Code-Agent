//go:build windows

package winworker_test

import "testing"

// TestActAndCloseRefuseAJunctionedControlFolder: fix 2 of review round 1 with a junction, which Lstat does not
// call a symbolic link.
func TestActAndCloseRefuseAJunctionedControlFolder(t *testing.T) {
	linkedControl(t, func(target, at string) { junction(t, at, target) })
}
