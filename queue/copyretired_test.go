package queue

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

// oldCopySession is a session whose first turn ran in a copy on machine conA, as
// 0.7.6 left it.
func oldCopySession(t *testing.T, q *Queue, r Runner) Job {
	t.Helper()
	first := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, r, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	return first
}

func mustRefuse(t *testing.T, what string, err error) string {
	t.Helper()
	var no *ModeRefused
	if !errors.As(err, &no) || !no.Gone {
		t.Fatalf("%s: %v, want it refused for good", what, err)
	}
	return no.Why
}

// No turn and no command is made for a copy, whether the request says isolate or
// only the workspace's row does. The refusal names the session to go on from, and
// makes nothing: no job, and an archived session is not brought back.
func TestNoTurnIsMadeForACopy(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := oldCopySession(t, q, r)
	woken := 0
	q.LifecycleWith(Lifecycle{Archived: func(string) (bool, error) { return true, nil }, Wake: func(string) error { woken++; return nil },
		At: func() int64 { return 1 }, InUse: func(ids.WorkspaceID, int64) (bool, error) { return false, nil }})
	jobs := func() (n int) {
		if err := q.db.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := jobs()
	session := ids.SessionID(first.Session)
	for name, sp := range map[string]Spec{
		"a turn that says isolate":    {Harness: "claude", AgentID: "claude", AgentMode: ModeDirect, FolderRef: refX, Machine: conA, Isolate: true},
		"a turn with the row alone":   {Harness: "claude", AgentID: "claude", AgentMode: ModeDirect, FolderRef: refX, Machine: conA},
		"a command that says isolate": {Harness: harness.Shell, Access: harness.None, FolderRef: refX, Machine: conA, Isolate: true},
		"a command, the row alone":    {Harness: harness.Shell, Access: harness.None, FolderRef: refX, Machine: conA},
	} {
		sp.Session, sp.Prompt = session, "go on"
		_, _, err := q.Create(DefaultTeam, KindTurn, "", sp, Links{})
		if why := mustRefuse(t, name, err); why != CopySessionRetired(session, "r") && !strings.Contains(why, "continue from session "+first.Session) {
			t.Errorf("%s: %q, want the session to go on from", name, why)
		}
	}
	_, _, err := q.CreateCommand(DefaultTeam, "", Spec{Harness: "claude", Session: session, Workspace: CopyKey("", first.Session), Command: "true"},
		Links{Chain: &Chain{Root: first.Session, Depth: 1, By: first.Turn}}, nil)
	mustRefuse(t, "an old run_command", err)
	if n := jobs(); n != before || woken != 0 {
		t.Errorf("the refusals made %d jobs and woke the session %d times", n-before, woken)
	}
}

// The words say where the copy was left only while that is true: not once its
// workspace was closed, not when the machine was removed, and not when control
// never heard that a copy was made.
func TestTheCopysPlaceIsSaidOnlyWhileKnown(t *testing.T) {
	const left = "AgentBus left the copy where it was, on the machine"
	ask := func(q *Queue, session string) string {
		_, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "claude", Session: ids.SessionID(session), Prompt: "hi", Isolate: true}, Links{})
		return mustRefuse(t, "a turn", err)
	}
	says := func(q *Queue, want bool) {
		t.Helper()
		if got, err := q.CopiesLeft(DefaultTeam); err != nil || got != want {
			t.Errorf("CopiesLeft: %v %v, want %v", got, err, want)
		}
	}
	q, c := open(t)
	says(q, false)
	r, err := q.RegisterRunner(DefaultTeam, "studio mac", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Machine: conA})
	if err != nil {
		t.Fatal(err)
	}
	first := oldCopySession(t, q, r)
	if why := ask(q, first.Session); !strings.Contains(why, left+` "studio mac".`) {
		t.Errorf("a copy that is there: %q", why)
	}
	says(q, true)
	if why := ask(q, "s_never_ran"); strings.Contains(why, left) {
		t.Errorf("a session control has no copy of: %q", why)
	}
	// An older control closed its workspace: the copy is gone.
	if _, err := q.db.Exec(`INSERT INTO jobs(id, team, kind, state, idem_scope, request_hash, spec, links, created, updated, ended, result, owner)
		SELECT 'job_close', team, 'close', 'finished', '', '', json_object('workspace', ?), '{}', created, updated, ended + 1, '{}', owner FROM jobs WHERE id = ?`, first.Session, first.ID); err != nil {
		t.Fatal(err)
	}
	if why := ask(q, first.Session); strings.Contains(why, left) {
		t.Errorf("a closed copy: %q", why)
	}
	says(q, false)
	if _, err := q.db.Exec(`DELETE FROM jobs WHERE id = 'job_close'`); err != nil {
		t.Fatal(err)
	}
	says(q, true)
	c.add(2 * RunnerFresh)
	if err := q.RemoveRunner(DefaultTeam, r.MachineID()); err != nil {
		t.Fatal(err)
	}
	if why := ask(q, first.Session); strings.Contains(why, left) {
		t.Errorf("a removed machine: %q", why)
	}
	says(q, false)
}

// A request sent again whose key made a turn before Copy was retired gets that
// turn, as the key promises.
func TestAKeyThatMadeACopysTurnStillFindsIt(t *testing.T) {
	q, _ := open(t)
	spec := Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x", Prompt: "hi"}
	first, _, err := q.Create(DefaultTeam, KindTurn, "k", spec, Links{})
	if err != nil {
		t.Fatal(err)
	}
	spec.Isolate = true
	hash, err := requestHashOf(KindTurn, spec, hashLinks(Links{}), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.db.Exec(`UPDATE jobs SET request_hash = ?, spec = json_set(spec, '$.isolate', json('true')) WHERE id = ?`, hash, first.ID); err != nil {
		t.Fatal(err)
	}
	again, created, err := q.Create(DefaultTeam, KindTurn, "k", spec, Links{})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("the retry: %v, made %v, %s; want the first job %s", err, created, again.ID, first.ID)
	}
}

// A result is not delivered into a session that worked in a copy: the on's fire
// says why, in the words a person gets, before any agent is made the session's.
func TestNoResultIsDeliveredIntoACopy(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	hears := oldCopySession(t, q, r)
	work := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", FolderRef: refX, Machine: conA})
	on, err := q.RegisterOn(DefaultTeam, OnTurnCompleted, work.Turn, hears.Session, "", Maker{})
	if err != nil {
		t.Fatal(err)
	}
	runJob(t, q, r, Result{Session: work.Session, State: "finished"})
	read := false
	agent := func(ids.SessionID, Spec) (Spec, string, error) { read = true; return Spec{}, "", nil }
	if _, err := q.FireOns(DefaultTeam, jobEnded(q), nil, nil, agent); err != nil {
		t.Fatal(err)
	}
	var why string
	if err := q.db.QueryRow(`SELECT error FROM on_fires WHERE on_id = ?`, on.ID).Scan(&why); err != nil || !strings.Contains(why, "Copy is retired") || !strings.Contains(why, hears.Session) {
		t.Fatalf("the on's fire: %q %v, want the retired session's words", why, err)
	}
	if read || len(deliveriesOf(t, q, hears.Session)) != 0 {
		t.Error("the session's agent was read, or a turn was made")
	}
}

// A turn of a copy whose vendor could not be reached as control was updated is not
// tried again.
func TestATurnInACopyIsNotTriedAgain(t *testing.T) {
	q, _ := open(t)
	q.SetRetry(RetryPolicy{First: time.Second, Most: time.Second, Tries: 3})
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := oldCopySession(t, q, r)
	next := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Session: ids.SessionID(first.Session), FolderRef: refX, Machine: conA, Isolate: true})
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(r.ID, a.ID, a.Number, Finish{Status: Failed, Reason: ReasonAgent, Unreached: true, Result: mustResult(Result{State: "failed"})}); err != nil {
		t.Fatal(err)
	}
	w, err := q.Waiting(DefaultTeam)
	if err != nil || len(w) != 0 {
		t.Fatalf("waiting %+v %v, want no turn that goes on", w, err)
	}
	if got := get(t, q, next.ID); got.State != Failed || got.Reason != ReasonUnreachable {
		t.Errorf("the turn: %s %s, want failed %s", got.State, got.Reason, ReasonUnreachable)
	}
}
