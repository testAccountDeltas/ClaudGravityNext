package httpapi

import "testing"

// TestDisplayEffort proves AUDIT_MITM_FLOWS_2026-12-06.md's finding #2
// fix: an "auxiliary" request's logged/dashboard effort reflects the
// actually-resolved thinking budget, not whatever effort hint Claude
// Code's global session setting inherited into the background call —
// every other reqClass is untouched.
func TestDisplayEffort(t *testing.T) {
	cases := []struct {
		reqClass       string
		thinkingBudget int
		clientEffort   string
		want           string
	}{
		{"auxiliary", 2048, "medium", "low"},
		{"auxiliary", 0, "medium", ""},
		{"auxiliary", 0, "", ""},
		{"main", 0, "medium", "medium"},
		{"subagent", 8192, "high", "high"},
	}
	for _, c := range cases {
		if got := displayEffort(c.reqClass, c.thinkingBudget, c.clientEffort); got != c.want {
			t.Errorf("displayEffort(%q, %d, %q) = %q, want %q", c.reqClass, c.thinkingBudget, c.clientEffort, got, c.want)
		}
	}
}
