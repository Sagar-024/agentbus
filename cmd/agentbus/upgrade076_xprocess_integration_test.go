//go:build integration

package main

// The upgrade to 0.7.6 across processes, on a data folder 0.7.5 wrote
// (tools/upgrade076/testdata): this build's server refuses the folder in one
// sentence; the program upgrades it; and then what waited runs on a runner, a
// process of its own, and what named claude or shell goes on as it was.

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

	"github.com/staysup/agentbus/api"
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
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome)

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
	_, err = db.Exec(`UPDATE jobs SET state = 'cancelled', ended = updated WHERE turn IN (?, ?)`, fx.Waiting["shell"], fx.Waiting["claude"])
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(tool, x.serverHome).CombinedOutput(); err != nil {
		t.Fatalf("the upgrade: %v\n%s", err, out)
	}

	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","session_id":"new","result":"done"}`)
	addr, cmd, done := x.spawnProc(t, "server", []string{"server", "-listen", "127.0.0.1:0"}, env, reListening)
	x.control = &xControl{env: env, cmd: cmd, done: done}
	x.base, x.tok = "http://"+addr, keys["first key"]

	type answer struct {
		Turn     string
		Existing bool
	}
	post := func(body map[string]any) (int, answer, string) {
		t.Helper()
		code, raw := doAs(t, x, keys["script"], "POST", "/api/v0/turns", body)
		var a answer
		_ = json.Unmarshal(raw, &a)
		return code, a, string(raw)
	}
	// What was sent before the upgrade, sent again, is the turn it made: here one that was
	// stopped, never a second one.
	if code, _, raw := post(map[string]any{"session": fx.Sessions["claude"], "agent": "claude", "prompt": "waits over the upgrade", "idempotency_key": "again-claude"}); code != 409 || !strings.Contains(raw, "stopped before it started") {
		t.Errorf("claude sent again: %d %s, want 409, stopped", code, raw)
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
	// Old sessions go on, by the name and with none.
	for what, body := range map[string]map[string]any{
		"claude, named":  {"session": fx.Sessions["claude"], "agent": "claude", "prompt": "next"},
		"with no agent":  {"session": fx.Sessions["claude"], "prompt": "next"},
		"a command":      {"session": fx.Sessions["claude"], "agent": "shell", "prompt": "true"},
		"claude, afresh": {"agent": "claude", "prompt": "a new session"},
	} {
		code, a, raw := post(body)
		if code != 202 {
			t.Errorf("%s: %d %s", what, code, raw)
			continue
		}
		session, _ := body["session"].(string)
		if session == "" {
			if state, why := waitEndedState(t, x, a.Turn); state != queue.TurnCompleted {
				t.Errorf("%s: %s %q", what, state, why)
			}
			continue
		}
		ended(what, session, a.Turn)
	}
	// The line on codex still matches it, and agy, never used, names its package.
	code, raw := x.do("POST", "/api/v0/turns", map[string]any{"agent": "agy", "prompt": "hi"})
	if code != 400 || !strings.Contains(string(raw), "The package agy makes one") {
		t.Errorf("agy: %d %s, want 400 naming its package", code, raw)
	}
	if code, raw := x.get("/api/v0/agents/codex"); code != 200 || !strings.Contains(string(raw), `"box":"asker"`) {
		t.Errorf("codex: %d %s, want the saved agent", code, raw)
	}
}
