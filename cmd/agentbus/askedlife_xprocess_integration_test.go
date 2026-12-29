//go:build integration

package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// askedEnv starts control and a runner of folder, saves a direct lead and a
// copy worker, and has the fake agent's turn with prompt "ask someone" add and
// run an automation whose one step asks the worker with prompt asked. A step
// opens its session beside the asking turn, so a copy worker asked from the
// lead's folder gets a copy workspace made for it and marked asked. (An ask
// from the lead itself that names no place gets a scratch of its own.) What the
// lead's calls answer goes to files in out, which stepAskedWork reads. more is set
// in the agent's environment first.
func askedEnv(t *testing.T, folder, asked string, more ...string) (x *xproc, lead, worker, out string) {
	t.Helper()
	x = startServer(t, "claude")
	save := func(name, mode string) string {
		t.Helper()
		agentBody := map[string]any{"name": name, "harness": "claude", "access": "subscription", "mode": mode}
		if agentBody["mode"] == "copy" {
			return x.saveCopyAgent(agentBody) // saved before Copy was retired
		}
		code, raw := x.post("/api/v0/agents", agentBody)
		var a struct {
			ID string `json:"id"`
		}
		if code != 201 || json.Unmarshal(raw, &a) != nil || a.ID == "" {
			t.Fatalf("save %s: %d %s", name, code, raw)
		}
		return a.ID
	}
	lead, worker = save("Lead", "direct"), save("Worker", "copy")
	out = t.TempDir()
	file := "package: ask_one\nkind: automation\nversion: 1\ntitle: T\ndescription: D.\nneeds:\n  agents: [Worker]\non:\n  call: {}\nsteps:\n  - id: ask\n    uses: ask_agent\n    with: {agent: Worker, prompt: " + asked + "}\n"
	added, _ := json.Marshal(map[string]any{"file": file})
	steps, _ := json.Marshal(map[string]any{"ask someone": []any{
		map[string]any{"Post": "/api/v0/automations " + string(added), "Out": filepath.Join(out, "added")},
		map[string]any{"Post": "/api/v0/automations/ask_one/runs {}", "Out": filepath.Join(out, "ran")}}})
	x.setAgentEnv(more...)
	x.setAgentEnv("ABTEST_FAKE_STEPS="+string(steps),
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"asked-life"}`)
	x.addRunner("far", folder)
	waitWallReport(t, x, "far")
	return x, lead, worker, out
}

// stepAskedWork waits for the step's ask and answers the asked turn, its session
// and its workspace.
func stepAskedWork(t *testing.T, x *xproc, out string) (turn, session, workspace string) {
	t.Helper()
	waitFor(t, "the step's ask", func() bool {
		for _, name := range []string{"added", "ran"} {
			if b, err := os.ReadFile(filepath.Join(out, name)); err == nil && len(b) > 0 && !strings.HasPrefix(string(b), "20") {
				t.Fatalf("the lead's %s call: %s", name, b)
			}
		}
		for _, e := range x.onControl(event.AutomationRunStarted) {
			if e.Automation.Name == "ask_one" {
				if r := x.automationRun(e.Automation.Run); len(r.Steps) == 1 && r.Steps[0].Turn != "" {
					turn = r.Steps[0].Turn
					return true
				}
			}
		}
		return false
	})
	code, raw := x.get("/api/v0/turns/" + turn)
	var tv struct {
		Turn struct {
			Session string `json:"session"`
		} `json:"turn"`
	}
	if code != 200 || json.Unmarshal(raw, &tv) != nil || tv.Turn.Session == "" {
		t.Fatalf("the asked turn: %d %s", code, raw)
	}
	code, raw = x.get("/api/v0/sessions/" + tv.Turn.Session)
	var sv struct {
		Session struct {
			Workspace string `json:"workspace"`
		} `json:"session"`
	}
	if code != 200 || json.Unmarshal(raw, &sv) != nil || sv.Session.Workspace == "" {
		t.Fatalf("the asked session: %d %s", code, raw)
	}
	return turn, tv.Turn.Session, sv.Session.Workspace
}

// askedWork waits for the asker's ask_agent reply in the file out and answers
// the asked turn, session and workspace it names: no workspace for a scratch.
func askedWork(t *testing.T, out string) (turn, session, workspace string) {
	t.Helper()
	var b []byte
	waitFor(t, "the ask", func() bool { var err error; b, err = os.ReadFile(out); return err == nil && len(b) > 0 })
	_, body, _ := strings.Cut(string(b), " ")
	var env struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if !strings.HasPrefix(string(b), "200 ") || json.Unmarshal([]byte(body), &env) != nil || env.Result.IsError || len(env.Result.Content) == 0 {
		t.Fatalf("ask_agent: %s", b)
	}
	var r struct{ Turn, Session, Workspace string }
	if err := json.Unmarshal([]byte(env.Result.Content[0].Text), &r); err != nil || r.Turn == "" || r.Session == "" {
		t.Fatalf("ask_agent output %q: %v", env.Result.Content[0].Text, err)
	}
	return r.Turn, r.Session, r.Workspace
}

type askedWS struct {
	Mode   string     `json:"mode"`
	Asked  bool       `json:"asked"`
	Closed *time.Time `json:"closed"`
	From   *struct {
		Workspace string `json:"workspace"`
	} `json:"from"`
}

func (x *xproc) askedWS(id string) askedWS {
	x.t.Helper()
	code, raw := x.get("/api/v0/workspaces/" + id)
	var w askedWS
	if code != 200 || json.Unmarshal(raw, &w) != nil {
		x.t.Fatalf("workspace %s: %d %s", id, code, raw)
	}
	return w
}

func (x *xproc) waitTurnEnd(turn, want string) {
	x.t.Helper()
	waitFor(x.t, "turn "+turn+" to end "+want, func() bool {
		s := x.turnState(turn)
		if s != "" && s != want && s != "submitted" && s != "working" && s != "queued" {
			_, why := x.turnOf(turn)
			x.t.Fatalf("turn %s ended %s (%s), want %s", turn, s, why, want)
		}
		return s == want
	})
}

// keptOrClosed reads control's event stream from its start until a put-away
// of workspace ws is decided: true when its copy was kept, false when it was
// put away. From the start, with the store and after=0: without them the
// stream sends only events newer than the connection, so a put-away decided
// before it connected was never seen and the test waited until its
// -timeout (CI run 49647979417, 2026-12-15: 35 minutes on a loaded macOS
// runner, in TestXProcAskedWorkspaceWithNoChangesIsPutAway).
func (x *xproc) keptOrClosed(ws string) bool {
	x.t.Helper()
	code, raw := x.get("/api/v0/sessions")
	var snap struct {
		Store string `json:"store"`
	}
	if code != 200 || json.Unmarshal(raw, &snap) != nil || snap.Store == "" {
		x.t.Fatalf("GET /api/v0/sessions: %d %s", code, raw)
	}
	req, _ := http.NewRequest("GET", x.base+"/api/v0/events?store="+snap.Store+"&after=0", nil)
	req.Header.Set("Authorization", "Bearer "+x.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		x.t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") || !strings.Contains(line, `"workspace":"`+ws+`"`) {
			continue
		}
		switch {
		case strings.Contains(line, `"kind":"workspace.kept"`):
			x.t.Logf("kept: %s", line)
			return true
		case strings.Contains(line, `"kind":"workspace.closed"`):
			return false
		}
	}
	x.t.Fatalf("the event stream ended before a put-away of %s was decided: %v", ws, sc.Err())
	return false
}

// 0.6.15: a direct lead's ask of a copy worker opened in a copy workspace of
// the same folder, made for it and marked asked. Copy is retired (0.7.7): the
// step's ask of a worker saved in Copy mode from the lead's folder is refused
// before anything is made, with the words that say the two ways on, and no
// workspace is made for it.
func TestXProcAskOfACopyWorkerOnAFolderIsRefused(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	x, lead, _, _ := askedEnv(t, folder, "do the work")
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": lead, "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": "ask someone", "isolate": false})
	if code/100 != 2 {
		t.Fatalf("the lead's turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	var r xRun
	waitFor(t, "the step's run to end", func() bool {
		for _, e := range x.onControl(event.AutomationRunStarted) {
			if e.Automation.Name == "ask_one" {
				r = x.automationRun(e.Automation.Run)
				return r.State != "" && r.State != "running" && r.State != "queued"
			}
		}
		return false
	})
	want := queue.CopyAgentRetired(`"Worker"`)
	if r.State != "failed" || len(r.Steps) != 1 || r.Steps[0].Turn != "" || !strings.Contains(r.Steps[0].Error+r.Error, want) {
		t.Fatalf("the run: %+v, want failed with %q and no turn", r, want)
	}
	code, raw := x.get("/api/v0/workspaces")
	if code != 200 || strings.Contains(string(raw), `"mode":"copy"`) {
		t.Fatalf("the workspaces: %d %s, want no copy", code, raw)
	}
	if ents, _ := os.ReadDir(folder); len(ents) != 0 {
		t.Fatalf("the folder holds %d entries, want none", len(ents))
	}
}

// askedCopyEnv is control and a runner of its own on folder, with a worker
// saved in Copy mode, and a session in an asked copy of folder that a
// release before 0.7.7 left for it. more is set in the agent's environment.
func askedCopyEnv(t *testing.T, folder string, more ...string) (x *xproc, worker, session, ws string) {
	t.Helper()
	x = startServer(t, "claude")
	worker = x.saveCopyAgent(map[string]any{"name": "Worker", "harness": "claude", "access": "subscription", "mode": "copy"})
	x.setAgentEnv(more...)
	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"asked-life"}`)
	x.addRunner("far", folder)
	waitWallReport(t, x, "far")
	fs := x.folders()
	ws = x.askedCopyOf(fs[0].Ref, fs[0].Machine)
	if w := x.askedWS(ws); w.Mode != "copy" || !w.Asked {
		t.Fatalf("the asked workspace: %+v, want an asked copy of the folder", w)
	}
	code, raw := x.post("/api/v0/sessions", map[string]any{"workspace": ws})
	var sc struct{ Session string }
	if code != 201 || json.Unmarshal(raw, &sc) != nil {
		t.Fatalf("a session in the asked copy: %d %s", code, raw)
	}
	return x, worker, sc.Session, ws
}

// An asked copy, left by a release before 0.7.7, whose turn ends with nothing
// to apply is put away at once. A later turn in the same session makes no
// fresh copy (Copy is retired): it ends failed with the words.
func TestXProcAskedWorkspaceWithNoChangesIsPutAway(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	x, worker, session, ws := askedCopyEnv(t, folder)
	code, st := x.startTurnX(map[string]any{"session": session, "agent": worker, "prompt": "do the work"})
	if code/100 != 2 {
		t.Fatalf("the asked turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	if x.keptOrClosed(ws) {
		t.Fatal("an asked workspace with nothing to apply was kept")
	}
	if x.askedWS(ws).Closed == nil {
		t.Fatal("the put-away did not close the copy")
	}
	// Read again now that the put-away is surely on the record before the
	// stream connects: the read starts at the record's start, so it still
	// finds it (before, it waited for an event that had already passed).
	if x.keptOrClosed(ws) {
		t.Fatal("a second read of the put-away found the copy kept")
	}
	code, again := x.startTurnX(map[string]any{"session": session, "agent": worker, "prompt": "again"})
	if code/100 != 2 {
		t.Fatalf("a later turn in the asked session: %d %+v", code, again)
	}
	x.waitTurnEnd(again.Turn, "failed")
	if _, why := x.turnOf(again.Turn); !strings.Contains(why, queue.CopyRetired) {
		t.Fatalf("the later turn: %q, want %q", why, queue.CopyRetired)
	}
}

// An asked turn that changes files keeps its copy until they are applied or
// discarded, as a person's copy does: the put-away its end queued keeps it.
// A discard settles it, and the copy then goes.
func TestXProcAskedWorkspaceWithChangesStays(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	x, worker, session, ws := askedCopyEnv(t, folder, "ABTEST_FAKE_WRITE=made.txt=worker", "ABTEST_FAKE_WRITE_PROMPT=do the work")
	code, st := x.startTurnX(map[string]any{"session": session, "agent": worker, "prompt": "do the work"})
	if code/100 != 2 {
		t.Fatalf("the asked turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	if !x.keptOrClosed(ws) {
		t.Fatal("an asked workspace with unapplied changes was put away")
	}
	if x.askedWS(ws).Closed != nil {
		t.Fatal("the kept copy is closed")
	}
	if _, err := os.Stat(filepath.Join(folder, "made.txt")); err == nil {
		t.Fatal("the asked copy agent wrote to the folder")
	}
	if e := x.act(ws, "discard", map[string]any{}); e.Kind == "" {
		t.Fatalf("discard: %+v", e)
	}
}

// A stopped ask with nothing to apply is put away too.
func TestXProcStoppedAskIsPutAway(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	ran := filepath.Join(t.TempDir(), "ran")
	x, worker, session, ws := askedCopyEnv(t, folder,
		"ABTEST_FAKE_WAIT="+filepath.Join(t.TempDir(), "never"), "ABTEST_FAKE_WAIT_PROMPT=do the work",
		"ABTEST_FAKE_FILES="+ran, "ABTEST_FAKE_FILES_PROMPT=do the work")
	code, st := x.startTurnX(map[string]any{"session": session, "agent": worker, "prompt": "do the work"})
	if code/100 != 2 {
		t.Fatalf("the asked turn: %d %+v", code, st)
	}
	turn := st.Turn
	// The asked turn's agent runs, so its copy is mounted: one stopped before
	// that has no copy to put away (it ends kept, saying so).
	waitFor(t, "the asked turn's agent to run in its copy", func() bool { _, err := os.Stat(ran); return err == nil })
	if code, raw := x.post("/api/v0/turns/"+turn+"/stop", map[string]any{}); code/100 != 2 {
		t.Fatalf("stop: %d %s", code, raw)
	}
	if x.keptOrClosed(ws) {
		t.Fatal("a stopped ask with nothing to apply was kept")
	}
}
