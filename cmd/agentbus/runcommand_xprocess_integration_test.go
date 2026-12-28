//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// run_command across processes, control and a separate runner, in Copy: an
// agent changes a file, calls run_command, and changes the file again before
// its turn ends. The command runs as a shell turn in the asker's own copy, once
// that turn has ended: it sees the file as the turn left it, gets no AgentBus
// variable but its tag (proctag; so no turn token), and what it writes is that
// copy's work. No workspace is made. Its exit code and the end of its output come back to the
// asking session as a new turn, as a command's always did.
//
// OpenCode asks: in Copy, Claude Code's and codex's commands run in their own
// sandbox, which a command AgentBus runs would leave, so run_command refuses
// them there today.
func TestXProcRunCommandRunsInItsCallersCopy(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	x := startServer(t)
	x.setModelKey("openrouter", testORKey)
	code, raw := x.post("/api/v0/agents", map[string]any{"mode": "direct", "box": "none", "name": "GLM", "harness": "opencode",
		"access": "openrouter", "model": "z-ai/glm-5.3-flash", "key_env": "AB_TEST_OR_KEY"})
	var ag struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("create the opencode agent: %d %s", code, raw)
	}
	mcpOut := filepath.Join(t.TempDir(), "mcp-out")
	line := `cat a.txt; echo "agentbus vars: $(env | grep '^AGENTBUS_' | grep -Ecv '^AGENTBUS_(TURN|WORKSPACE|WITHIN)=')"; echo made > made-by-command.txt; exit 3`
	args, _ := json.Marshal(map[string]any{"name": "run_command", "arguments": map[string]any{"command": line}})
	x.setAgentEnv("ABTEST_FAKE_MCP_PROMPT=run it", "ABTEST_FAKE_MCP="+string(args), "ABTEST_FAKE_MCP_OUT="+mcpOut,
		"ABTEST_FAKE_WRITE_FIRST=a.txt=at the call\n", "ABTEST_FAKE_WRITE=a.txt=after the call\n")
	x.addRunner("far", folder)
	f := x.folders()[0]
	code, raw = x.post("/api/v0/workspaces", map[string]any{"machine": f.Machine, "folder_ref": f.Ref})
	var ws struct {
		Workspace string `json:"workspace"`
	}
	if code != 201 || json.Unmarshal(raw, &ws) != nil {
		t.Fatalf("workspace: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
	var sess struct {
		Session string `json:"session"`
	}
	if code != 201 || json.Unmarshal(raw, &sess) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}
	type turnView struct {
		Turn struct {
			State  string `json:"state"`
			Prompt string `json:"prompt"`
		} `json:"turn"`
	}
	turnOf := func(id string) turnView {
		t.Helper()
		code, raw := x.get("/api/v0/turns/" + id)
		var v turnView
		if code != 200 || json.Unmarshal(raw, &v) != nil {
			t.Fatalf("GET /api/v0/turns/%s: %d %s", id, code, raw)
		}
		return v
	}
	ended := func(id string) turnView {
		t.Helper()
		var v turnView
		waitFor(t, "turn "+id+" to end", func() bool {
			v = turnOf(id)
			return v.Turn.State == "completed" || v.Turn.State == "failed" || v.Turn.State == "canceled"
		})
		return v
	}
	code, asking := x.startTurnX(map[string]any{"session": sess.Session, "agent": ag.ID, "prompt": "run it"})
	if code/100 != 2 {
		t.Fatalf("turn: %d %+v", code, asking)
	}
	if v := ended(asking.Turn); v.Turn.State != "completed" {
		t.Fatalf("the asking turn: %+v", v)
	}
	b, err := os.ReadFile(mcpOut)
	if err != nil {
		t.Fatalf("the run_command call left no answer: %v", err)
	}
	status, body, _ := strings.Cut(string(b), " ")
	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	var res struct{ Turn, Workspace, State string }
	if status != "200" || json.Unmarshal([]byte(body), &rpc) != nil || rpc.Result.IsError || len(rpc.Result.Content) != 1 ||
		json.Unmarshal([]byte(rpc.Result.Content[0].Text), &res) != nil || !strings.HasPrefix(res.Turn, "t_") || res.Workspace != ws.Workspace || res.State != "submitted" {
		t.Fatalf("run_command: %s", b)
	}
	if v := ended(res.Turn); v.Turn.State != "failed" {
		t.Fatalf("the command's turn: %+v", v)
	}
	// Its result comes to the asking session as a new turn.
	var prompt, told string
	waitFor(t, "the command's result in the asking session", func() bool {
		code, raw := x.get("/api/v0/turns?session=" + sess.Session)
		var list struct {
			Turns []struct {
				ID string `json:"id"`
			} `json:"turns"`
		}
		if code != 200 || json.Unmarshal(raw, &list) != nil {
			return false
		}
		for _, tn := range list.Turns {
			if p := turnOf(tn.ID).Turn.Prompt; strings.HasPrefix(p, "[AgentBus notice: command result, from AgentBus]\n\n") {
				prompt, told = p, tn.ID
				return true
			}
		}
		return false
	})
	for _, want := range []string{"Command: cat a.txt", "Id: " + res.Turn + " (GET /api/v0/turns/" + res.Turn + ")",
		"State: failed (exit)", "Exit code: 3", "after the call", "agentbus vars: 0"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the delivered prompt lacks %q:\n%s", want, prompt)
		}
	}
	// What it wrote is in the asker's copy, beside the asker's own changes: the
	// turn that brings its result recorded it, and the command itself nothing.
	ended(told)
	code, raw = x.get("/api/v0/turns/" + res.Turn + "/diff")
	var own struct {
		Files json.RawMessage `json:"files"`
	}
	if code != 200 || json.Unmarshal(raw, &own) != nil || string(own.Files) != "null" {
		t.Errorf("the command's own changes: %d %s, want none", code, raw)
	}
	code, raw = x.get("/api/v0/workspaces/" + ws.Workspace + "/changes?fresh=true")
	if code != 200 || !strings.Contains(string(raw), "made-by-command.txt") || !strings.Contains(string(raw), "a.txt") {
		t.Fatalf("the asker's changes: %d %s", code, raw)
	}
	code, raw = x.get("/api/v0/workspaces")
	var all struct {
		Workspaces []struct{ Workspace string } `json:"workspaces"`
	}
	if code != 200 || json.Unmarshal(raw, &all) != nil || len(all.Workspaces) != 1 {
		t.Fatalf("workspaces: %d %s, want the asker's alone", code, raw)
	}
}

// A command goes on through a restart of control, with control and its runner
// each a process of its own. The call sent again with its key, before and after
// the restart, answers with the one command; it runs once, and its end reaches
// the asking session once.
func TestXProcACommandOutlivesARestartOfControl(t *testing.T) {
	t.Parallel()
	folder := realTemp(t)
	gate := filepath.Join(folder, "gate")
	out := filepath.Join(t.TempDir(), "report")
	hold := filepath.Join(t.TempDir(), "hold")
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_OUT="+out, "ABTEST_FAKE_WAIT="+hold, "ABTEST_FAKE_WAIT_PROMPT=root",
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
	x.addRunner("far", folder)
	session, ws := sessionIn(t, x, x.folders()[0], "direct")
	asker := startAs(t, x, x.tok, session, boxAgent(t, x, "Lead", ""), "root")
	var rep fakeReport
	waitFor(t, "the asking turn's token", func() bool {
		raw, err := os.ReadFile(out)
		return err == nil && json.Unmarshal(raw, &rep) == nil && rep.ToolsToken != ""
	})
	before := countSessions(t, x)
	send := func() turnStart {
		t.Helper()
		code, raw := doAs(t, x, rep.ToolsToken, "POST", "/api/v0/turns",
			map[string]any{"command": "echo ran >> ran.txt; until [ -e gate ]; do sleep 0.05; done; echo let-go", "idempotency_key": "k-1"})
		var st turnStart
		if code != 202 || json.Unmarshal(raw, &st) != nil || st.Turn == "" {
			t.Fatalf("the command: %d %s", code, raw)
		}
		return st
	}
	first := send()
	x.whileStopped(func() {})
	if again := send(); again.Turn != first.Turn || again.Session != first.Session {
		t.Errorf("sent again it answered %+v, first %+v", again, first)
	}
	if n := countSessions(t, x); n != before+1 {
		t.Errorf("two sends opened %d sessions, want 1", n-before)
	}
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	x.waitTurnEnd(asker.Turn, queue.TurnCompleted)
	waitFor(t, "the command to run", func() bool { _, err := os.Stat(filepath.Join(folder, "ran.txt")); return err == nil })
	// It ends while control is away.
	x.whileStopped(func() {
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	x.waitTurnEnd(first.Turn, queue.TurnCompleted)
	var heard []hearTurn
	waitFor(t, "its end in the asking session", func() bool { heard = x.heard(session, first.Turn); return len(heard) > 0 })
	x.waitTurnEnd(heard[0].ID, queue.TurnCompleted)
	_, said := x.get("/api/v0/turns/" + heard[0].ID)
	if n := len(x.heard(session, first.Turn)); n != 1 || !strings.Contains(string(said), "let-go") {
		t.Errorf("the asker heard %d times: %s", n, said)
	}
	if b, err := os.ReadFile(filepath.Join(folder, "ran.txt")); err != nil || string(b) != "ran\n" {
		t.Errorf("the command ran other than once: %q %v", b, err)
	}
	code, raw := x.get("/api/v0/workspaces")
	var all struct {
		Workspaces []struct{ Workspace string } `json:"workspaces"`
	}
	if code != 200 || json.Unmarshal(raw, &all) != nil || len(all.Workspaces) != 1 || all.Workspaces[0].Workspace != ws {
		t.Errorf("workspaces: %d %s, want %s alone", code, raw, ws)
	}
}

// While a command runs, with control and its runner each a process of its own,
// in a copy and in the folder as it is: the turns the person sends to the
// session that handed it over run and end, before and after a restart of
// control. A second command waits for the first, and a close of the copy for
// both. In a copy, an apply meanwhile takes what the turns changed.
func TestXProcTurnsRunBesideACommand(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"copy", "direct"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			folder, gates := realTemp(t), realTemp(t)
			out := filepath.Join(t.TempDir(), "mcp-out")
			gate := filepath.Join(gates, "gate")
			args, _ := json.Marshal(map[string]any{"name": "run_command", "arguments": map[string]any{
				"command": "until [ -e " + gate + " ]; do sleep 0.05; done; echo x >> by-commands.txt"}})
			x := startServerEnv(t, nil, "claude")
			x.setAgentEnv("ABTEST_FAKE_MCP_PROMPT=run it", "ABTEST_FAKE_MCP="+string(args), "ABTEST_FAKE_MCP_OUT="+out,
				"ABTEST_FAKE_WRITE_PROMPT=talk", "ABTEST_FAKE_WRITE=by-turn.txt=x",
				`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
			x.addRunner("far", folder)
			session, ws := sessionIn(t, x, x.folders()[0], mode)
			lead := saveAgentOf(t, x, "Lead", mode)
			turn := func(prompt string) {
				t.Helper()
				if state, why := waitEndedState(t, x, startAs(t, x, x.tok, session, lead, prompt).Turn); state != queue.TurnCompleted {
					t.Fatalf("turn %s: %s %q", prompt, state, why)
				}
			}
			turn("run it")
			first := commandOf(t, out)
			waitFor(t, "the command to run", func() bool { return x.turnState(first) == "working" })
			turn("talk")
			if mode == "copy" {
				if e := x.act(ws, "apply", nil); e.Applied == nil || e.Applied.Result != "applied" {
					t.Errorf("an apply beside the command: %+v", e.Applied)
				}
			}
			if _, err := os.Stat(filepath.Join(folder, "by-turn.txt")); err != nil {
				t.Errorf("what the turn wrote is not in the folder: %v", err)
			}
			turn("run it")
			second := commandOf(t, out)
			still := func(when string) {
				t.Helper()
				if a, b := x.turnState(first), x.turnState(second); a != "working" || b != "submitted" {
					t.Fatalf("%s: the first command is %s and the second %s, want working and submitted", when, a, b)
				}
			}
			still("after the turns")
			x.whileStopped(func() {})
			turn("again")
			still("after a restart of control")
			var closing []byte
			if mode == "copy" {
				var code int
				if code, closing = x.post("/api/v0/workspaces/"+ws+"/close", nil); code != http.StatusAccepted {
					t.Fatalf("close: %d %s", code, closing)
				}
			}
			if err := os.WriteFile(gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{first, second} {
				if state, why := waitEndedState(t, x, id); state != queue.TurnCompleted {
					t.Errorf("command %s: %s %q", id, state, why)
				}
			}
			if mode == "direct" {
				if b, err := os.ReadFile(filepath.Join(folder, "by-commands.txt")); err != nil || string(b) != "x\nx\n" {
					t.Errorf("the commands wrote %q (%v)", b, err)
				}
				return
			}
			if e := awaitAction(t, x.get, ws, http.StatusAccepted, closing); e.Kind != event.WorkspaceClosed {
				t.Errorf("the close: %+v", e)
			}
		})
	}
}

// A command that ends before a turn beside it starts, while that turn runs, and
// after it ended, with control and its runner each a process of its own. The turn
// that brings its result, or one after it, has recorded what it wrote: then the
// turn's work and the command's are both in the folder, and no turn is applied
// twice. An apply before that takes the turn's work alone.
func TestXProcACommandsWorkIsAppliedOnce(t *testing.T) {
	t.Parallel()
	for _, ends := range []string{"before", "during", "after"} {
		t.Run(ends, func(t *testing.T) {
			t.Parallel()
			folder, gates := realTemp(t), realTemp(t)
			out, gate, hold := filepath.Join(t.TempDir(), "mcp-out"), filepath.Join(gates, "gate"), filepath.Join(gates, "hold")
			args, _ := json.Marshal(map[string]any{"name": "run_command", "arguments": map[string]any{
				"command": "until [ -e " + gate + " ]; do sleep 0.05; done; echo command > by-command.txt"}})
			x := startServerEnv(t, nil, "claude")
			x.setAgentEnv("ABTEST_FAKE_MCP_PROMPT=run it", "ABTEST_FAKE_MCP="+string(args), "ABTEST_FAKE_MCP_OUT="+out,
				"ABTEST_FAKE_WRITE_PROMPT=talk", "ABTEST_FAKE_WRITE=by-turn.txt=turn", "ABTEST_FAKE_WAIT_PROMPT=talk", "ABTEST_FAKE_WAIT="+hold,
				`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
			x.addRunner("far", folder)
			session, ws := sessionIn(t, x, x.folders()[0], "copy")
			lead := saveAgentOf(t, x, "Lead", "copy")
			open := func(path string) {
				t.Helper()
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			done := func(turn string) {
				t.Helper()
				if state, why := waitEndedState(t, x, turn); state != queue.TurnCompleted {
					t.Fatalf("turn %s: %s %q", turn, state, why)
				}
			}
			applied := map[string]int{}
			apply := func() {
				t.Helper()
				e := x.act(ws, "apply", nil)
				if e.Applied == nil || e.Applied.Result != "applied" {
					t.Fatalf("apply: %+v", e.Applied)
				}
				for _, turn := range e.Applied.Turns {
					applied[turn]++
				}
			}
			holds := func(name, want string) {
				t.Helper()
				if b, _ := os.ReadFile(filepath.Join(folder, name)); string(b) != want {
					t.Errorf("the folder's %s holds %q, want %q", name, b, want)
				}
			}
			result := func(command string) {
				t.Helper()
				var heard []hearTurn
				waitFor(t, "the command's result", func() bool { heard = x.heard(session, command); return len(heard) > 0 })
				done(heard[0].ID)
			}
			done(startAs(t, x, x.tok, session, lead, "run it").Turn)
			command := commandOf(t, out)
			waitFor(t, "the command to run", func() bool { return x.turnState(command) == "working" })
			if ends == "before" {
				open(gate)
				done(command)
				result(command)
			}
			talk := startAs(t, x, x.tok, session, lead, "talk").Turn
			waitFor(t, "the turn to run", func() bool { return x.turnState(talk) == "working" })
			if ends == "during" {
				open(gate)
				done(command)
			}
			open(hold)
			done(talk)
			if ends == "after" {
				apply()
				holds("by-turn.txt", "turn")
				holds("by-command.txt", "")
				open(gate)
				done(command)
			}
			if ends != "before" {
				result(command)
			}
			apply()
			holds("by-turn.txt", "turn")
			holds("by-command.txt", "command\n")
			for turn, n := range applied {
				if n != 1 || turn == command {
					t.Errorf("turn %s was applied %d times (the command is %s)", turn, n, command)
				}
			}
		})
	}
}

// With real srt: a command is refused the write its caller is refused, and may
// make the one its caller may. A turn in the box writes in its folder and
// nowhere beside it, and so does the command it hands over; with no box, both
// write outside it. It skips where srt cannot run, as inside another sandbox:
// run it outside one.
func TestXProcRealWallHoldsACommandAsItsCaller(t *testing.T) {
	t.Parallel()
	folder, outside, root := realTemp(t), realTemp(t), t.TempDir()
	x := startServerEnv(t, nil, "claude")
	signInRunner(t, x.base, x.tok, root, "real")
	args, _ := json.Marshal(map[string]any{"name": "run_command", "arguments": map[string]any{
		"command": "echo x > in-by-command; echo x > " + filepath.Join(outside, "by-command")}})
	mcpOut := filepath.Join(folder, "mcp-out") // the turn in the box writes it
	// Real srt from PATH, behind the fake agent: no stand-in.
	env := append(ownEnv(t).Environ(), runnerFolderEnv(root),
		"PATH="+fakeAgentOnlyDir(t, "claude")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ABTEST_FAKE_STDOUT=done", "ABTEST_FAKE_MCP_PROMPT=run it", "ABTEST_FAKE_MCP="+string(args), "ABTEST_FAKE_MCP_OUT="+mcpOut,
		"ABTEST_FAKE_WRITE_PROMPT=run it", "ABTEST_FAKE_WRITE=in-by-turn=x;"+filepath.Join(outside, "by-turn")+"=x",
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+t.TempDir())
	env = append(env, x.agentEnv...)
	x.spawn(t, "runner:real", []string{"runner", "-server", x.base, "-name", "real", "-folder", folder, "-replay=false", "-hide", x.serverHome}, env, reRunnerReady)
	needRealWall(t, x, "real")
	x.waitFolders(1)
	files := []string{filepath.Join(folder, "in-by-turn"), filepath.Join(folder, "in-by-command"), filepath.Join(outside, "by-turn"), filepath.Join(outside, "by-command")}
	for _, box := range []string{"", "none"} {
		for _, f := range append([]string{mcpOut}, files...) {
			_ = os.Remove(f)
		}
		session, _ := sessionIn(t, x, x.folders()[0], "direct")
		st := startAs(t, x, x.tok, session, boxAgent(t, x, "Lead"+box, box), "run it")
		if state, why := waitEndedState(t, x, st.Turn); state != queue.TurnCompleted {
			t.Fatalf("box %q: the asking turn: %s %q", box, state, why)
		}
		want := map[string]string{"": queue.TurnFailed, "none": queue.TurnCompleted}[box]
		if state, why := waitEndedState(t, x, commandOf(t, mcpOut)); state != want {
			t.Errorf("box %q: the command: %s %q, want %s", box, state, why, want)
		}
		for i, f := range files {
			_, err := os.Stat(f)
			if wrote := err == nil; wrote != (i < 2 || box == "none") {
				t.Errorf("box %q: %s written: %v", box, f, wrote)
			}
		}
	}
}
