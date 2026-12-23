package httpembed

import "testing"

// TestSplitByRuneBudget_NonPositiveMaxRunesReturnsUnchanged and
// TestSplitByRuneBudget_AlreadyFitsReturnsUnchanged exercise
// splitByRuneBudget's two defensive early returns directly: chunkText (the
// package's only real caller) only ever invokes it with a word already
// confirmed over budget, so these guards are otherwise unreachable from any
// exported entry point. An internal test (package httpembed, not
// httpembed_test) is required since splitByRuneBudget is unexported.
func TestSplitByRuneBudget_NonPositiveMaxRunesReturnsUnchanged(t *testing.T) {
	for _, maxRunes := range []int{0, -1} {
		got := splitByRuneBudget("hello", maxRunes)
		if len(got) != 1 || got[0] != "hello" {
			t.Errorf("splitByRuneBudget(%q, %d) = %v, want unchanged single-element slice", "hello", maxRunes, got)
		}
	}
}

func TestSplitByRuneBudget_AlreadyFitsReturnsUnchanged(t *testing.T) {
	got := splitByRuneBudget("hi", 5)
	if len(got) != 1 || got[0] != "hi" {
		t.Errorf("splitByRuneBudget(%q, 5) = %v, want unchanged single-element slice", "hi", got)
	}
}
