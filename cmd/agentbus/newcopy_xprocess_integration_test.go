//go:build integration

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// contextOpen is the first line of a piece of a turn's context (package notice).
const contextOpen = "[AgentBus notice: context, from AgentBus]\n\n"

// Seen live 2026-12-23: a session made a file in its copy, was archived, and
// a message brought it back in a new copy; the agent, not told, said the file
// was still there. Copy is retired (0.7.7): with control and a runner of its
// own, a turn after the archive, or after a close of the workspace, makes no
// new copy. It ends failed with the words, and the person's folder is as it
// was. A turn in the same copy runs as before.
func TestXProcTurnInANewCopyIsTold(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, streamedReply)
	}))
	t.Cleanup(upstream.Close)
	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + upstream.URL}, "claude")
	x.setAgentEnv("ABTEST_FAKE_BODY="+noteXCases()[0].first, "ABTEST_FAKE_WRITE=note.txt=made by the turn\n", "ABTEST_FAKE_WRITE_PROMPT=one")
	r := addLifeRunner(t, x, "far")
	r.start()

	code, one := x.startTurnX(map[string]any{"folder": r.folder, "agent": "claude", "prompt": "one", "mode": "copy"})
	if code/100 != 2 {
		t.Fatalf("turn one: %d %+v", code, one)
	}
	x.waitTurnEnd(one.Turn, "completed")
	ws := workspaceOf(t, x, one.Session)
	note := filepath.Join(r.root, "work", "copies", ws, "note.txt")
	if _, err := os.Stat(r.reach(t, note)); err != nil {
		t.Fatalf("turn one's file in its copy: %v", err)
	}
	x.waitTurnEnd(lifeTurn(t, x, one.Session, "claude", "same copy").Turn, "completed")
	lifeArchive(t, x, one.Session, true)
	waitFor(t, "the machine to say what it removed", func() bool {
		return len(ofKind(lifeEvents(t, x, one.Session), event.FilesRemoved)) == 1
	})
	noNewCopy(t, x, one.Session, "after the archive")
	if _, err := os.Lstat(r.reach(t, filepath.Dir(note))); !os.IsNotExist(err) {
		t.Errorf("a copy after the archive: %v, want none", err)
	}
	if _, err := os.Stat(filepath.Join(r.folder, "note.txt")); !os.IsNotExist(err) {
		t.Errorf("the person's folder holds the copy's file: %v", err)
	}
}

// noNewCopy runs a turn of session, whose copy is gone, and checks it ended
// failed with queue.CopyRetired: Copy is retired, so no new copy was made.
func noNewCopy(t *testing.T, x *xproc, session, prompt string) {
	t.Helper()
	st := lifeTurn(t, x, session, "claude", prompt)
	x.waitTurnEnd(st.Turn, "failed")
	if _, why := x.turnOf(st.Turn); !strings.Contains(why, queue.CopyRetired) {
		t.Errorf("%s: the turn ended failed with %q, want %q", prompt, why, queue.CopyRetired)
	}
}

// A session whose only turn before the close ran a command: its first agent
// turn after the close makes no new copy (Copy is retired).
func TestXProcFirstAgentTurnAfterACommandIsTold(t *testing.T) {
	t.Parallel()
	c := startCopyTold(t, "ABTEST_FAKE_BODY="+noteXCases()[0].first)
	c.command("echo made > out.txt")
	c.action("close", event.WorkspaceClosed)
	noNewCopy(t, c.xproc, c.session, "what is in out.txt")
}

// copyTold is control and one runner of its own, with a Copy session whose
// turns make one call each to an upstream that keeps it.
type copyTold struct {
	*xproc
	r           *lifeRunner
	bodies      chan string
	session, ws string
}

// startCopyTold runs the session's first turn, prompt "one", which writes
// note.txt in its copy. body is the shape of each turn's call.
func startCopyTold(t *testing.T, body string) *copyTold {
	c := &copyTold{bodies: make(chan string, 8)}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.bodies <- string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, streamedReply)
	}))
	t.Cleanup(upstream.Close)
	c.xproc = startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + upstream.URL}, "claude")
	c.setAgentEnv(body, "ABTEST_FAKE_WRITE=note.txt=made by the turn\n", "ABTEST_FAKE_WRITE_PROMPT=one")
	c.r = addLifeRunner(t, c.xproc, "far")
	c.r.start()
	code, one := c.startTurnX(map[string]any{"folder": c.r.folder, "agent": "claude", "prompt": "one", "mode": "copy"})
	if code/100 != 2 {
		t.Fatalf("turn one: %d %+v", code, one)
	}
	c.waitTurnEnd(one.Turn, "completed")
	testwait.Recv(t, "turn one's call", c.bodies)
	c.session, c.ws = one.Session, workspaceOf(t, c.xproc, one.Session)
	if !c.has("note.txt") {
		t.Fatal("turn one's file is not in its copy")
	}
	return c
}

// has: the copy holds the file.
func (c *copyTold) has(name string) bool {
	c.t.Helper()
	_, err := os.Lstat(c.r.reach(c.t, filepath.Join(c.r.root, "work", "copies", c.ws, name)))
	return err == nil
}

// command runs a command line as a turn of the session.
func (c *copyTold) command(line string) {
	c.t.Helper()
	c.waitTurnEnd(lifeTurn(c.t, c.xproc, c.session, "shell", line).Turn, "completed")
}

// turn runs an agent's turn and answers its call and the notes the record says
// that turn was given.
func (c *copyTold) turn(prompt string) (call string, notes []string) {
	c.t.Helper()
	st := lifeTurn(c.t, c.xproc, c.session, "claude", prompt)
	c.waitTurnEnd(st.Turn, "completed")
	call = testwait.Recv(c.t, prompt+"'s call", c.bodies)
	for _, e := range ofKind(lifeEvents(c.t, c.xproc, c.session), event.ContextAdded) {
		for _, a := range e.Added {
			if e.Turn == st.Turn && a.Kind == event.AddedNote {
				notes = append(notes, a.Text)
			}
		}
	}
	return call, notes
}

func (c *copyTold) action(name string, want event.Kind) {
	c.t.Helper()
	if e := c.act(c.ws, name, map[string]any{}); e.Kind != want {
		c.t.Fatalf("%s: %+v", name, e)
	}
}

// A discard resets a session's copy, and its history still shows what was
// dropped: the next agent turn is told so, once. After a close and a discard,
// it reads one text that says both.
func TestXProcTurnAfterADiscardIsTold(t *testing.T) {
	t.Parallel()
	const wasReset, isNew = "Your working folder was reset", "Your working folder is a new copy"
	c := startCopyTold(t, "ABTEST_FAKE_BODY="+noteXCases()[0].first)
	c.action("discard", event.WorkspaceDiscarded)
	if c.has("note.txt") {
		t.Error("the discard left turn one's file")
	}
	call, notes := c.turn("after the discard")
	if len(notes) != 1 || !strings.HasPrefix(notes[0], contextOpen+wasReset) || !strings.Contains(call, wasReset) || strings.Contains(notes[0], isNew) {
		t.Errorf("after the discard: notes %q, its call:\n%s", notes, call)
	}
	if _, notes = c.turn("the turn after"); len(notes) != 0 {
		t.Errorf("the turn after is told again: %q", notes)
	}

	// After a close no new copy is made (Copy is retired), so no turn is told
	// of one.
	c.action("close", event.WorkspaceClosed)
	noNewCopy(t, c.xproc, c.session, "after the close")
}

// A session whose history always goes as text (its calls have no layout own
// replay knows): each later turn's text says which turns' files may be gone,
// never that they are in the folder, and the news is told once.
func TestXProcLaterTextOfARemovedCopy(t *testing.T) {
	t.Parallel()
	const here, isNew, wasReset = "Any files changed in those turns are in your current folder.", "Your working folder is a new copy", "Your working folder was reset"
	after := func(turn string) string { return "The working folder was removed or reset after turn " + turn + "," }
	c := startCopyTold(t, "ABTEST_FAKE_CALL=1")
	check := func(prompt, want string, not ...string) {
		t.Helper()
		call, _ := c.turn(prompt)
		if !strings.Contains(call, want) {
			t.Errorf("%s: its call does not say %q:\n%s", prompt, want, call)
		}
		for _, n := range not {
			if strings.Contains(call, n) {
				t.Errorf("%s: its call says %q:\n%s", prompt, n, call)
			}
		}
	}
	check("the same copy", here, isNew, wasReset)
	c.action("discard", event.WorkspaceDiscarded)
	check("after the discard", wasReset, here, isNew)
	check("the turn after the discard", after("2"), here, isNew, wasReset)
	// After a close no new copy is made (Copy is retired).
	c.action("close", event.WorkspaceClosed)
	noNewCopy(t, c.xproc, c.session, "after the close")
}
