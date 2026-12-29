package queue

// Copy is retired (0.7.7): no copy of a person's folder is made, no turn and no
// command runs in one that exists, and AgentBus touches none. A session that
// worked in one takes no more turns, and says so by the one rule here
// (WorksInCopy). Control refuses such a turn as it is asked for, before anything
// is made (turnRefusal), and the runner refuses a job an older control queued
// (runner.prepare). Neither ever puts it in the person's folder in the copy's
// place. The words are fixed, and the same on every path.

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/staysup/agentbus/ids"
)

// WorksInCopy says a job of spec, whose workspace is recorded as w (nil when
// the queue has no row of it), is one of a copy, or of the git worktree an older
// release made: its spec says isolate, or its workspace's row alone says what it
// is, since a job an older build queued can lack isolate. A scratch is neither.
func WorksInCopy(spec Spec, w *Workspace) bool {
	if spec.Scratch != "" {
		return false
	}
	return spec.Isolate || w != nil && (w.Kind == WorkspaceCopy || w.Kind == WorkspaceWorktree)
}

// CopySessionRetired is why a turn or a command of session, which worked in a
// copy, did not start: it names the session to go on from. session is "" for a
// workspace no session is open in yet. machine is the name of the machine the
// copy was left on, "" when that is not known, or the copy was closed: the words
// then say nothing of it.
func CopySessionRetired(session ids.SessionID, machine string) string {
	words := "This session works in a copy of your folder, and Copy is retired, so it takes no more turns. "
	next := "To go on, start a new session and ask its agent to continue from session " + string(session) + ": "
	if session == "" {
		words = "This workspace is a copy of your folder, and Copy is retired, so it takes no more turns. "
		next = "To go on, start a new session that names no workspace: "
	}
	words += "Nothing was started and your folder is unchanged. "
	if machine != "" {
		words += "AgentBus left the copy where it was, on the machine " + strconv.Quote(machine) + ". "
	}
	return words + next + "it works in a scratch of its own, or in the folder when you name it."
}

// turnRefusal is why a job of kind with spec, in session ("" for one it opens),
// may not be made, or nil: its workspace is a copy, or gives its agent more room
// than its mode (ModeRefusal). Every way to make a turn asks it: a caller's, a
// timer's and a step's (createAt), a delivered result (deliverResult) and a retry
// (retryTx).
func turnRefusal(db querier, team, kind string, spec Spec, session ids.SessionID) (*ModeRefused, error) {
	if kind == KindTurn || kind == KindExec {
		w, err := workspaceOf(db, Job{Team: team, Session: string(session), Spec: spec})
		if err != nil {
			return nil, err
		}
		if WorksInCopy(spec, w) {
			machine := ""
			if w != nil && CopyLeft(w) {
				if machine, err = leftOn(db, team, CopyKey(spec.Workspace, string(session))); err != nil {
					return nil, err
				}
			}
			return &ModeRefused{Why: CopySessionRetired(session, machine), Gone: true}, nil
		}
	}
	if why := ModeRefusal(kind, spec); why != "" {
		return &ModeRefused{Why: why}, nil
	}
	return nil, nil
}

// TurnRefusal is turnRefusal of a turn not asked for yet, for a caller that
// refuses before it makes anything of its own.
func (q *Queue) TurnRefusal(team string, spec Spec, session ids.SessionID) (*ModeRefused, error) {
	return turnRefusal(q.rd, team, KindTurn, spec, session)
}

// CopyLeft says the queue knows w's copy was made and not closed or removed
// since, so AgentBus left it on its machine.
func CopyLeft(w *Workspace) bool {
	return (w.Kind == WorkspaceCopy || w.Kind == WorkspaceWorktree) && w.Closed == nil && w.Removed == nil && !w.CopyClosed
}

// leftOn is the name of the machine the copy ws is on, "" when a sign-in no
// longer holds that machine or none ever named it.
func leftOn(db querier, team string, ws ids.WorkspaceID) (string, error) {
	var name string
	var gone bool
	err := db.QueryRow(`SELECT `+copyMachineName("s")+`, `+copyMachineGone("s")+` FROM copies s WHERE s.id = ? AND s.team = ?`, string(ws), team).Scan(&name, &gone)
	if errors.Is(err, sql.ErrNoRows) || err == nil && gone {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("queue: read copy machine: %w", err)
	}
	return name, nil
}

// CopiesLeft says whether the queue knows of a copy that is still on a machine
// that is signed in.
func (q *Queue) CopiesLeft(team string) (bool, error) {
	rows, err := q.rd.Query(`SELECT id FROM copies WHERE team = ? AND kind IN ('copy', 'worktree') AND closed IS NULL AND removed IS NULL`, team)
	if err != nil {
		return false, fmt.Errorf("queue: read copies: %w", err)
	}
	var all []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, fmt.Errorf("queue: read copies: %w", err)
		}
		all = append(all, id)
	}
	if err := closeRows(rows); err != nil {
		return false, fmt.Errorf("queue: read copies: %w", err)
	}
	for _, id := range all {
		w, err := workspaceOf(q.rd, Job{Team: team, Session: id})
		if err != nil {
			return false, err
		}
		if w == nil || !CopyLeft(w) {
			continue
		}
		if name, err := leftOn(q.rd, team, ids.WorkspaceID(id)); err != nil || name != "" {
			return err == nil, err
		}
	}
	return false, nil
}

// CopyAgentRetired is why a new session of an agent saved in Copy mode is
// refused on a folder. Nothing was made, and the request's key was not used.
// The agent is never switched to direct for it: a direct agent edits the
// person's folder at once, and nobody chose that.
func CopyAgentRetired(agent string) string {
	return "agent " + agent + " is saved in Copy mode, and Copy is retired, so no new copy was made and nothing was started. " +
		"Your folder is unchanged and nothing was lost. " +
		"To go on, set the agent to Direct (mode direct), so it works in the folder itself, " +
		"or ask it with no folder, so it works in a scratch of its own."
}

// CopyWorkspaceRetired is why POST /api/v0/workspaces refuses a workspace of
// mode copy, one made from another's copy (from) included. Nothing was made.
const CopyWorkspaceRetired = "Copy is retired, so no workspace of mode copy is made any more, and none was made. " +
	"Your folder is unchanged. Send mode direct to work in the folder itself, " +
	"or start a session with no folder: it works in a scratch of its own."

// CommandNoMode is why a command (shell), which has no mode, is refused on a
// folder: it ran in a new copy there, and Copy is retired. Nothing was made.
// The way that works runs it in the folder itself, as the person asks; it is
// never put there without their asking.
const CommandNoMode = "A command has no mode, and on a folder it ran in a new copy, which Copy, now retired, no longer makes: " +
	"nothing was made and nothing ran. Your folder is unchanged. " +
	"To run it in the folder itself, make a workspace of mode direct on that folder (POST /api/v0/workspaces with mode direct) " +
	"and run the command in a session there. Or send no folder: it runs in a scratch of its own."
