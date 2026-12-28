package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// fixture names what the 0.7.5 folder holds (testdata/makefixture.go.txt).
type fixture struct{ Agents, Sessions, Keys, Turns, Waiting map[string]string }

// folder075 is a data folder 0.7.5 wrote. A session on claude has a turn, and one
// that waits; and was stopped; a person's line and an agent's run_command ran on the shell,
// and a person's command waited and was stopped; codex is named by a key's line alone,
// agy by nothing.
func folder075(t *testing.T) (string, fixture) {
	t.Helper()
	home, fx := folderWaiting(t)
	for _, turn := range fx.Waiting {
		change(t, home, `UPDATE jobs SET state = 'cancelled', ended = updated WHERE turn = ?`, turn)
	}
	return home, fx
}

// folderWaiting is folder075 while the turn and the person's command still wait.
func folderWaiting(t *testing.T) (string, fixture) {
	t.Helper()
	home := t.TempDir()
	f, err := os.Open("testdata/v075.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return home, fx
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
}

func openDB(t *testing.T, home string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// change runs one statement on jobs.db, to shape a folder.
func change(t *testing.T, home, stmt string, args ...any) {
	t.Helper()
	db := openDB(t, home)
	defer db.Close()
	res, err := db.Exec(stmt, args...)
	if err != nil {
		t.Fatal(stmt, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		t.Fatalf("%s: no row", stmt)
	}
}

// rows is what query gives, a line for each row.
func rows(t *testing.T, home, query string, args ...any) []string {
	t.Helper()
	db := openDB(t, home)
	defer db.Close()
	rs, err := db.Query(query, args...)
	if err != nil {
		t.Fatal(query, err)
	}
	defer rs.Close()
	cols, _ := rs.Columns()
	var out []string
	for rs.Next() {
		vals := make([]any, len(cols))
		for i := range vals {
			vals[i] = new(any)
		}
		if err := rs.Scan(vals...); err != nil {
			t.Fatal(err)
		}
		var line []string
		for _, v := range vals {
			line = append(line, fmt.Sprint(*v.(*any)))
		}
		out = append(out, strings.Join(line, "|"))
	}
	return out
}

func one(t *testing.T, home, query string, args ...any) string {
	t.Helper()
	got := rows(t, home, query, args...)
	if len(got) != 1 {
		t.Fatalf("%s: %d rows", query, len(got))
	}
	return got[0]
}

// dump is everything jobs.db holds: its schema and every row.
func dump(t *testing.T, home string) string {
	t.Helper()
	out := rows(t, home, `SELECT name, sql FROM sqlite_master ORDER BY name`)
	for _, table := range rows(t, home, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`) {
		out = append(out, table)
		out = append(out, rows(t, home, `SELECT * FROM "`+table+`" ORDER BY 1, 2`)...)
	}
	return strings.Join(out, "\n")
}

func upgraded(t *testing.T, home string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(home, false, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// refused runs the program, which must refuse with each of want and change
// nothing.
func refused(t *testing.T, home string, want ...string) {
	t.Helper()
	before := dump(t, home)
	err := run(home, false, io.Discard)
	if err == nil {
		t.Fatalf("it ran, want a refusal with %q", want)
	}
	for _, w := range append(want, "othing was changed") {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("it says %q, want %q", err, w)
		}
	}
	if dump(t, home) != before {
		t.Error("the folder changed")
	}
	if copies, _ := filepath.Glob(filepath.Join(home, "*.before-*")); len(copies) > 0 {
		t.Errorf("it wrote %q", copies)
	}
}

// accepted runs the program with the person's word on commands.
func accepted(t *testing.T, home string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(home, true, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// No bare harness is an agent: each row is marked removed and its key ends. It makes
// no agent and no key, what is over reads the same, and it says what used each name.
// Run twice, it changes nothing.
func TestTheUpgrade(t *testing.T) {
	t.Parallel()
	home, fx := folder075(t)
	const over = `SELECT * FROM jobs ORDER BY id`
	was := map[string]string{}
	for _, r := range rows(t, home, `SELECT id, key FROM agents`) {
		id, key, _ := strings.Cut(r, "|")
		was[id] = key
	}
	const same = `SELECT id, name, policy, made_by, agent FROM api_keys ORDER BY id`
	const mine = `SELECT * FROM agents WHERE data IS NOT NULL ORDER BY id`
	ended, keys, own := rows(t, home, over), rows(t, home, same), rows(t, home, mine)
	if len(ended) < 6 || len(own) != 2 {
		t.Fatalf("%d turns and %d agents in the fixture", len(ended), len(own))
	}
	said := upgraded(t, home)
	for what, same := range map[string]bool{
		"the turns":             slices.Equal(ended, rows(t, home, over)),
		"the keys":              slices.Equal(keys, rows(t, home, same)),
		"the person's agents":   slices.Equal(own, rows(t, home, mine)),
		"the agents' ids":       len(rows(t, home, `SELECT id FROM agents`)) == len(was),
		"an agent's own change": len(rows(t, home, `SELECT id FROM agent_changes WHERE due > 0`)) == 0,
	} {
		if !same {
			t.Errorf("%s changed", what)
		}
	}
	q, err := queue.Open(filepath.Join(home, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	saved, err := agents.Open(q, event.Owner{Kind: event.OwnerPerson, ID: "own_0123456789abcdef"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(saved.List()); got != 2 { // Lead and Open
		t.Errorf("%d agents, want the person's 2", got)
	}
	for _, id := range []string{"claude", "codex", "agy", "shell"} {
		if err := q.Live(queue.DefaultTeam, was[id]); !errors.Is(err, queue.ErrTreeRevoked) {
			t.Errorf("%s's key: %v, want it ended", id, err)
		}
		if id == "shell" {
			if a, err := saved.Resolve("shell"); err != nil || a.ID != "" {
				t.Errorf("shell: %+v %v, want a command", a, err)
			}
		} else if _, err := saved.Resolve(ids.AgentID(id)); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: %v, want no such agent", id, err)
		}
	}
	for _, want := range []string{
		"claude no longer runs by itself. What named it: turns, such as " + fx.Turns["claude"] + "; sessions. To use the name, add the package claude: in a copy by default, or with mode direct",
		"Its old sessions stay to read, and take no more turns.",
		"codex no longer runs by itself. What named it: a line of key " + fx.Keys["no codex"] + " forbid startTurn on Agent::codex. To use the name, add the package codex",
		"agy was never used here by its name, and is no agent. To use the name, add the package agy", "shell runs commands, and is no agent"} {
		if !strings.Contains(said, want) {
			t.Errorf("it does not say %q:\n%s", want, said)
		}
	}
	for _, no := range []string{"lines of its own", "end with its own", "imers"} {
		if strings.Contains(said, no) {
			t.Errorf("it says %q of what is not there:\n%s", no, said)
		}
	}
	// The record is owed the end of each key.
	owed := map[string]bool{}
	if _, err := q.SettleDue(100, func(d queue.Due) error {
		if d.What == queue.DueKeyRevoked {
			owed[d.APIKey.ID] = true
		}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	for id, key := range was {
		if bare := !strings.HasPrefix(id, "a_"); owed[key] != bare {
			t.Errorf("the record is owed the end of %s's key: %v, want %v", id, owed[key], bare)
		}
	}
	after := dump(t, home)
	if again := upgraded(t, home); !strings.Contains(again, "upgraded already") || dump(t, home) != after {
		t.Errorf("a second run: %q, want nothing changed", again)
	}
}

// says upgrades home, which must say each of want and none of no.
func says(t *testing.T, home string, want []string, no ...string) {
	t.Helper()
	said := upgraded(t, home)
	for _, w := range want {
		if !strings.Contains(said, w) {
			t.Errorf("it does not say %q:\n%s", w, said)
		}
	}
	for _, n := range no {
		if strings.Contains(said, n) {
			t.Errorf("it says %q:\n%s", n, said)
		}
	}
}

// The person's agent of a harness's name, ignoring case, answers to it and is left as
// it is.
func TestANameAnAgentHolds(t *testing.T) {
	t.Parallel()
	const rename = `UPDATE agents SET data = json_set(data, '$.name', 'Claude') WHERE id = ?`
	home, fx := folder075(t)
	open := fx.Agents["Open"]
	change(t, home, rename, open)
	const row = `SELECT data, key, state FROM agents WHERE id = ?`
	mine := one(t, home, row, open)
	says(t, home, []string{"The name reaches your agent Claude (" + open + ") now."}, "add the package claude")
	if got := one(t, home, row, open); got != mine {
		t.Errorf("the person's agent changed: %s", got)
	}
}

// What a turn on a bare harness made is below its key and ends with it: each key and
// agent is named, one that had ended is not. Of the shell too.
func TestWhatEndsWithTheKey(t *testing.T) {
	t.Parallel()
	const under = `UPDATE api_keys SET made_by = (SELECT key FROM agents WHERE id = ?) WHERE id = ?`
	for _, of := range []string{"claude", "shell"} {
		home, fx := folder075(t)
		lead, open := fx.Agents["Lead"], fx.Agents["Open"]
		change(t, home, under, of, fx.Keys["script"])
		change(t, home, under, of, fx.Keys["no codex"])
		change(t, home, `UPDATE api_keys SET revoked = 1 WHERE id = ?`, fx.Keys["no codex"])
		// Lead's key is one further down.
		change(t, home, `UPDATE api_keys SET made_by = ? WHERE agent = ?`, fx.Keys["script"], lead)
		says(t, home, []string{"which end with its own: script (" + fx.Keys["script"] + ").", "they take no more turns: Lead (" + lead + ")."},
			"Open ("+open+")", "no codex (")
	}
}

// Each live timer that names a bare harness, works in its session, or asks with a key
// that ends, is named with what becomes of it.
func TestTimersOnABareName(t *testing.T) {
	t.Parallel()
	folder := func() (string, fixture) {
		home, fx := folder075(t)
		db := openDB(t, home)
		defer db.Close()
		if _, err := db.Exec(`ALTER TABLE ons ADD COLUMN timer TEXT`); err != nil {
			t.Fatal(err)
		}
		for id, o := range map[string]struct{ key, agent, session, off string }{
			"on_name": {fx.Keys["script"], "Claude", "", ""}, "on_session": {fx.Keys["script"], "", fx.Sessions["claude"], ""},
			"on_key": {one(t, home, `SELECT key FROM agents WHERE id = 'claude'`), "Lead", "", ""}, "on_other": {fx.Keys["script"], "Lead", "", ""},
			"on_off": {fx.Keys["script"], "claude", "", "1"},
		} {
			if _, err := db.Exec(`INSERT INTO ons (id, team, event, subject, session, maker, created, off, timer) SELECT ?, team, 'timer', '', ?, '{}', 1, NULLIF(?, ''),
				json_object('key', ?, 'turn', json_object('agent', ?)) FROM api_keys LIMIT 1`, id, o.session, o.off, o.key, o.agent); err != nil {
				t.Fatal(err)
			}
		}
		return home, fx
	}
	home, _ := folder()
	const stop = "These timers start nothing more: on_key, on_session. Set them again."
	says(t, home, []string{"; timers.", stop, "Timers that name it start nothing until you do that: on_name."}, "on_other", "on_off")
	home, fx := folder()
	change(t, home, `UPDATE agents SET data = json_set(data, '$.name', 'CLAUDE') WHERE id = ?`, fx.Agents["Open"])
	says(t, home, []string{stop, "Timers that name it start that agent now: on_name."}, "on_other", "on_off")
}

// The shell's key bounded every command. Where it had ended, the program stops,
// and goes on with the person's word.
func TestAShellKeyThatEnded(t *testing.T) {
	t.Parallel()
	home, _ := folder075(t)
	change(t, home, `UPDATE api_keys SET revoked = 1 WHERE agent = 'shell'`)
	shell := one(t, home, `SELECT id FROM api_keys WHERE agent = 'shell'`)
	refused(t, home, shell+" has ended", "forbid runCommand and runShell", acceptFlag)
	if said := accepted(t, home); !strings.Contains(said, "That key had ended before") {
		t.Errorf("it says\n%s", said)
	}
}

// Where it, or a key above it, held lines that no caller's key has, the same.
func TestAShellKeyWithLines(t *testing.T) {
	t.Parallel()
	const between = `INSERT INTO api_keys (id, team, name, created, policy, made_by) SELECT 'key_between', team, 'between', created, ?, made_by FROM api_keys WHERE agent = 'shell'`
	for _, c := range []struct {
		name, lines string
		above       bool
	}{
		{"a forbid of the box", `{"forbid":[{"action":"box"}]}`, false},
		{"a forbid of something else", `{"forbid":[{"action":"send"}]}`, false},
		{"an allow of nothing", `{"allow":[]}`, false},
		{"lines that cannot be read", `?`, false},
		{"a key above it", `{"forbid":[{"action":"box"}]}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			home, _ := folder075(t)
			holds := one(t, home, `SELECT id FROM api_keys WHERE agent = 'shell'`)
			if c.above {
				holds = "key_between"
				change(t, home, between, c.lines)
				change(t, home, `UPDATE api_keys SET made_by = 'key_between' WHERE agent = 'shell'`)
			} else {
				change(t, home, `UPDATE api_keys SET policy = ? WHERE agent = 'shell'`, c.lines)
			}
			refused(t, home, holds, c.lines, "forbid runCommand and runShell", acceptFlag)
			accepted(t, home)
		})
	}
}

// Lines on the root bind every caller as they bound the shell: no word is asked.
func TestLinesAboveEveryCallerAskNothing(t *testing.T) {
	t.Parallel()
	home, _ := folder075(t)
	change(t, home, `UPDATE api_keys SET policy = '{"forbid":[{"action":"box"}]}' WHERE made_by IS NULL`)
	upgraded(t, home)
}

func TestTheCommandLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args       string
		home       string
		accept, ok bool
	}{
		{"/d", "/d", false, true}, {acceptFlag + " /d", "/d", true, true}, {"/d " + acceptFlag, "/d", true, true},
		{"", "", false, false}, {acceptFlag, "", true, false}, {"/d /e", "", false, false}, {"--other /d", "", false, false}, {"-h", "", false, false},
	} {
		if home, accept, ok := arguments(strings.Fields(c.args)); home != c.home || accept != c.accept || ok != c.ok {
			t.Errorf("%q: %q %v %v", c.args, home, accept, ok)
		}
	}
}

// A stop before any write leaves the folder as it was, and the next run does it.
func TestAStopChangesNothing(t *testing.T) {
	t.Parallel()
	home, _ := folder075(t)
	before := dump(t, home)
	for n := 1; ; n++ {
		u := &upgrade{home: home, out: io.Discard, clock: clock.Now, stopAt: n}
		err := u.run()
		if err == nil {
			if n < 8 {
				t.Errorf("only %d writes", n-1)
			}
			return
		}
		if !errors.Is(err, errStopped) {
			t.Fatal(err)
		}
		if dump(t, home) != before {
			t.Fatalf("stopped before write %d, the folder changed", n)
		}
	}
}

func TestItRefuses(t *testing.T) {
	t.Parallel()
	t.Run("another shape", func(t *testing.T) {
		for shape, want := range map[string]string{"0.7.3": "run its upgrade074", "9.9.9": "a release this program does not know"} {
			home, _ := folder075(t)
			change(t, home, `UPDATE meta SET value = ? WHERE key = 'shape'`, shape)
			refused(t, home, want)
		}
	})
	t.Run("a turn that runs", func(t *testing.T) {
		home, fx := folder075(t)
		change(t, home, `UPDATE jobs SET state = 'running', ended = NULL WHERE turn = ?`, fx.Waiting["claude"])
		refused(t, home, "work has not ended: turn "+fx.Waiting["claude"])
	})
	t.Run("a turn and a command that wait", func(t *testing.T) {
		home, fx := folderWaiting(t)
		refused(t, home, "turn "+fx.Waiting["claude"]+" of session ", " waits; ", "let it end or stop it")
		change(t, home, `UPDATE jobs SET state = 'cancelled', ended = updated WHERE turn = ?`, fx.Waiting["claude"])
		refused(t, home, "work has not ended: command "+fx.Waiting["shell"], " waits. Start the release you had again, let it end or stop it")
		change(t, home, `UPDATE jobs SET kind = 'exec', spec = json_remove(spec, '$.agent') WHERE turn = ?`, fx.Waiting["shell"])
		refused(t, home, "work has not ended: command "+fx.Waiting["shell"], " waits")
		change(t, home, `UPDATE jobs SET state = 'cancelled', ended = updated WHERE turn = ?`, fx.Waiting["shell"])
		upgraded(t, home)
	})
	t.Run("a workspace made for a command, with nothing waiting in it", func(t *testing.T) {
		home, fx := folder075(t)
		ws := one(t, home, `SELECT json_extract(spec, '$.workspace') FROM jobs WHERE turn = ?`, fx.Waiting["claude"])
		frozen(t, home, ws)
		if said := upgraded(t, home); !strings.Contains(said, "never made a copy of their own: "+ws+".") {
			t.Errorf("it says %q", said)
		}
	})
	t.Run("an update that runs", func(t *testing.T) {
		home, _ := folder075(t)
		change(t, home, `INSERT INTO jobs (id, team, request_hash, links, kind, state, spec, created, updated)
			SELECT 'j_update', team, request_hash, links, 'update', 'running', '{"workspace":"ws_1"}', created, updated FROM jobs LIMIT 1`)
		refused(t, home, "work has not ended: the update of workspace ws_1 runs")
		change(t, home, `UPDATE jobs SET state = 'failed', reason = 'runner_lost', ended = 1, result = '{"outcome_due":true}' WHERE id = 'j_update'`)
		refused(t, home, "the update of workspace ws_1 ended and is not in the record yet")
		change(t, home, `UPDATE jobs SET state = 'queued', ended = NULL, result = '' WHERE id = 'j_update'`)
		upgraded(t, home)
	})
	t.Run("agentbus runs", func(t *testing.T) {
		home, _ := folder075(t)
		lock, err := os.OpenFile(filepath.Join(home, "events.db.lock"), os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		refused(t, home, "agentbus is running")
	})
	t.Run("no data", func(t *testing.T) {
		if err := run(t.TempDir(), false, io.Discard); err == nil || !strings.Contains(err.Error(), "holds no jobs.db") {
			t.Errorf("an empty folder: %v", err)
		}
	})
}

// frozen makes workspace ws one 0.7.5 made from a copy as it was at a command's
// call, whose own copy was never made.
func frozen(t *testing.T, home, ws string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE events SET data = json_set(data, '$.made_from', json('{"workspace":"ws_0123456789abcdef","checkpoint":"cp_0123456789abcdef"}'))
		WHERE kind = 'workspace.created' AND json_extract(data, '$.workspace') = ?`, ws); err != nil {
		t.Fatal(err)
	}
	change(t, home, `DELETE FROM copies WHERE id = ?`, ws)
}

// A workspace made for a command that never made its copy, with nothing waiting
// in it, does not stop the upgrade: it is named. One that made its copy, and one
// that is closed, are not.
func TestWorkspacesMadeForCommands(t *testing.T) {
	t.Parallel()
	home, _ := folder075(t)
	all := rows(t, home, `SELECT id FROM copies WHERE id NOT IN (SELECT COALESCE(json_extract(spec, '$.workspace'), '') FROM jobs WHERE ended IS NULL) ORDER BY id`)
	if len(all) < 3 {
		t.Fatalf("the fixture has %d workspaces with nothing waiting, want 3", len(all))
	}
	named, made, closed := all[0], all[1], all[2]
	frozen(t, home, named)
	frozen(t, home, closed)
	st, err := store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Append(event.Event{ID: "e_closed", Kind: event.WorkspaceClosed, Workspace: closed}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	said := upgraded(t, home)
	if !strings.Contains(said, "never made a copy of their own: "+named+". Nothing waits in them.") || strings.Contains(said, made) || strings.Contains(said, closed) {
		t.Errorf("it says %q, want %s named alone", said, named)
	}
	other, _ := folder075(t)
	if said := upgraded(t, other); strings.Contains(said, "made for commands") {
		t.Errorf("with none it says %q", said)
	}
}

// A workspace whose last update failed is named, whatever the reason: the older
// release could fail with the merge in the copy (Codex and Agy, 2026-12-28). One
// that updated, discarded or closed after it is not; an update that met a conflict
// changes nothing.
func TestWorkspacesWhoseUpdateFailed(t *testing.T) {
	t.Parallel()
	home, _ := folder075(t)
	st, err := store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	add := func(ws string, e event.Event) {
		e.ID, e.Workspace = "e_"+ws+"_"+string(e.Kind)+e.Session, ws
		if _, _, err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	failed := event.Event{Kind: event.WorkspaceFailed, Failed: &event.Failed{Action: "update", Error: "the runner stopped answering"}}
	updated := func(result string) event.Event {
		return event.Event{Kind: event.WorkspaceUpdated, Updated: &event.Updated{Result: result}}
	}
	for ws, after := range map[string][]event.Event{
		"ws_a_failed":   nil,
		"ws_b_conflict": {updated("conflict")},
		"ws_c_updated":  {updated("updated")},
		"ws_d_merged":   {updated("merged")},
		"ws_e_discard":  {{Kind: event.WorkspaceDiscarded, Discarded: &event.Discarded{}}},
		"ws_f_closed":   {{Kind: event.WorkspaceClosed}},
	} {
		add(ws, failed)
		for _, e := range after {
			add(ws, e)
		}
	}
	failed.Session = "again" // it failed twice, and only the last counts
	add("ws_c_updated", failed)
	add("ws_c_updated", event.Event{Kind: event.WorkspaceUpdated, Session: "again", Updated: &event.Updated{Result: "updated"}})
	add("", failed)
	add("ws_g_other", event.Event{Kind: event.WorkspaceFailed, Failed: &event.Failed{Action: "close", Error: "no"}})
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if said := upgraded(t, home); !strings.Contains(said, "The last update of these workspaces failed: ws_a_failed, ws_b_conflict.") {
		t.Errorf("it says %q", said)
	}
	other, _ := folder075(t)
	if said := upgraded(t, other); strings.Contains(said, "last update") {
		t.Errorf("with none it says %q", said)
	}
}
