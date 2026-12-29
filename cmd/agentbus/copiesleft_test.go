package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// leftMachines reports one machine by name and one folder on it.
type leftMachines struct{}

func (leftMachines) Runners(string) ([]queue.Runner, error) {
	return []queue.Runner{{ID: "con_0123456789abcdef", Name: "laptop"}}, nil
}

func (leftMachines) Folders(string) ([]queue.RunnerFolder, error) {
	return []queue.RunnerFolder{{Ref: "fld_000000000000000a", Name: "app", Machine: "con_0123456789abcdef"}}, nil
}

// At its start control says, once, in its output and its log, which copies
// hold work not applied yet (workspace, sessions, folder, machine: no file and
// nothing of its contents) and which agents are still saved in Copy mode. A
// copy whose work is applied, one closed, one made from another's, and a
// direct workspace are not listed. Nothing is changed by saying it.
func TestControlSaysWhatCopyLeft(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Now().UTC()
	n := 0
	add := func(e event.Event) {
		t.Helper()
		n++
		e.ID, e.Time = fmt.Sprintf("evt_%d", n), now
		if _, _, err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	yes, no := true, false
	// work: a copy with a turn's changes not applied, in two sessions.
	// applied: its turn's changes applied. closed: put away. fork: made from
	// another's copy. direct: the folder as it is.
	for _, w := range []struct {
		id      string
		sandbox *bool
		from    *event.WorkspaceFrom
	}{{"ws_work", &yes, nil}, {"ws_applied", &yes, nil}, {"ws_closed", &yes, nil}, {"ws_fork", &yes, &event.WorkspaceFrom{Workspace: "ws_work", Checkpoint: "base"}}, {"ws_direct", &no, nil}} {
		mode := store.ModeCopy
		if !*w.sandbox {
			mode = store.ModeDirect
		}
		add(event.Event{Kind: event.WorkspaceCreated, Workspace: w.id, FolderRef: "fld_000000000000000a", Machine: "con_0123456789abcdef", Sandbox: w.sandbox, Mode: mode, MadeFrom: w.from})
		s := "s_" + strings.TrimPrefix(w.id, "ws_")
		add(event.Event{Kind: event.SessionCreated, Session: s, Workspace: w.id})
		add(event.Event{Kind: event.TurnStarted, Session: s, Turn: "t_" + s, Workspace: w.id, Text: "a secret plan in a prompt"})
		add(event.Event{Kind: event.TurnChanged, Session: s, Turn: "t_" + s, Workspace: w.id, Changeset: "cs_" + s, Checkpoint: "cp_" + s})
	}
	add(event.Event{Kind: event.SessionCreated, Session: "s_work2", Workspace: "ws_work"})
	add(event.Event{Kind: event.WorkspaceApplied, Workspace: "ws_applied", Turn: "t_s_applied", Applied: &event.Applied{Result: "applied", To: "cs_s_applied"}})
	add(event.Event{Kind: event.WorkspaceClosed, Workspace: "ws_closed"})
	saved := []agents.Agent{{ID: "a_copier", Name: "Copier", Mode: settings.ModeCopy}, {ID: "a_lead", Name: "Lead", Mode: settings.ModeDirect}}

	var said, logged []string
	before := st.Last()
	sayCopiesLeft(st, leftMachines{}, saved,
		func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) },
		func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
	want := []string{
		copiesLeftHead,
		copiesLeftCopies,
		`  workspace ws_work, session s_work, s_work2, folder "app" (fld_000000000000000a), machine "laptop" (con_0123456789abcdef)`,
		copiesLeftAgents,
		`  agent "Copier" (a_copier)`,
	}
	if strings.Join(said, "\n") != strings.Join(want, "\n") {
		t.Fatalf("said:\n%s\nwant:\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
	if len(logged) != len(want) {
		t.Fatalf("logged %d lines, want %d: %q", len(logged), len(want), logged)
	}
	for i, l := range logged {
		if l != "copies.left "+strings.TrimSpace(want[i]) {
			t.Errorf("log line %d: %q", i, l)
		}
	}
	for _, l := range append(said, logged...) {
		if strings.Contains(l, "secret plan") || strings.Contains(l, "cs_") {
			t.Errorf("a line names what the copy holds: %q", l)
		}
	}
	if st.Last() != before {
		t.Error("saying it wrote to the record")
	}

	// With nothing left, it says nothing.
	said, logged = nil, nil
	empty, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { empty.Close() })
	sayCopiesLeft(empty, nil, saved[1:],
		func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) },
		func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
	if len(said) != 0 || len(logged) != 0 {
		t.Fatalf("with nothing left it said %q and logged %q", said, logged)
	}
}
