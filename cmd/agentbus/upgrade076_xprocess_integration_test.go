//go:build integration

package main

// The upgrade to 0.7.6 across processes, on a data folder 0.7.5 wrote
// (tools/upgrade076/testdata): this build's server refuses the folder in one
// sentence; the program upgrades it; and then a bare harness name reaches the
// person's agent of that name on a runner, a process of its own, or is refused until
// its package is added. What the old name left (a session, a timer, an agent below its
// key) is refused with why, and commands go on.

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/queue"
)

type fixture075 struct {
	FolderRef                              string `json:"folder_ref"`
	Machine                                string
	Agents, Sessions, Keys, Turns, Waiting map[string]string
}

// data075 unpacks 0.7.5's data folder into home, with its folder's reference
// that of folder, and a new value for each key it names: the fixture holds
// hashes only. It answers the values by the keys' names.
func data075(t *testing.T, home, folder string) (fixture075, map[string]string) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "tools", "upgrade076", "testdata", "v075.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture075
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == "fixture.json" {
			if err := json.Unmarshal(b, &fx); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(home, filepath.Base(h.Name)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(file, query string, args ...any) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(home, file))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	ref := folders.Ref(folder)
	exec("events.db", `UPDATE events SET data = replace(data, ?, ?)`, fx.FolderRef, ref)
	exec("jobs.db", `UPDATE jobs SET spec = replace(spec, ?, ?)`, fx.FolderRef, ref)
	exec("jobs.db", `UPDATE copies SET folder = replace(folder, ?, ?)`, fx.FolderRef, ref)
	values := map[string]string{}
	for _, name := range []string{"first key", "script"} {
		v, err := api.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		values[name] = v
		exec("jobs.db", `UPDATE api_keys SET key_hash = ? WHERE name = ?`, api.HashOf(v), name)
	}
	if err := os.WriteFile(filepath.Join(home, tokenFile), []byte(values["first key"]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return fx, values
}

func TestXProcUpgradeFromV075(t *testing.T) {
	t.Parallel()
	work := realTemp(t)
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: shortHome(t), agentEnv: fakeLoginVars(t)}
	fx, keys := data075(t, x.serverHome, work)
	clock := filepath.Join(t.TempDir(), "clock")
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome, "AGENTBUS_TEST_CLOCK_SKEW_FILE="+clock)

	refused := exec.Command(x.bin, "server", "-listen", "127.0.0.1:0")
	refused.Env = env
	out, err := refused.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "is of agentbus 0.7.4 or 0.7.5: run upgrade076, which comes with this release") || strings.Count(strings.TrimSpace(string(out)), "\n") != 0 {
		t.Fatalf("the server on 0.7.5's folder: %v %q, want one sentence naming the program", err, out)
	}
	tool := filepath.Join(t.TempDir(), "upgrade076")
	if out, err := exec.Command("go", "build", "-o", tool, "../../tools/upgrade076").CombinedOutput(); err != nil {
		t.Fatalf("build the program: %v\n%s", err, out)
	}
	// A turn and a command wait: it stops, and names both. Stopped, the upgrade goes on.
	if out, err := exec.Command(tool, x.serverHome).CombinedOutput(); err == nil || !strings.Contains(string(out), "command "+fx.Waiting["shell"]) || !strings.Contains(string(out), "turn "+fx.Waiting["claude"]) {
		t.Fatalf("the upgrade while work waits: %v\n%s", err, out)
	}
	db, err := sql.Open("sqlite", filepath.Join(x.serverHome, "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	// The person's agent Open is called Codex, a turn on claude made Lead, and a timer
	// of a build after 0.7.5 names claude.
	const timer = "on_0123456789abcdef"
	for _, c := range []struct {
		stmt string
		args []any
	}{
		{`UPDATE jobs SET state = 'cancelled', ended = updated WHERE turn IN (?, ?)`, []any{fx.Waiting["shell"], fx.Waiting["claude"]}},
		{`UPDATE agents SET data = json_set(data, '$.name', 'Codex') WHERE id = ?`, []any{fx.Agents["Open"]}},
		{`UPDATE api_keys SET made_by = (SELECT key FROM agents WHERE id = 'claude') WHERE agent = ?`, []any{fx.Agents["Lead"]}},
		{`ALTER TABLE ons ADD COLUMN timer TEXT`, nil},
		{`ALTER TABLE ons ADD COLUMN due INTEGER`, nil},
		{`INSERT INTO ons (id, team, event, subject, session, maker, created, due, timer) SELECT ?1, team, 'timer', '', '', json_object('key', id), ?2, ?3,
			json_object('every', '1h', 'key', id, 'turn', json_object('agent', 'claude', 'prompt', 'look')) FROM api_keys WHERE id = ?4`,
			[]any{timer, time.Now().UnixNano(), time.Now().Add(time.Hour).UnixNano(), fx.Keys["script"]}},
	} {
		if _, err := db.Exec(c.stmt, c.args...); err != nil {
			t.Fatal(c.stmt, err)
		}
	}
	db.Close()
	if out, err := exec.Command(tool, x.serverHome).CombinedOutput(); err != nil || !strings.Contains(string(out), "The name reaches your agent Codex (") ||
		!strings.Contains(string(out), "add the package claude") || !strings.Contains(string(out), "Lead ("+fx.Agents["Lead"]+")") || !strings.Contains(string(out), timer) {
		t.Fatalf("the upgrade: %v\n%s", err, out)
	}

	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","session_id":"new","result":"done"}`)
	addr, cmd, done := x.spawnProc(t, "server", []string{"server", "-listen", "127.0.0.1:0"}, env, reListening)
	x.control = &xControl{env: env, cmd: cmd, done: done}
	x.base, x.tok = "http://"+addr, keys["first key"]

	type answer struct{ Turn string }
	post := func(body map[string]any) (int, answer, string) {
		t.Helper()
		code, raw := doAs(t, x, keys["script"], "POST", "/api/v0/turns", body)
		var a answer
		_ = json.Unmarshal(raw, &a)
		return code, a, string(raw)
	}
	// What was sent before the upgrade, sent again, is the turn it made, which was stopped.
	if code, _, raw := post(map[string]any{"session": fx.Sessions["claude"], "agent": "claude", "prompt": "waits over the upgrade", "idempotency_key": "again-claude"}); code != 409 || !strings.Contains(raw, "the turn was stopped before it started") {
		t.Errorf("claude sent again: %d %s, want the turn it made", code, raw)
	}
	// The record reads as it did.
	for name, want := range map[string]string{"claude": "claude", "the person's line": "shell", "Lead's command": "shell"} {
		if state, _ := x.turnOf(fx.Turns[name]); state != queue.TurnCompleted {
			t.Errorf("%s reads %s, want completed", name, state)
		}
		_, raw := x.get("/api/v0/turns/" + fx.Turns[name])
		if !strings.Contains(string(raw), `"`+want+`"`) {
			t.Errorf("%s no longer says %s: %s", name, want, raw)
		}
	}

	home := t.TempDir()
	if err := os.MkdirAll(stateOf(home), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateOf(home), "folders.json"), []byte(`{"machine":"`+fx.Machine+`","folders":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	x.startRunnerAt(x.base, "box", home, work)
	ended := func(what, session, turn string) {
		t.Helper()
		if state, why := waitEndedState(t, x, turn); state != queue.TurnCompleted {
			t.Errorf("%s: %s %q", what, state, why)
			return
		}
		if l := wallLevelOf(t, x, session, turn); l != "direct" {
			t.Errorf("%s ran in the wall %q, want none", what, l)
		}
	}
	refuse := func(what string, code int, body map[string]any, want string) {
		t.Helper()
		if got, _, raw := post(body); got != code || !strings.Contains(raw, want) {
			t.Errorf("%s: %d %s, want %d with %q", what, got, raw, code, want)
		}
	}
	runs := func(what string, body map[string]any) {
		t.Helper()
		code, a, raw := post(body)
		if code != 202 {
			t.Errorf("%s: %d %s", what, code, raw)
			return
		}
		if session, _ := body["session"].(string); session != "" {
			ended(what, session, a.Turn)
		} else if state, why := waitEndedState(t, x, a.Turn); state != queue.TurnCompleted {
			t.Errorf("%s: %s %q", what, state, why)
		}
	}
	const gone = "takes no more turns: start a new session"
	old := fx.Sessions["claude"]
	runs("a command in the old session", map[string]any{"session": old, "agent": "shell", "prompt": "true"})
	// The person's agent Codex answers to codex; nothing answers to claude.
	runs("codex", map[string]any{"session": fx.Sessions["Open"], "agent": "codex", "prompt": "next"})
	refuse("claude", 400, map[string]any{"agent": "claude", "prompt": "hi"}, "The package claude makes one")
	refuse("the old session", 409, map[string]any{"session": old, "prompt": "next"}, gone)
	refuse("an agent below claude's key", 403, map[string]any{"agent": "Lead", "prompt": "hi"}, "has ended")
	moveClockOn(t, clock, time.Hour+time.Second)
	waitFor(t, "the timer that names claude is skipped", func() bool { return len(x.onControl(event.OnSkipped)) > 0 })
	if s := x.onControl(event.OnSkipped)[0]; s.On.ID != timer || s.On.Reason != queue.SkipRefused || !strings.Contains(s.Error, "The package claude makes one") {
		t.Errorf("on.skipped: %+v %q", s.On, s.Error)
	}
	// With the package the name works again, the timer's too; the old session does not.
	if code, raw := x.post("/api/v0/agents", map[string]any{"from": map[string]any{"package": "claude"}}); code != 201 {
		t.Fatalf("add the package: %d %s", code, raw)
	}
	runs("claude, its package added", map[string]any{"agent": "claude", "prompt": "hi"})
	refuse("the old session by the name", 409, map[string]any{"session": old, "agent": "claude", "prompt": "next"}, gone)
	moveClockOn(t, clock, 2*time.Hour+time.Second)
	waitFor(t, "the timer starts a turn", func() bool { return len(x.timerTurns(timer)) == 1 })
}
