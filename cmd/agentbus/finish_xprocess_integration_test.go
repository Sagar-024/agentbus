//go:build integration

package main

// A runner started with -finish-within lets its turns finish when its service
// restarts (#845), across processes: control and a runner of their own, the
// runner sent SIGTERM as systemd sends it on a restart. (Before, SIGTERM
// stopped every turn of agentbus runner at once, failed with runner_stopped,
// while a restart of agentbus up left its built-in runner's turns running.)

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/runner"
	"github.com/staysup/agentbus/testwait"
)

// finishRunner is control and one runner with -finish-within, owning folder,
// whose fake agent marks that it ran and holds a turn prompted "first" until
// the file release exists.
type finishRunner struct {
	x       *xproc
	home    string
	folder  string
	mark    string
	release string
}

func startFinishRunner(t *testing.T, within string) *finishRunner {
	t.Helper()
	dir := t.TempDir()
	f := &finishRunner{folder: t.TempDir(), home: t.TempDir(),
		mark: filepath.Join(dir, "ran"), release: filepath.Join(dir, "release")}
	f.x = startServer(t, "claude")
	f.x.setAgentEnv("ABTEST_FAKE_STDOUT=done", "ABTEST_FAKE_MARK="+f.mark,
		"ABTEST_FAKE_WAIT_PROMPT=first", "ABTEST_FAKE_WAIT="+f.release)
	f.x.runnerArgs = []string{"-finish-within", within}
	f.x.startRunnerAt(f.x.base, "far", f.home, f.folder)
	return f
}

// turn sends a turn prompted prompt to the runner's machine.
func (f *finishRunner) turn(t *testing.T, prompt string) string {
	t.Helper()
	fs := f.x.folders()
	code, st := f.x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine,
		"prompt": prompt, "isolate": true})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("start: %d %+v", code, st)
	}
	return st.Turn
}

// running sends the turn prompted "first" and waits until its agent runs.
func (f *finishRunner) running(t *testing.T) string {
	t.Helper()
	turn := f.turn(t, "first")
	testwait.ForFile(f.mark)
	return turn
}

// term sends the runner SIGTERM and waits until it says it retires.
func (f *finishRunner) term(t *testing.T) {
	t.Helper()
	f.x.runnerCmd(t, "far").Process.Signal(syscall.SIGTERM)
	waitFor(t, "the runner retires on SIGTERM", func() bool {
		return strings.Contains(f.x.runnerLogOf("far"), "runner.retiring why=signal")
	})
}

// gone waits until the runner's process ended, and answers its exit code.
func (f *finishRunner) gone(t *testing.T) int {
	t.Helper()
	testwait.Recv2(t, "the runner to leave", f.x.runnerDone["far"])
	cmd := f.x.runnerCmd(t, "far")
	_ = cmd.Wait()
	return cmd.ProcessState.ExitCode()
}

// runnerCmd is the latest process of the runner name.
func (x *xproc) runnerCmd(t *testing.T, name string) *exec.Cmd {
	t.Helper()
	cmd := x.runnerCmds[name]
	if cmd == nil {
		t.Fatalf("no runner %s was started", name)
	}
	return cmd
}

// A restart of the runner's service lets its running turn finish: on SIGTERM
// the runner takes no more jobs, its turn ends on its own and its result
// reaches control, and it leaves. A turn sent meanwhile is not taken by it;
// the next runner, on the same machine, takes and runs it.
func TestXProcRunnerFinishesItsTurnOnSIGTERM(t *testing.T) {
	t.Parallel() // its own control, runner and data folders
	f := startFinishRunner(t, "3h")
	x := f.x
	first := f.running(t)
	f.term(t)
	// Sent once the runner retired: its takes have ended, so it is queued.
	second := f.turn(t, "second")
	if err := os.WriteFile(f.release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := f.gone(t); code != 0 {
		t.Errorf("the runner exited %d, want 0", code)
	}
	// Read once the runner is gone: all of its stderr is collected then.
	if !strings.Contains(x.logText(), finishingLine(3*time.Hour)) {
		t.Error("the runner did not say it lets its turn finish")
	}
	if state, why := x.turnOf(first); state != "completed" {
		t.Fatalf("the running turn ended %s (%s), want completed", state, why)
	}
	if state, _ := x.turnOf(second); state != "submitted" {
		t.Fatalf("the turn sent while the runner finished is %s, want submitted (queued)", state)
	}
	if n := x.attemptsOf(second); n != 0 {
		t.Fatalf("the retiring runner took the turn sent meanwhile: %d attempts", n)
	}
	x.runRunnerAt(x.base, "far", f.home, f.folder)
	if state, why := waitEndedState(t, x, second); state != "completed" {
		t.Fatalf("the queued turn ended %s (%s) on the next runner, want completed", state, why)
	}
	if n := x.attemptsOf(second); n != 1 {
		t.Fatalf("the queued turn has %d attempts, want 1, on the next runner", n)
	}
}

// At -finish-within the runner stops the turns still running, as a stop
// always did: failed, runner_stopped, recorded on control before it leaves.
// The turn is held until the test releases it, which it never does, so only
// the limit ends it.
func TestXProcRunnerStopsItsTurnsAtTheFinishLimit(t *testing.T) {
	t.Parallel() // its own control, runner and data folders
	f := startFinishRunner(t, "1ms")
	x := f.x
	first := f.running(t)
	f.term(t)
	if code := f.gone(t); code != 0 {
		t.Errorf("the runner exited %d, want 0", code)
	}
	if !strings.Contains(x.runnerLogOf("far"), "runner.finish_stopped why=limit running=1") {
		t.Error("the runner did not log that its limit stopped the turn")
	}
	if state, why := x.turnOf(first); state != "failed" {
		t.Fatalf("the turn ended %s (%s), want failed", state, why)
	}
	if reason := x.jobReasonOf(first); reason != runner.ReasonRunnerStopped {
		t.Fatalf("the turn's job ended %q, want %q", reason, runner.ReasonRunnerStopped)
	}
}

// A second SIGTERM stops the turns at once, as a runner without
// -finish-within does on the first.
func TestXProcRunnerStopsItsTurnsOnASecondSIGTERM(t *testing.T) {
	t.Parallel() // its own control, runner and data folders
	f := startFinishRunner(t, "3h")
	x := f.x
	first := f.running(t)
	f.term(t)
	x.runnerCmd(t, "far").Process.Signal(syscall.SIGTERM)
	f.gone(t)
	if !strings.Contains(x.runnerLogOf("far"), "runner.finish_stopped why=signal running=1") {
		t.Error("the runner did not log that a signal stopped the turn")
	}
	if reason := x.jobReasonOf(first); reason != runner.ReasonRunnerStopped {
		t.Fatalf("the turn's job ended %q, want %q", reason, runner.ReasonRunnerStopped)
	}
}

// A runner with -finish-within and no job leaves at once on SIGTERM: the
// test would wait out the 3 hours, to the binary's timeout, if it did not.
// What it says names no count of jobs, which a take answered as it retires
// could make wrong (CodeRabbit on #856: it said "no job is running").
func TestXProcRunnerWithNoTurnLeavesAtOnceOnSIGTERM(t *testing.T) {
	t.Parallel() // its own control, runner and data folders
	f := startFinishRunner(t, "3h")
	f.term(t)
	if code := f.gone(t); code != 0 {
		t.Errorf("the runner exited %d, want 0", code)
	}
	// Read once the runner is gone: all of its stderr is collected then.
	if log := f.x.logText(); !strings.Contains(log, finishingLine(3*time.Hour)) || strings.Contains(log, "no job is running") {
		t.Error("the runner did not say it takes no more jobs, or claimed a count of none")
	}
}
