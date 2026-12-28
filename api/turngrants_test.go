package api

import (
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// fakeTurns stands in for control's turn tokens (Config.RunnerTokens) in a
// test with no queue: grants maps a token to the grant its turn's job would
// give it (jobs.TurnGrant). A grant that names no owner gets the record's,
// and one that names no mode gets its session's workspace's mode, as control
// sets a turn job's mode from the workspace it runs in. Its chain is its key's,
// with what its mode takes away, read at the door.
func fakeTurns(st *store.Store, grants map[string]run.Grant) func(string) (run.Grant, bool) {
	return func(tok string) (run.Grant, bool) {
		g, ok := grants[tok]
		if !ok {
			return run.Grant{}, false
		}
		if g.Owner == "" {
			g.Owner = ids.OwnerID(st.Owner())
		}
		if g.Policy.Mode == "" {
			if wsID, found, err := st.WorkspaceOf(ids.SessionID(g.Session)); err == nil && found {
				if ws, found, err := st.Workspace(wsID); err == nil && found {
					g.Policy = policy.Of(ws.Mode)
				}
			}
		}
		if g.Policy.Mode == "" {
			// A turn in no workspace this test made: held as a walled one,
			// as a grant with no mode was before policies.
			g.Policy = policy.Of(policy.Copy)
		}
		return run.ForTurn(g), true
	}
}

// asTurn is g as the grant of a turn control holds a job of: one of the saved agent
// named agent, which acts with that agent's key, so what it makes belongs to it.
func asTurn(t *testing.T, e *env, g run.Grant, agent string) run.Grant {
	t.Helper()
	ag, ok := e.api.cfg.Agents.Named(agent)
	if !ok {
		t.Fatalf("no agent %s", agent)
	}
	j, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: ag.Harness, AgentID: ag.ID, AgentBox: "asker", Folder: "/x", Prompt: "asks",
		Session: ids.SessionID(g.Session)}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.Cancel(queue.DefaultTeam, j.ID); err != nil { // no runner is to take it
		t.Fatal(err)
	}
	g.Turn, g.Acts = j.Turn, j.Spec.AgentKey
	return g
}
