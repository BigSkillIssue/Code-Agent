//go:build windows

package winworker_test

import "testing"

// TestJobObjectEndsTheGrandchild: on Windows the time limit ends the process tree through a job object
// (decision 6): the grandchild, which also holds the output pipe, stops beating and Run returns.
func TestJobObjectEndsTheGrandchild(t *testing.T) {
	treeTimeout(t)
}
