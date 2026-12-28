package queue

// A running turn's own update (plans/DESIGN_one_writer.md, section 1). One
// writer per copy: control never writes into a copy, and while a turn runs
// there AgentBus writes the folder's changes in only when the agent asks.
//
//   - An Apply into a folder tells every other workspace's turn running on
//     it, by a note: "Your folder changed: N files (...). Call update_files
//     when you are ready." (FolderMoved). A workspace with several folders
//     gets one note per folder that moved, naming it. Nothing is written
//     into a copy.
//   - The agent's update_files call records an ask here (AskUpdate), with
//     the checkpoint the folder last matched, the merge base. The turn's
//     runner hears it on its attempt's start and heartbeat answers
//     (AttemptUpdate), as it hears a note, and merges at the turn's next
//     main-thread model call, while the agent waits (runner/turnupdate.go).
//   - What the merges did rides on the turn's own end (Result.Updates):
//     control records each as a workspace.updated before the turn's
//     changes, so the next Apply writes only the turn's work against the
//     folder as the merge read it.
//   - A turn's update is an update of its workspace, and one apply,
//     discard or update runs per workspace at a time. From a turn's first
//     ask until the turn has ended, so until its merges are in the record,
//     the workspace is not applied (ErrUpdateInTurn); and an ask waits for
//     an apply of the workspace still running (ErrApplyBusy). An apply that
//     wrote the folder after a merge read it would sit before that merge in
//     the record, and the merge's folder would then be the next apply's
//     baseline, without the apply's files: the next apply would write them
//     again over the person's later edit (#211).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/workspace"
)

const updateAsksSchema = `
-- A running turn's asks for an update (turnupdate.go): how many, and the
-- checkpoint the folder matched when the first was made.
CREATE TABLE IF NOT EXISTS update_asks (
	team TEXT NOT NULL REFERENCES teams(id),
	turn TEXT NOT NULL,
	asks INTEGER NOT NULL,
	base TEXT NOT NULL,
	PRIMARY KEY (team, turn)
);
`

// UpdateAsk is what a turn's runner hears of its agent's asks: how many it
// made, and the copy checkpoint the folder matched at the first, the first
// merge's base ("" for the copy's base). A later merge of the turn takes the
// earlier one's theirs as its base.
type UpdateAsk struct {
	Asks int    `json:"asks"`
	Base string `json:"base,omitempty"`
}

// ErrNoCopy: the turn runs on the person's own folder, where there is nothing
// to update.
var ErrNoCopy = errors.New("queue: the turn has no copy to update")

// ErrUpdateInTurn: a turn of the workspace asked to take in the person's
// folder and has not ended, so its merges are not in the record yet. The
// workspace is applied once it ends, and that apply carries the turn's own
// work too. Nothing was queued.
var ErrUpdateInTurn = errors.New("queue: a running turn of this workspace takes in the folder")

// ErrUpdateUnrecorded: the workspace's copy may hold a merge of the folder that
// the record does not (mergeUnrecorded). Nothing was queued.
var ErrUpdateUnrecorded = errors.New("queue: " + UpdateUnrecorded)

// UpdateUnrecorded says why nothing is applied then, and what to do.
const UpdateUnrecorded = "an update of this workspace did not finish, so its copy may hold changes of your folder that are not recorded yet, and nothing can be applied. Update the workspace again or send it a turn: either records them. Then apply"

// MergeWaits reports whether a merge of the folder may be in workspace ws's
// copy and not in the record (mergeWaits): until it is, a preview stored before
// is not what an apply would do, and no apply runs.
func (q *Queue) MergeWaits(team string, ws ids.WorkspaceID) (bool, error) {
	q.applyMu.Lock()
	defer q.applyMu.Unlock()
	err := q.mergeWaits(team, ws)
	if errors.Is(err, ErrUpdateInTurn) || errors.Is(err, ErrUpdateUnrecorded) {
		return true, nil
	}
	return false, err
}

// mergeWaits is why no apply may move the folder's baseline now: a running turn
// took the folder in (ErrUpdateInTurn), or an update that ended may have
// (ErrUpdateUnrecorded). An apply recorded before that merge would be taken for
// newer than it, and the folder's own change for the session's work. Nil when
// neither. The caller holds applyMu.
func (q *Queue) mergeWaits(team string, ws ids.WorkspaceID) error {
	if busy, err := q.turnUpdating(team, ws); err != nil {
		return err
	} else if busy {
		return ErrUpdateInTurn
	}
	var unrecorded bool
	err := q.db.QueryRow(mergeUnrecordedSQL, team, string(ws), team, string(ws), team, string(ws), team, string(ws)).Scan(&unrecorded)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("queue: read updates not recorded: %w", err)
	}
	if unrecorded {
		return ErrUpdateUnrecorded
	}
	return nil
}

// mergeUnrecordedSQL reads whether the newest ended job of a workspace that
// says anything of the merges in its copy leaves one unrecorded. An update that
// may have begun and did not finish does (the runner gives ReasonSetup to one
// that took nothing in, and one revoked or stopped before it ran never began),
// and so does a turn that asked for one and recorded no changes. Every merge
// since the copy's recorded head is told by the next update that finishes or
// turn that records (isolation.UpdatesBetween), and a discard or a close removes
// it. Its arguments are workspaceHeadSQL's, and so is its order.
var mergeUnrecordedSQL = `SELECT unrecorded FROM (
		SELECT ended, rowid, COALESCE(json_extract(result, '$.changeset'), '') = '' AS unrecorded
			FROM jobs WHERE team = ? AND kind = 'turn' AND ` + jobWorkspace + ` = ? AND ended IS NOT NULL
			AND (COALESCE(json_extract(result, '$.changeset'), '') != ''
				OR EXISTS (SELECT 1 FROM update_asks u WHERE u.team = jobs.team AND u.turn = jobs.turn))
		UNION ALL
		SELECT ended, rowid, state != '` + Finished + `' AS unrecorded
			FROM jobs WHERE team = ? AND kind = 'update' AND ` + jobWorkspace + ` = ? AND ended IS NOT NULL
			AND (state = '` + Finished + `' OR reason = '` + ReasonRunnerLost + `'
				OR (state = '` + Failed + `' AND reason NOT IN ('` + ReasonSetup + `', '` + ReasonRevoked + `')))
		UNION ALL
		SELECT ended, rowid, 0 AS unrecorded
			FROM jobs WHERE team = ? AND kind = 'discard' AND ` + jobWorkspace + ` = ? AND ended IS NOT NULL AND state = '` + Finished + `'
		UNION ALL
		SELECT ended, rowid, 0 AS unrecorded
			FROM jobs WHERE team = ? AND kind IN ('close', 'put_away', 'remove') AND ` + jobWorkspace + ` = ?
			AND ended IS NOT NULL AND ` + copyGone("jobs") + `)
		ORDER BY ended DESC, rowid DESC LIMIT 1`

// turnUpdating reports whether a turn of workspace ws asked for an update
// and has not ended. The caller holds applyMu.
func (q *Queue) turnUpdating(team string, ws ids.WorkspaceID) (bool, error) {
	var n int
	err := q.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE team = ? AND `+jobWorkspace+` = ? AND kind = 'turn' AND ended IS NULL
		AND EXISTS (SELECT 1 FROM update_asks u WHERE u.team = jobs.team AND u.turn = jobs.turn)`, team, string(ws)).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("queue: read turns updating: %w", err)
	}
	return n > 0, nil
}

// AskUpdate records an ask of the running turn of team with this id, a turn
// job's, for its copy to take in the person's folder. ErrNotFound when no
// such turn runs; ErrNoCopy when it runs on the person's folder;
// ErrNotApplicable when the folder's baseline cannot be found; ErrApplyBusy
// while an apply of the workspace has not ended. by is who asks when it is not the
// turn itself, which takes files into its own copy for as long as it runs; nil when
// it is.
func (q *Queue) AskUpdate(team, turn string, by *By) error {
	// Under applyMu, as an apply is planned: an apply is either in the
	// record before the ask reads the baseline, or planned after the ask
	// and refused (ErrUpdateInTurn).
	q.applyMu.Lock()
	defer q.applyMu.Unlock()
	j, err := q.JobByTurn(team, turn)
	if err != nil {
		return err
	}
	if j.Kind != KindTurn || j.State != Running {
		return ErrNotFound
	}
	if !j.Spec.Isolate {
		return ErrNoCopy
	}
	ws := CopyKey(j.Spec.Workspace, j.Session)
	// An apply still running wrote, or will write, the folder from a
	// baseline the record does not hold yet: the merge could read the
	// folder before its files are in.
	if busy, err := q.jobsInFlight(team, ws, `'apply'`); err != nil {
		return err
	} else if busy {
		return ErrApplyBusy
	}
	rec, err := q.appliedState(ws)
	if err != nil {
		return err
	}
	base := folderBaseCheckpoint(rec)
	if base == "" && rec.Mark >= 0 {
		return ErrNotApplicable
	}
	return q.tx(func(tx *sql.Tx) error {
		if err := q.askerLive(tx, team, by); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO update_asks(team, turn, asks, base) VALUES(?,?,1,?)
			ON CONFLICT(team, turn) DO UPDATE SET asks = asks + 1`, team, turn, base); err != nil {
			return fmt.Errorf("queue: write update ask: %w", err)
		}
		return nil
	})
}

// attemptUpdate is the asks of a turn job's agent, nil when it made none.
func attemptUpdate(tx *sql.Tx, j Job) (*UpdateAsk, error) {
	if j.Kind != KindTurn || j.Turn == "" {
		return nil, nil
	}
	var u UpdateAsk
	err := tx.QueryRow(`SELECT asks, base FROM update_asks WHERE team = ? AND turn = ?`, j.Team, j.Turn).Scan(&u.Asks, &u.Base)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("queue: read update asks: %w", err)
	}
	return &u, nil
}

// AttemptUpdate is the asks of the current attempt's turn (attemptUpdate),
// for its start and heartbeat answers.
func (q *Queue) AttemptUpdate(runnerID, attemptID string, number int) (*UpdateAsk, error) {
	var out *UpdateAsk
	err := q.tx(func(tx *sql.Tx) error {
		_, j, err := current(tx, q.txNow(), runnerID, attemptID, number)
		if err != nil {
			return err
		}
		out, err = attemptUpdate(tx, j)
		return err
	})
	return out, err
}

// FolderMoved tells the turns running on the folders an apply job j wrote
// into, in every other workspace with a copy, that a folder changed: one
// note per folder, naming it as the turn's workspace names it, with how many
// of its files and the first few. files are the files the apply wrote or
// removed, each under its folder's name in a workspace with several; count
// is how many in all. Nothing is written into any copy.
func (q *Queue) FolderMoved(j Job, files []string, count int) error {
	if count == 0 {
		return nil
	}
	// The folders are the workspace's, as its first turn names them: an
	// apply job names only the workspace.
	ws := CopyKey(j.Spec.Workspace, j.Session)
	first, err := q.firstSpec(j.Team, ws)
	if err != nil {
		return err
	}
	places := first.Places()
	if len(places) == 0 {
		return nil
	}
	// What moved in each folder. The list is the whole of it unless it was
	// cut: then a workspace with several folders cannot say how many of
	// each, or whether a folder past the cut moved, so each gets a note.
	whole := count <= len(files)
	moved := map[string]folderMove{}
	for _, p := range places {
		m := folderMove{exact: whole || len(places) == 1}
		for _, f := range files {
			if rest, ok := strings.CutPrefix(f, p.Prefix()); ok {
				m.files = append(m.files, rest)
			}
		}
		m.count = len(m.files)
		if len(places) == 1 {
			m.count = count
		}
		if m.count > 0 || !m.exact {
			moved[p.Ref] = m
		}
	}
	rows, err := q.db.Query(`SELECT turn, spec FROM jobs WHERE team = ? AND kind = ? AND state = ? AND COALESCE(turn, '') != ''
		AND COALESCE(json_extract(spec, '$.machine'), '') = ?
		AND COALESCE(json_extract(spec, '$.isolate'), 0) = 1 AND `+jobWorkspace+` != ?`,
		j.Team, KindTurn, Running, first.Machine, string(ws))
	if err != nil {
		return fmt.Errorf("queue: read turns of a folder: %w", err)
	}
	type note struct{ turn, text string }
	var notes []note
	for rows.Next() {
		var t, raw string
		if err := rows.Scan(&t, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("queue: read turns of a folder: %w", err)
		}
		var sp Spec
		if json.Unmarshal([]byte(raw), &sp) != nil {
			continue
		}
		for _, p := range sp.Places() {
			if m, ok := moved[p.Ref]; ok {
				notes = append(notes, note{t, folderMovedText(p, m)})
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue: read turns of a folder: %w", err)
	}
	for _, n := range notes {
		if _, err := q.AddNote(j.Team, n.turn, n.text); err != nil && !errors.Is(err, ErrNotesFull) {
			return err
		}
	}
	return nil
}

// folderMove is what an apply changed in one folder: its files, inside
// the folder, and how many. exact is false when the apply's list was cut
// and the count is only of the files listed.
type folderMove struct {
	files []string
	count int
	exact bool
}

// movedLines is how many files or folders the note of a moved folder names.
const movedLines = 3

// folderMovedText is the note an apply gives a turn on folder p of the
// turn's workspace: p's files are named as the turn's copy holds them, folded
// (workspace.Fold) when they are many.
func folderMovedText(p workspace.Place, m folderMove) string {
	folder := "Your folder"
	if p.Name != "" {
		folder += " " + string(p.Name)
	}
	const ask = " Call update_files when you are ready, to take the changes into your files."
	if m.count == 0 {
		return folder + " may have changed." + ask
	}
	n := strconv.Itoa(m.count) + " files"
	switch {
	case !m.exact:
		n = strconv.Itoa(m.count) + " or more files"
	case m.count == 1:
		n = "1 file"
	}
	// An apply's list says no file's kind of change, so the lines count files
	// only.
	files := make([]workspace.Change, len(m.files))
	for i, f := range m.files {
		files[i].Path = f
	}
	whole := m.exact && m.count == len(files)
	lines, rest := workspace.Fold(files, movedLines, whole)
	named := make([]string, len(lines))
	for i, l := range lines {
		named[i] = p.Prefix() + l.Text(func(s string) string { return s })
	}
	list := strings.Join(named, ", ")
	if rest.Files > 0 || !whole {
		list += ", ..."
	}
	return folder + " changed: " + n + " (" + list + ")." + ask
}
