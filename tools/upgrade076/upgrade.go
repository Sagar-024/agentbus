package main

import (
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
	"time"

	_ "modernc.org/sqlite"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// builtIn is the state 0.7.4 and 0.7.5 gave the row of a harness that a turn
// could name by itself.
const builtIn = "builtin"

// upgrade is one run on the data folder home.
type upgrade struct {
	home string
	// accept is acceptFlag: commands run on their callers' keys.
	accept bool
	out    io.Writer
	// stopAt, in tests, fails the run before that write, from 1.
	stopAt, writes int
	clock          func() time.Time

	now time.Time
	// sessions is what each session names as its agent, by the session.
	sessions map[string]string
	// frozen are the workspaces made from a copy as it was at a command's call
	// (frozenMark), still open, that never made a copy of their own. 0.7.6 does
	// not read what 0.7.5 kept of that moment.
	frozen []string
	// failed are the open workspaces whose last update failed. An older release
	// kept no record in the copy of a merge between turns, and could fail with one
	// in it, so the folder's own content may show there as a session's work.
	failed []string
	rows   []row
	agents []agent
	keys   []key
	timers []timer
	// due is the last mark given to an event the record is owed, from the
	// highest one still due before (queue/due.go).
	due int
}

// row is one built-in row, and its key's id.
type row struct{ id, key string }

// agent is one of the person's saved agents.
type agent struct{ id, name, key string }

// timer is one live timer: the key it asks with, and the agent and the session its
// turn names.
type timer struct{ id, key, agent, session string }

// key is one key as jobs.db keeps it.
type key struct {
	id, by, col string
	name, agent string
	ended       bool
	spec        *policy.Spec // nil when its lines cannot be read
}

// frozenMark starts the checkpoint 0.7.5 took of a copy for a command's.
const frozenMark = "cp_"

var errStopped = errors.New("stopped by a test")

func (u *upgrade) run() error {
	u.now = u.clock().UTC()
	jobs := filepath.Join(u.home, "jobs.db")
	if _, err := os.Stat(jobs); err != nil {
		return fmt.Errorf("%s holds no jobs.db: name the data folder of agentbus up or agentbus server", u.home)
	}
	// The service holds this lock while it runs. Held here, none starts
	// before this is done.
	lock, err := os.OpenFile(filepath.Join(u.home, "events.db.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("the data folder's lock could not be opened: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("agentbus is running on this data folder: stop it, then run this again. Nothing was changed")
	}
	switch err := queue.CheckShape(jobs); {
	case err == nil:
		fmt.Fprintln(u.out, "This data folder is upgraded already. Nothing was changed.")
		return nil
	case errors.Is(err, queue.ErrTooOld):
		return errors.New("this data folder is from before agentbus 0.7.4: install 0.7.5 and run its upgrade074 on the folder, then run this again. Nothing was changed")
	case errors.Is(err, queue.ErrOtherShape):
		return errors.New("this data folder is of a release this program does not know, such as a later one. Nothing was changed")
	case !errors.Is(err, queue.ErrNotUpgraded):
		return err
	}
	if err := u.readRecord(filepath.Join(u.home, "events.db")); err != nil {
		return fmt.Errorf("the record could not be read, so this could not say which names its sessions use, and nothing was changed: %w", err)
	}
	db, err := queue.OpenFile(jobs, false)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := u.neverOpened(db); err != nil {
		return err
	}
	if err := u.noneRuns(db); err != nil {
		return err
	}
	if err := u.plan(db); err != nil {
		return err
	}
	saved := jobs + ".before-0.7.6-" + u.now.Format("20060102T150405.000000000")
	if _, err := db.Exec(`VACUUM INTO ?`, saved); err != nil {
		return fmt.Errorf("jobs.db could not be copied, so nothing was changed: %w", err)
	}
	if err := os.Chmod(saved, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(u.out, "Copied jobs.db to %s.\n", saved)

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	said, err := u.write(tx)
	if err != nil {
		return fmt.Errorf("nothing was changed: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("nothing was changed: %w", err)
	}
	fmt.Fprintf(u.out, "%s\nDone. Start agentbus again.\nTo go back: stop agentbus. Move jobs.db out of the data folder, and jobs.db-wal and jobs.db-shm if they are there. Copy %s to jobs.db, and start the release you had.\n", said, saved)
	return nil
}

// readRecord reads, from the record at path, what each session names as its agent,
// and the workspaces to tell of.
func (u *upgrade) readRecord(path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	db, err := queue.OpenFile(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := each(db, func(scan func(...any) error) error {
		var id string
		err := scan(&id)
		u.frozen = append(u.frozen, id)
		return err
	}, `SELECT json_extract(c.data, '$.workspace') FROM events c WHERE c.kind = ? AND substr(json_extract(c.data, '$.made_from.checkpoint'), 1, ?) = ?
		AND NOT EXISTS (SELECT 1 FROM events x WHERE x.kind = ? AND json_extract(x.data, '$.workspace') = json_extract(c.data, '$.workspace')) ORDER BY c.seq`,
		string(event.WorkspaceCreated), len(frozenMark), frozenMark, string(event.WorkspaceClosed)); err != nil {
		return err
	}
	if err := each(db, func(scan func(...any) error) error {
		var id string
		err := scan(&id)
		u.failed = append(u.failed, id)
		return err
	}, `WITH last AS (SELECT json_extract(data, '$.workspace') AS ws, MAX(seq) AS seq FROM events
			WHERE kind = ? AND json_extract(data, '$.failed.action') = 'update' GROUP BY ws)
		SELECT ws FROM last f WHERE COALESCE(ws, '') != ''
		AND NOT EXISTS (SELECT 1 FROM events x WHERE json_extract(x.data, '$.workspace') = f.ws AND x.kind IN (?, ?, ?) AND x.seq > f.seq
			AND COALESCE(json_extract(x.data, '$.updated.result'), '') != 'conflict') ORDER BY ws`,
		string(event.WorkspaceFailed), string(event.WorkspaceClosed), string(event.WorkspaceDiscarded), string(event.WorkspaceUpdated)); err != nil {
		return err
	}
	u.sessions = map[string]string{}
	return each(db, func(scan func(...any) error) error {
		var session, agent string
		err := scan(&session, &agent)
		u.sessions[session] = agent
		return err
	}, `SELECT COALESCE(json_extract(data, '$.session'), ''), COALESCE(json_extract(data, '$.agent_id'), '') FROM events WHERE kind = ?`, string(event.SessionAgent))
}

// each reads every row query gives.
func each(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, read func(scan func(...any) error) error, query string, args ...any) error {
	rows, err := db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := read(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// neverOpened keeps, of u.frozen, the workspaces with no copy of their own.
func (u *upgrade) neverOpened(db *sql.DB) error {
	return each(db, func(scan func(...any) error) error {
		var id string
		err := scan(&id)
		u.frozen = slices.DeleteFunc(u.frozen, func(w string) bool { return w == id })
		return err
	}, `SELECT id FROM copies`)
}

// noneRuns refuses while a turn, a command or an update runs: the older release
// started it, and it would end under other rules. So does an update whose end that
// release has not recorded yet. A turn or a command may not wait either: the older
// release did not write down every key it was asked through, so the end of one would
// not reach it. An update that waits goes on after the upgrade.
func (u *upgrade) noneRuns(db *sql.DB) error {
	var which []string
	err := each(db, func(scan func(...any) error) error {
		var id, kind, state, session, harness, workspace string
		if err := scan(&id, &kind, &state, &session, &harness, &workspace); err != nil {
			return err
		}
		what := "turn " + id
		if kind == queue.KindExec || agents.IsCommand(harness) {
			what = "command " + id
		}
		if kind == queue.KindUpdate {
			what = "the update of workspace " + workspace
		}
		if session != "" {
			what += " of session " + session
		}
		switch state {
		case queue.Failed, queue.Cancelled:
			what += " ended and is not in the record yet"
		case queue.Taken:
			what += " is being set up"
		case queue.Running:
			what += " runs"
		default:
			if kind == queue.KindUpdate {
				return nil
			}
			what += " waits"
		}
		which = append(which, what)
		return nil
	}, `SELECT COALESCE(turn, id), kind, state, COALESCE(session, ''), COALESCE(json_extract(spec, '$.agent'), ''),
		COALESCE(NULLIF(json_extract(spec, '$.workspace'), ''), session, '') FROM jobs
		WHERE kind IN (?, ?, ?) AND ended IS NULL
			OR kind = ? AND ended IS NOT NULL AND json_extract(COALESCE(NULLIF(result, ''), '{}'), '$.outcome_due')
		ORDER BY created, id`, queue.KindTurn, queue.KindExec, queue.KindUpdate, queue.KindUpdate)
	if err != nil || len(which) == 0 {
		return err
	}
	return errors.New("work has not ended: " + strings.Join(which, "; ") + ". Start the release you had again, let it end or stop it, stop agentbus, then run this again. Nothing was changed")
}

// exec is one write.
func (u *upgrade) exec(tx *sql.Tx, query string, args ...any) error {
	if u.writes++; u.writes == u.stopAt {
		return errStopped
	}
	_, err := tx.Exec(query, args...)
	return err
}

// owe is the mark of the next event the record is owed.
func (u *upgrade) owe() int {
	u.due++
	return u.due
}

// write does the whole upgrade in tx, and answers what it did.
func (u *upgrade) write(tx *sql.Tx) (string, error) {
	var err error
	if u.due, err = queue.HighestDue(tx); err != nil {
		return "", err
	}
	var said strings.Builder
	for _, r := range u.rows {
		if err := u.end(tx, r, &said); err != nil {
			return "", err
		}
	}
	if len(u.frozen) > 0 {
		fmt.Fprintf(&said, "These workspaces were made for commands and never made a copy of their own: %s. Nothing waits in them. A first turn there may take the source's files as they are then, not as they were at the call: it does when the source's copy keeps no history. Close them if you do not need them.\n", strings.Join(u.frozen, ", "))
	}
	if len(u.failed) > 0 {
		fmt.Fprintf(&said, "The last update of these workspaces failed: %s. A copy there may hold content your folder had then, and after a turn there (already, if one ran since) that shows as the session's change, so an apply could write it back over yours. Check the changes it shows now and apply what you want, then close the workspace: that removes the copy with what is not applied, and the next turn starts from your folder as it is. If changes or apply are refused there because an update is not recorded, close it too: a turn or an update that conflicts does not settle an update of the older release.\n", strings.Join(u.failed, ", "))
	}
	// The last write: the folder has the new shape.
	return said.String(), u.exec(tx, `UPDATE meta SET value = ? WHERE key = ?`, queue.Shape, queue.ShapeKey)
}

// plan reads the folder, writing nothing. It refuses what would let a command do
// more than it could before.
func (u *upgrade) plan(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := u.read(tx); err != nil {
		return err
	}
	for _, r := range u.rows {
		if agents.IsCommand(r.id) {
			if err := u.commandsBound(r); err != nil {
				return err
			}
		}
	}
	return nil
}

// commandsBound refuses, without the person's word, when row r's key bounded
// commands as their callers' keys do not: it has ended, or it or a key above it
// holds lines, and that key is not above every key that can ask.
func (u *upgrade) commandsBound(r row) error {
	if u.accept {
		return nil
	}
	var found []string
	for _, k := range u.chain(r.key) {
		if !k.ended && policy.Everything([]policy.Link{{Key: k.id, Spec: k.spec}}) || u.bindsEveryCaller(r.key, k.id) {
			continue
		}
		what := "the key " + k.id + ", above it,"
		if k.id == r.key {
			what = "its key " + k.id
		}
		if k.ended {
			found = append(found, what+" has ended, which stopped every command")
		} else {
			found = append(found, what+" holds the lines "+k.col)
		}
	}
	if len(found) == 0 {
		return nil
	}
	return errors.New(r.id + " runs commands, and from 0.7.6 a command acts with the key of whoever asks for it. Here " + strings.Join(found, "; and ") +
		". That would bind no command any more, so commands could do what they could not. Start the release you had, and put what you still want on the keys that ask, each agent's own too: " +
		"forbid runCommand and runShell on the keys that may run no command, and forbid box on those whose commands must stay in the box. " +
		"Stop agentbus, then run this again with " + acceptFlag + ". Nothing was changed")
}

// chain is key id and every key above it, from id up.
func (u *upgrade) chain(id string) (out []key) {
	for id != "" && !slices.ContainsFunc(out, func(k key) bool { return k.id == id }) {
		k := u.key(id)
		out = append(out, k)
		id = k.by
	}
	return out
}

// bindsEveryCaller says key id is above, or is, every live key but the shell's
// own: what it says then binds whoever asks for a command, as before.
func (u *upgrade) bindsEveryCaller(shell, id string) bool {
	for _, k := range u.keys {
		if k.id == shell {
			continue
		}
		up := u.chain(k.id)
		live := !slices.ContainsFunc(up, func(k key) bool { return k.ended })
		if live && !slices.ContainsFunc(up, func(k key) bool { return k.id == id }) {
			return false
		}
	}
	return true
}

func (u *upgrade) read(tx *sql.Tx) error {
	err := each(tx, func(scan func(...any) error) error {
		var id, state, key string
		var data sql.NullString
		if err := scan(&id, &data, &state, &key); err != nil {
			return err
		}
		switch state {
		case builtIn:
			u.rows = append(u.rows, row{id: id, key: key})
		case agentrow.Saved:
			var f struct{ Name string }
			if json.Unmarshal([]byte(data.String), &f) != nil {
				return fmt.Errorf("the stored agent %q cannot be read", id)
			}
			u.agents = append(u.agents, agent{id: id, name: f.Name, key: key})
		}
		return nil
	}, `SELECT id, data, state, key FROM agents ORDER BY ord, id`)
	if err != nil {
		return err
	}
	err = each(tx, func(scan func(...any) error) error {
		var k key
		if err := scan(&k.id, &k.by, &k.name, &k.agent, &k.ended, &k.col); err != nil {
			return err
		}
		if spec, err := queue.ColumnSpec(k.col); err == nil {
			k.spec = &spec
		}
		u.keys = append(u.keys, k)
		return nil
	}, `SELECT id, COALESCE(made_by, ''), name, COALESCE(agent, ''), revoked IS NOT NULL, policy FROM api_keys ORDER BY created, rowid`)
	if err != nil {
		return err
	}
	// Only a build after 0.7.5 keeps timers.
	var timers bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM pragma_table_info('ons') WHERE name = 'timer')`).Scan(&timers); err != nil || !timers {
		return err
	}
	return each(tx, func(scan func(...any) error) error {
		var t timer
		err := scan(&t.id, &t.key, &t.agent, &t.session)
		u.timers = append(u.timers, t)
		return err
	}, `SELECT id, COALESCE(json_extract(timer, '$.key'), json_extract(action, '$.key'), ''), COALESCE(json_extract(timer, '$.turn.agent'), ''), session
		FROM ons WHERE off IS NULL AND timer IS NOT NULL ORDER BY created, id`)
}

// key is the key with this id.
func (u *upgrade) key(id string) key {
	for _, k := range u.keys {
		if k.id == id {
			return k
		}
	}
	return key{id: id, ended: true}
}

// lineOn is the first live key's line that names the agent called name, or "".
func (u *upgrade) lineOn(name string) string {
	for _, k := range u.keys {
		if k.ended || k.spec == nil {
			continue
		}
		if lines := k.spec.Naming(policy.Agent, name); len(lines) > 0 {
			return "key " + k.id + " " + lines[0]
		}
	}
	return ""
}

// usedBy is what of this install named row r's harness as an agent.
func (u *upgrade) usedBy(tx *sql.Tx, r row) (used []string, err error) {
	var turn string
	err = tx.QueryRow(`SELECT turn FROM jobs WHERE kind = ? AND COALESCE(json_extract(spec, '$.agent_id'), '') = '' AND json_extract(spec, '$.agent') = ? LIMIT 1`,
		queue.KindTurn, r.id).Scan(&turn)
	if err == nil {
		used = append(used, "turns, such as "+turn)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	for _, agent := range u.sessions {
		if agent == r.id {
			used = append(used, "sessions")
			break
		}
	}
	if line := u.lineOn(r.id); line != "" {
		used = append(used, "a line of "+line)
	}
	if slices.ContainsFunc(u.timers, func(t timer) bool { return strings.EqualFold(t.agent, r.id) }) {
		used = append(used, "timers")
	}
	return used, nil
}

// below says key id is under row r's key, and ends with it: no key between them, nor
// itself, had ended before.
func (u *upgrade) below(r row, id string) bool {
	for _, k := range u.chain(id) {
		if k.ended {
			return false
		}
		if k.id == r.key {
			return true
		}
	}
	return false
}

// tellName says what named row r's harness, and what the name reaches now.
func (u *upgrade) tellName(tx *sql.Tx, r row, said *strings.Builder) error {
	used, err := u.usedBy(tx, r)
	if err != nil {
		return err
	}
	if len(used) == 0 {
		fmt.Fprintf(said, "%s was never used here by its name, and is no agent.", r.id)
	} else {
		fmt.Fprintf(said, "%s no longer runs by itself. What named it: %s.", r.id, strings.Join(used, "; "))
	}
	timers := "start nothing until you do that"
	if i := slices.IndexFunc(u.agents, func(a agent) bool { return strings.EqualFold(a.name, r.id) }); i >= 0 {
		fmt.Fprintf(said, " The name reaches your agent %s (%s) now.\n", u.agents[i].name, u.agents[i].id)
		timers = "start that agent now"
	} else {
		fmt.Fprintf(said, " To use the name, add the package %s: in a copy by default, or with mode direct to work in your folder as before.\n", r.id)
	}
	if slices.Contains(used, "sessions") {
		fmt.Fprintf(said, "  Its old sessions stay to read, and take no more turns. Start new ones.\n")
	}
	var named []string
	for _, t := range u.timers {
		if strings.EqualFold(t.agent, r.id) && !u.stops(r, t) {
			named = append(named, t.id)
		}
	}
	if len(named) > 0 {
		fmt.Fprintf(said, "  Timers that name it %s: %s. Set them again if you want another.\n", timers, strings.Join(named, ", "))
	}
	return nil
}

// stops says timer t starts nothing more once row r is no agent: it works in a
// session of r's, or asks with a key that ends with r's.
func (u *upgrade) stops(r row, t timer) bool {
	return t.session != "" && u.sessions[t.session] == r.id && !agents.IsCommand(r.id) || u.below(r, t.key)
}

// tellBelow says what else stops with row r's key: the keys its turns made, the
// agents on them, and timers.
func (u *upgrade) tellBelow(r row, said *strings.Builder) {
	var keys, saved, timers []string
	for _, k := range u.keys {
		if k.id == r.key || !u.below(r, k.id) {
			continue
		}
		if i := slices.IndexFunc(u.agents, func(a agent) bool { return a.key == k.id }); i >= 0 {
			saved = append(saved, u.agents[i].name+" ("+u.agents[i].id+")")
		} else if k.agent == "" {
			keys = append(keys, k.name+" ("+k.id+")")
		}
	}
	for _, t := range u.timers {
		if u.stops(r, t) {
			timers = append(timers, t.id)
		}
	}
	if len(keys) > 0 {
		fmt.Fprintf(said, "  Its turns made these keys, which end with its own: %s. Make new ones.\n", strings.Join(keys, ", "))
	}
	if len(saved) > 0 {
		fmt.Fprintf(said, "  Its turns made these agents, whose keys end with its own, so they take no more turns: %s. Remove each and save it again.\n", strings.Join(saved, ", "))
	}
	if len(timers) > 0 {
		fmt.Fprintf(said, "  These timers start nothing more: %s. Set them again.\n", strings.Join(timers, ", "))
	}
}

// end marks row r removed and ends its key: it is no agent now.
func (u *upgrade) end(tx *sql.Tx, r row, said *strings.Builder) error {
	if err := u.exec(tx, `UPDATE agents SET state = ?, updated = ? WHERE id = ?`, agentrow.Removed, u.now.UnixNano(), r.id); err != nil {
		return err
	}
	k := u.key(r.key)
	if !k.ended {
		if err := u.exec(tx, `UPDATE api_keys SET revoked = ?, revoked_due = ? WHERE id = ?`, u.now.UnixNano(), u.owe(), r.key); err != nil {
			return err
		}
	}
	if !agents.IsCommand(r.id) {
		if err := u.tellName(tx, r, said); err != nil {
			return err
		}
		u.tellBelow(r, said)
		return nil
	}
	fmt.Fprintf(said, "%s runs commands, and is no agent. A command acts with the key of whoever asks for it now, and runs as before. Its own key (%s) has ended.\n", r.id, r.key)
	switch {
	case k.ended:
		fmt.Fprintf(said, "  That key had ended before, which stopped every command. Commands run now where the key of whoever asks allows it.\n")
	case k.spec == nil || k.spec.Allow != nil || len(k.spec.Forbid) > 0:
		fmt.Fprintf(said, "  That key held lines of its own, which bind no command now: %s.\n", k.col)
	}
	if line := u.lineOn(r.id); line != "" {
		fmt.Fprintf(said, "  Lines that name Agent::%s, such as %s, match no agent now. runCommand and runShell are what decide a command.\n", r.id, line)
	}
	u.tellBelow(r, said)
	return nil
}
