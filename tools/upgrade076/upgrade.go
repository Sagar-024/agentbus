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
	"github.com/staysup/agentbus/ids"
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

	now   time.Time
	owner ids.OwnerID
	// sessions are the ids sessions name as their agent.
	sessions map[string]bool
	// frozen are the workspaces made from a copy as it was at a command's call
	// (frozenMark), still open, that never made a copy of their own. 0.7.6 does
	// not read what 0.7.5 kept of that moment.
	frozen []string
	// failed are the open workspaces whose last update failed. An older release
	// kept no record in the copy of a merge between turns, and could fail with one
	// in it, so the folder's own content may show there as a session's work.
	failed []string
	rows   []row
	// names are the names saved agents hold, in lower case.
	names map[string]bool
	keys  []key
	// due is the last mark given to an event the record is owed, from the
	// highest one still due before (queue/due.go).
	due int
}

// row is one built-in row, and what becomes of it (plan): with why, what names
// it, it is a saved agent called name; with none it is no agent.
type row struct{ id, key, why, name string }

// key is one key as jobs.db keeps it.
type key struct {
	id, by, col string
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

// readRecord reads, from the record at path, its owner and every id a session
// names as its agent.
func (u *upgrade) readRecord(path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	db, err := queue.OpenFile(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT id FROM owner`).Scan(&u.owner); err != nil {
		return err
	}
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
	u.sessions = map[string]bool{}
	return each(db, func(scan func(...any) error) error {
		var id string
		err := scan(&id)
		u.sessions[id] = true
		return err
	}, `SELECT DISTINCT COALESCE(json_extract(data, '$.agent_id'), '') FROM events WHERE kind = ?`, string(event.SessionAgent))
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

// noneRuns refuses while a turn or an update has been taken by a runner and has
// not ended: the older release started it, and it would end under other rules. So
// does an update whose end that release has not recorded yet. A command
// may not wait either, nor a turn in one of u.frozen: it was asked for on the
// files the older release kept for it. Any other turn that waits runs after the
// upgrade.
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
		if r.why == "" {
			err = u.end(tx, r, &said)
		} else {
			err = u.save(tx, r, &said)
		}
		if err != nil {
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

// plan reads the folder and says what becomes of each row, writing nothing. It
// refuses what would let something do more than it could before.
func (u *upgrade) plan(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := u.read(tx); err != nil {
		return err
	}
	for i := range u.rows {
		r := &u.rows[i]
		if agents.IsCommand(r.id) {
			if err := u.commandsBound(*r); err != nil {
				return err
			}
			continue
		}
		if r.why, err = u.usedBy(tx, *r); err != nil {
			return err
		}
		if r.why == "" {
			continue
		}
		if err := u.pickName(r); err != nil {
			return err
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

// pickName gives r the name it is saved under: its harness's, or, where an agent
// of the person's has that one, another, which every live key's lines must say
// the same of. Lines name an agent by its name alone.
func (u *upgrade) pickName(r *row) error {
	r.name = r.id
	if u.names[r.id] {
		for r.name = r.id + " (general)"; u.names[r.name]; r.name += "+" {
		}
		was, now := policy.Named(policy.Agent, r.id), policy.Named(policy.Agent, r.name)
		for _, k := range u.keys {
			if k.ended || k.spec == nil {
				continue
			}
			if lines := k.spec.Telling(was, now); len(lines) > 0 {
				return fmt.Errorf("you have an agent called %s, %s, and so does the tool itself, which would have to be called %q now. The key %s holds the line %q, which would not say the same of both names. Start the release you had again, rename your agent or change that line, stop agentbus, then run this again. Nothing was changed",
					r.id, r.why, r.name, k.id, lines[0])
			}
		}
	}
	u.names[r.name] = true
	return nil
}

func (u *upgrade) read(tx *sql.Tx) error {
	u.names = map[string]bool{}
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
			u.names[strings.ToLower(f.Name)] = true
		}
		return nil
	}, `SELECT id, data, state, key FROM agents ORDER BY ord, id`)
	if err != nil {
		return err
	}
	return each(tx, func(scan func(...any) error) error {
		var k key
		if err := scan(&k.id, &k.by, &k.ended, &k.col); err != nil {
			return err
		}
		if spec, err := queue.ColumnSpec(k.col); err == nil {
			k.spec = &spec
		}
		u.keys = append(u.keys, k)
		return nil
	}, `SELECT id, COALESCE(made_by, ''), revoked IS NOT NULL, policy FROM api_keys ORDER BY created, rowid`)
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

// usedBy is what of this install names row r's harness as an agent, or "".
func (u *upgrade) usedBy(tx *sql.Tx, r row) (string, error) {
	var turn string
	err := tx.QueryRow(`SELECT turn FROM jobs WHERE kind = ? AND COALESCE(json_extract(spec, '$.agent_id'), '') = '' AND json_extract(spec, '$.agent') = ? LIMIT 1`,
		queue.KindTurn, r.id).Scan(&turn)
	switch {
	case err == nil:
		return "turns name it, such as " + turn, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	case u.sessions[r.id]:
		return "a session's agent is it", nil
	}
	if line := u.lineOn(r.id); line != "" {
		return line + " names it", nil
	}
	for _, k := range u.keys {
		if k.by == r.key && !k.ended {
			return "it made key " + k.id, nil
		}
	}
	// Only a build after 0.7.5 keeps timers.
	var timers bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM pragma_table_info('ons') WHERE name = 'timer')`).Scan(&timers); err != nil || !timers {
		return "", err
	}
	var on string
	err = tx.QueryRow(`SELECT id FROM ons WHERE off IS NULL AND timer IS NOT NULL AND lower(json_extract(timer, '$.turn.agent')) = ? LIMIT 1`, r.id).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return "timer " + on + " names it", err
}

// save makes row r a saved agent, on its id and its key: how a turn that named
// the harness by itself ran, as an agent's fields. The record is owed a
// settings.changed of it, as of any new agent.
func (u *upgrade) save(tx *sql.Tx, r row, said *strings.Builder) error {
	name := r.name
	if name != r.id {
		// The person's agent of that name is left as it is. This one keeps its
		// id, which a turn that names it reaches first, as before.
		fmt.Fprintf(said, "You have an agent called %s, which is left as it is.\n", r.id)
	}
	data, err := json.Marshal(agents.Agent{ID: ids.AgentID(r.id), Name: name, Owner: event.Owner{Kind: event.OwnerPerson, ID: u.owner},
		Harness: r.id, Access: agents.Subscription, Box: policy.BoxAsker, Home: agents.HomePerson, Created: u.now, Updated: u.now})
	if err != nil {
		return err
	}
	if err := u.exec(tx, `UPDATE agents SET data = ?, state = ?, updated = ? WHERE id = ?`, string(data), agentrow.Saved, u.now.UnixNano(), r.id); err != nil {
		return err
	}
	keys, _ := json.Marshal([]string{r.id})
	if err := u.exec(tx, `INSERT INTO agent_changes (id, time, keys, due) VALUES (?, ?, ?, ?)`, queue.NewID("evt_"), u.now.UnixNano(), string(keys), u.owe()); err != nil {
		return err
	}
	fmt.Fprintf(said, "%s is a saved agent now, called %s, with the key it had (%s): %s. It runs as before.\n", r.id, name, r.key, r.why)
	if u.key(r.key).ended {
		fmt.Fprintf(said, "  Its key had ended, so it takes no turn, as before. To use it again, remove the agent and add the package %s.\n", r.id)
	}
	return nil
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
		fmt.Fprintf(said, "%s was never used here by its name, so it is no agent. To have one, add the package %s.\n", r.id, r.id)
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
	return nil
}
