package runner

import (
	"context"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// A runner that may retire (Config.Retire, as agentbus runner -finish-within
// sets it) still waits for control when control does not answer at its
// start, as every runner does: only up's built-in runner (LeaveWhenAway)
// gives up at once, since up may be gone (#845: retiring and leaving when
// away were one setting, Retire).
func TestRetiringRunnerStillWaitsForControlAtItsStart(t *testing.T) {
	retire := make(chan struct{})
	waits := &Runner{cfg: Config{Retire: retire, Logf: t.Logf}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- waits.waitDown(ctx, 0) }()
	testwait.Until(t, "the runner waits for control", func() bool {
		waits.down.mu.Lock()
		defer waits.down.mu.Unlock()
		return waits.down.delay > 0
	})
	cancel()
	if testwait.Recv(t, "the wait to end with the runner's stop", done) {
		t.Fatal("waitDown said it waited all of its wait, though the runner stopped")
	}

	leaves := &Runner{cfg: Config{Retire: retire, LeaveWhenAway: true, Logf: t.Logf}}
	if leaves.waitDown(context.Background(), 0) {
		t.Fatal("up's built-in runner waited for a control that did not answer at its start")
	}
	if leaves.down.delay != 0 {
		t.Fatal("up's built-in runner counted a retry it does not make")
	}
}
