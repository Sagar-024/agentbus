package policy

import (
	"testing"
)

// Direct ⊇ Copy: a policy is within its own and every wider one,
// never a narrower one. A policy AgentBus does not know is within nothing,
// and nothing is within it.
func TestWithinOrdersThePresets(t *testing.T) {
	order := []string{Copy, Direct}
	for i, p := range order {
		for j, parent := range order {
			if got, want := Of(p).Within(Of(parent)), i <= j; got != want {
				t.Errorf("%s within %s: %v, want %v", p, parent, got, want)
			}
		}
		if Of(p).Within(Of("admin")) || Of("admin").Within(Of(p)) || Of("").Within(Of(p)) {
			t.Errorf("an unknown policy and %s: one is within the other", p)
		}
	}
}

// Sandbox, stored by a release before 0.7.4, reads as Copy: an agent or a job
// that names it works in a copy. No other word changes.
func TestStoredSandboxIsCopy(t *testing.T) {
	if Of("sandbox") != Of(Copy) {
		t.Errorf("sandbox is %+v, want %+v", Of("sandbox"), Of(Copy))
	}
	for _, m := range []string{Direct, Copy, "", "Sandbox", "admin"} {
		if StoredMode(m) != m {
			t.Errorf("%q reads as %q", m, StoredMode(m))
		}
	}
}
