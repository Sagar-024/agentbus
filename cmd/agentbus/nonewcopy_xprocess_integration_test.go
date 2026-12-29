//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/agents/agentstest"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/isolation/copytest"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/workspace"
)

// leftByEarlier is what a release before 0.7.7 left, for a test of how it goes
// on once Copy is retired: copy workspaces and agents saved in Copy mode.
type leftByEarlier struct {
	// copies are the copy workspaces to record, each of a folder on a
	// machine, and the runner folder whose runner holds its copy.
	copies []leftCopy
	// copyAgents are saved agents to save in Copy mode.
	copyAgents []ids.AgentID
}

type leftCopy struct {
	ref, machine, folder, runnerRoot string
	asked                            bool // made for an asked agent (ask_agent)
	// recordOnly leaves the workspace's record and no copy: a Copy
	// workspace whose first turn has not run.
	recordOnly bool
	// places, in place of ref and folder, for a copy of several folders.
	places []isolation.Place
	ws     string // filled in: the workspace's id
}

// leaveAsEarlier writes what an earlier release left, while control is
// stopped (whileStopped), where that release wrote it: each copy workspace's
// workspace.created in control's record, each agent's row in Copy mode in its
// jobs.db (agentstest), and each copy in its runner's folder, made as that
// runner made it (copytest; the copy backend, since the runner runs in a
// namespace of its own). Control's start then reads them as after an upgrade.
func (x *xproc) leaveAsEarlier(left *leftByEarlier) {
	t := x.t
	t.Helper()
	x.whileStopped(func() {
		st, err := store.Open(filepath.Join(x.serverHome, "events.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		yes := true
		for i := range left.copies {
			c := &left.copies[i]
			c.ws = queue.NewID("ws_")
			made := event.Event{ID: "wc_" + c.ws, Kind: event.WorkspaceCreated, Time: time.Now().UTC(),
				Workspace: c.ws, FolderRef: c.ref, Machine: c.machine, Sandbox: &yes, Mode: store.ModeCopy, Asked: c.asked}
			for _, pl := range c.places {
				made.Folders = append(made.Folders, event.WorkspaceFolderEntry{Name: pl.Name, FolderRef: pl.Ref})
			}
			if _, _, err := st.Append(made); err != nil {
				t.Fatal(err)
			}
			if !c.recordOnly {
				copytest.MadeWith(t, copytest.Copy(), copytestRequest(c))
			}
		}
		if len(left.copyAgents) == 0 {
			return
		}
		q, err := queue.Open(filepath.Join(x.serverHome, "jobs.db"), nil, ids.OwnerID(st.Owner()))
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()
		saved, err := agents.Open(q, event.Owner{Kind: event.OwnerPerson, ID: ids.OwnerID(st.Owner())}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range left.copyAgents {
			_, saved = agentstest.SavedCopy(t, q, saved, id, policy.CopyLines())
		}
	})
}

// TestXProcNoNewCopyAnExistingOneGoesOn: control and a runner of its own, as
// after an upgrade to 0.7.7 from a release that left a copy and an agent saved
// in Copy mode. Control's start says both. No new copy is made: a workspace of
// mode copy, a session of the Copy agent on the folder, a turn after the copy
// was closed. The copy that exists takes turns, its changes are listed and
// applied, a later turn's work is discarded, and the person's folder changes
// only by the apply.
func TestXProcNoNewCopyAnExistingOneGoesOn(t *testing.T) {
	t.Parallel()
	x := startServer(t, "claude")
	x.setAgentEnv("ABTEST_FAKE_WRITE=b.txt=two\n", "ABTEST_FAKE_WRITE_PROMPT=write")
	folder := folderWith(t)
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	x.addRunner("laptop", folder)
	f := x.folders()[0]
	code, raw := x.post("/api/v0/agents", map[string]any{"name": "Copier", "harness": "claude", "access": "subscription", "mode": "direct"})
	var copier struct{ ID ids.AgentID }
	if code != http.StatusCreated || json.Unmarshal(raw, &copier) != nil {
		t.Fatalf("the agent: %d %s", code, raw)
	}
	left := &leftByEarlier{copies: []leftCopy{{ref: f.Ref, machine: f.Machine, folder: folder, runnerRoot: x.runnerHomes["laptop"]}},
		copyAgents: []ids.AgentID{copier.ID}}
	x.leaveAsEarlier(left)
	ws := left.copies[0].ws
	// A copy with no turn holds no work: only the agent is listed.
	waitFor(t, "control to say what Copy left", func() bool { return strings.Contains(x.logText(), copiesLeftAgents) })
	if log := x.logText(); !strings.Contains(log, copiesLeftHead) || !strings.Contains(log, `agent "Copier" (`+string(copier.ID)+`)`) {
		t.Fatalf("control's start did not say what Copy left:\n%s", log)
	}

	// No new copy, by the API or by a Copy agent on the folder; nothing made.
	workspaces := func() int {
		code, raw := x.get("/api/v0/workspaces")
		var l struct{ Workspaces []json.RawMessage }
		if code != 200 || json.Unmarshal(raw, &l) != nil {
			t.Fatalf("workspaces: %d %s", code, raw)
		}
		return len(l.Workspaces)
	}
	before := workspaces()
	if code, raw := x.post("/api/v0/workspaces", map[string]any{"folder_ref": f.Ref, "machine": f.Machine}); code != http.StatusGone || !strings.Contains(string(raw), queue.CopyWorkspaceRetired) {
		t.Fatalf("a copy workspace: %d %s, want 410", code, raw)
	}
	code, raw = x.post("/api/v0/turns", map[string]any{"agent": string(copier.ID), "folder_ref": f.Ref, "on": f.Machine, "prompt": "write", "idempotency_key": "k-copier"})
	if code != http.StatusGone || !strings.Contains(string(raw), "is saved in Copy mode, and Copy is retired") {
		t.Fatalf("the Copy agent on the folder: %d %s, want 410", code, raw)
	}
	if n := workspaces(); n != before {
		t.Fatalf("a refusal made %d workspaces", n-before)
	}

	// The copy that exists takes turns, on a direct agent and on the Copy one.
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws})
	var s struct{ Session string }
	if code != http.StatusCreated || json.Unmarshal(raw, &s) != nil || s.Session == "" {
		t.Fatalf("a session in the copy: %d %s", code, raw)
	}
	one := lifeTurn(t, x, s.Session, "claude", "write")
	x.waitTurnEnd(one.Turn, "completed")
	copied := filepath.Join(newCopies(x.runnerHomes["laptop"]), ws)
	if b, err := os.ReadFile(filepath.Join(copied, "b.txt")); err != nil || string(b) != "two\n" {
		t.Fatalf("the turn's file in the copy: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(folder, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("the turn wrote the person's folder: %v", err)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws, "agent": string(copier.ID)})
	var s2 struct{ Session string }
	if code != http.StatusCreated || json.Unmarshal(raw, &s2) != nil {
		t.Fatalf("a session of the Copy agent in the copy: %d %s", code, raw)
	}
	two := lifeTurn(t, x, s2.Session, string(copier.ID), "look")
	x.waitTurnEnd(two.Turn, "completed")

	// Its work is not applied yet: control's next start lists it, with its
	// sessions, folder and machine, and nothing of what it holds.
	x.whileStopped(func() {})
	waitFor(t, "control to list the copy", func() bool { return strings.Contains(x.logText(), "  workspace "+ws+", session ") })
	if log := x.logText(); !strings.Contains(log, copiesLeftCopies) || !strings.Contains(log, ", machine ") || strings.Contains(log, "two\n") {
		t.Fatalf("the copy's line:\n%s", log)
	}
	if b, err := os.ReadFile(filepath.Join(x.serverHome, "logs", "service.log")); err != nil || !strings.Contains(string(b), "copies.left workspace "+ws) {
		t.Fatalf("control's log does not list the copy (%v)", err)
	}

	// Its changes are listed and applied; the folder gets b.txt.
	code, raw = x.get("/api/v0/workspaces/" + ws + "/changes")
	if code != 200 || !strings.Contains(string(raw), `"unapplied":true`) || !strings.Contains(string(raw), "b.txt") {
		t.Fatalf("the copy's changes: %d %s", code, raw)
	}
	if e := x.act(ws, "apply", map[string]any{}); e.Kind != event.WorkspaceApplied || e.Applied == nil || e.Applied.Result != "applied" {
		t.Fatalf("apply: %+v", e)
	}
	if b, err := os.ReadFile(filepath.Join(folder, "b.txt")); err != nil || string(b) != "two\n" {
		t.Fatalf("the folder after the apply: %q %v", b, err)
	}

	// A later turn's work is discarded: the copy is back at what was applied,
	// and the folder is as the apply left it.
	line := lifeTurn(t, x, s.Session, "shell", "echo three > c.txt")
	x.waitTurnEnd(line.Turn, "completed")
	three := lifeTurn(t, x, s.Session, "claude", "look") // records the copy's work as its own
	x.waitTurnEnd(three.Turn, "completed")
	if _, err := os.Stat(filepath.Join(copied, "c.txt")); err != nil {
		t.Fatalf("the later turn's file in the copy: %v", err)
	}
	if e := x.act(ws, "discard", map[string]any{}); e.Kind != event.WorkspaceDiscarded {
		t.Fatalf("discard: %+v", e)
	}
	if _, err := os.Stat(filepath.Join(copied, "c.txt")); !os.IsNotExist(err) {
		t.Fatalf("the discarded file is still in the copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(folder, "c.txt")); !os.IsNotExist(err) {
		t.Fatalf("the discard wrote the folder: %v", err)
	}

	// Closed, the copy is gone, and the session's next turn makes none: it
	// ends failed with the words, and the folder is unchanged.
	if e := x.act(ws, "close", map[string]any{}); e.Kind != event.WorkspaceClosed {
		t.Fatalf("close: %+v", e)
	}
	after := lifeTurn(t, x, s.Session, "claude", "write")
	x.waitTurnEnd(after.Turn, "failed")
	if _, errText := x.turnOf(after.Turn); !strings.Contains(errText, queue.CopyRetired) {
		t.Fatalf("the turn after the close: %q, want %q", errText, queue.CopyRetired)
	}
	if _, err := os.Stat(copied); !os.IsNotExist(err) {
		t.Fatalf("a copy was made after the close: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(folder, "a.txt")); string(b) != "one\n" {
		t.Fatalf("the folder's a.txt: %q", b)
	}
}

// copytestRequest is the copy request of c: its folder, in its runner's
// copies, under its workspace's id.
func copytestRequest(c *leftCopy) isolation.Request {
	if len(c.places) > 0 {
		return isolation.Request{Workdir: newCopies(c.runnerRoot), Places: c.places, Key: workspace.KeyOf(c.ws, "")}
	}
	return isolation.Request{Workdir: newCopies(c.runnerRoot), Folder: c.folder, Ref: c.ref, Key: workspace.KeyOf(c.ws, "")}
}

// severalCopyOf is a copy workspace of several folders on machine, each a
// folder ref under its name, as POST /api/v0/workspaces with folders made one
// before Copy was retired (0.7.7), left as that release left it.
func (x *xproc) severalCopyOf(machine string, names, refs []string) string {
	t := x.t
	t.Helper()
	c := leftCopy{machine: machine}
	for i, ref := range refs {
		root, folder := x.folderOn(machine, ref)
		c.runnerRoot = root
		c.places = append(c.places, isolation.Place{Name: names[i], Folder: folder, Ref: ref})
	}
	left := &leftByEarlier{copies: []leftCopy{c}}
	x.leaveAsEarlier(left)
	return left.copies[0].ws
}

// existingCopy is a copy workspace of the folder of the direct workspace
// direct, that exists already, as a release before 0.7.7 left it
// (leaveAsEarlier), on the runner that holds the folder.
func (x *xproc) existingCopy(direct string) string {
	t := x.t
	t.Helper()
	code, raw := x.get("/api/v0/workspaces/" + direct)
	var w struct {
		FolderRef string `json:"folder_ref"`
		Machine   string `json:"machine"`
	}
	if code != 200 || json.Unmarshal(raw, &w) != nil || w.FolderRef == "" {
		t.Fatalf("existingCopy: workspace %s: %d %s", direct, code, raw)
	}
	root, folder := x.folderOn(w.Machine, w.FolderRef)
	left := &leftByEarlier{copies: []leftCopy{{ref: w.FolderRef, machine: w.Machine, folder: folder, runnerRoot: root}}}
	x.leaveAsEarlier(left)
	return left.copies[0].ws
}

// folderOn is the runner folder of the runner of machine, and the path of the
// folder ref there, read from that runner's folders (read only).
func (x *xproc) folderOn(machine, ref string) (root, folder string) {
	t := x.t
	t.Helper()
	roots := append([]string(nil), x.copyRoots...)
	for _, home := range x.runnerHomes {
		roots = append(roots, home)
	}
	if x.control != nil {
		for _, kv := range x.control.env {
			if v, ok := strings.CutPrefix(kv, runnerHomeEnv+"="); ok {
				roots = append(roots, v)
			}
		}
	}
	roots = append(roots, upRunnerRoot(x.serverHome))
	for _, home := range roots {
		b, err := os.ReadFile(filepath.Join(stateOf(home), "folders.json"))
		if err != nil {
			continue
		}
		var f struct {
			Machine string `json:"machine"`
			Folders map[string]struct {
				Path string `json:"path"`
			} `json:"folders"`
		}
		if json.Unmarshal(b, &f) != nil || f.Machine != machine {
			continue
		}
		if e, ok := f.Folders[ref]; ok {
			return home, e.Path
		}
	}
	t.Fatalf("folderOn: no runner of the test holds %s on %s", ref, machine)
	return "", ""
}

// saveCopyAgent saves body, an agent's body with "mode": "copy", as an agent
// saved in Copy mode by a release before 0.7.7: saved direct, then rewritten
// while control is stopped (leaveAsEarlier). Copy is retired, so POST
// /api/v0/agents saves none. It answers the agent's id.
func (x *xproc) saveCopyAgent(body map[string]any) string {
	t := x.t
	t.Helper()
	direct := map[string]any{}
	for k, v := range body {
		direct[k] = v
	}
	if direct["mode"] != "copy" {
		t.Fatalf("saveCopyAgent: %v names no mode copy", body)
	}
	direct["mode"] = "direct"
	if direct["policy"] == nil && direct["from"] == nil {
		// Made with no lines of its own, a copy agent's key forbade these.
		direct["policy"] = map[string]any{"forbid": []map[string]string{{"action": "permissions"}, {"action": "applyWorkspace"}}}
	}
	code, raw := x.post("/api/v0/agents", direct)
	var ag struct{ ID ids.AgentID }
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("saveCopyAgent %v: %d %s", body, code, raw)
	}
	x.leaveAsEarlier(&leftByEarlier{copyAgents: []ids.AgentID{ag.ID}})
	return string(ag.ID)
}

// askedCopyOf is copyWorkspaceOf for an asked copy: one made for an asked
// agent, which is put away when a turn of it ends with nothing to apply.
func (x *xproc) askedCopyOf(ref, machine string) string {
	x.t.Helper()
	root, folder := x.folderOn(machine, ref)
	left := &leftByEarlier{copies: []leftCopy{{ref: ref, machine: machine, folder: folder, runnerRoot: root, asked: true}}}
	x.leaveAsEarlier(left)
	return left.copies[0].ws
}

// copyWorkspaceOf is a copy workspace of the folder ref on machine that
// exists already (existingCopy), for a test that made one with POST
// /api/v0/workspaces before Copy was retired.
func (x *xproc) copyWorkspaceOf(ref, machine string) string {
	x.t.Helper()
	root, folder := x.folderOn(machine, ref)
	left := &leftByEarlier{copies: []leftCopy{{ref: ref, machine: machine, folder: folder, runnerRoot: root}}}
	x.leaveAsEarlier(left)
	return left.copies[0].ws
}

// upLeftCopy leaves, before up starts on data folder home, what a release
// before 0.7.7 left for folder: the folder registered with up's built-in
// runner, a copy workspace of it in control's record, and its copy in that
// runner's folder, made as that runner made it. A test starts up after, and
// opens sessions in the workspace it answers (client.sessionIn). Nothing of a
// running service is written (TestNoTestWritesARunningServicesDatabase).
func upLeftCopy(t *testing.T, home, folder string) string {
	t.Helper()
	return leftCopiesBefore(t, home, upRunnerRoot(home), folder, 1)[0]
}

// leftCopiesBefore is upLeftCopy for n copy workspaces of folder, held by the
// runner whose folder is runnerRoot, recorded in control's data folder home,
// before either starts.
func leftCopiesBefore(t *testing.T, home, runnerRoot, folder string, n int) []string {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := realRunnerFolder(runnerRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateOf(root), 0o700); err != nil {
		t.Fatal(err)
	}
	fr, err := folders.Open(filepath.Join(stateOf(root), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := fr.Register(folder)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var out []string
	for range n {
		c := leftCopy{ref: ref, machine: fr.Machine(), folder: folder, runnerRoot: root, ws: queue.NewID("ws_")}
		yes := true
		if _, _, err := st.Append(event.Event{ID: "wc_" + c.ws, Kind: event.WorkspaceCreated, Time: time.Now().UTC(),
			Workspace: c.ws, FolderRef: c.ref, Machine: c.machine, Sandbox: &yes, Mode: store.ModeCopy, Asked: c.asked}); err != nil {
			t.Fatal(err)
		}
		copytest.MadeWith(t, copytest.Copy(), copytestRequest(&c))
		out = append(out, c.ws)
	}
	return out
}

// sessionIn opens a session in the workspace ws, and keeps which it is in.
func (c *client) sessionIn(ws string) string {
	c.t.Helper()
	var sc struct {
		Session string `json:"session"`
	}
	if code, out := c.call("POST", "/api/v0/sessions", map[string]any{"workspace": ws}, &sc); code/100 != 2 || sc.Session == "" {
		c.t.Fatalf("POST /api/v0/sessions in %s: %d %s", ws, code, out)
	}
	if c.ws == nil {
		c.ws = map[string]string{}
	}
	c.ws[sc.Session] = ws
	return sc.Session
}
