//go:build integration

package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// askModeEnv is an ask env with two saved agents: lead (direct) and worker
// (copy).
func askModeEnv(t *testing.T) (e *env, dir string, lead, worker SavedAgent) {
	t.Helper()
	e, dir = askEnv(t)
	withAgents(t, e)
	lead = saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	worker = saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Worker","harness":"claude","access":"subscription","mode":"copy"}`)
	return e, dir, lead, worker
}

func askModeCall(id int, agent ids.AgentID) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"ask_agent","arguments":{"agent":%q,"prompt":"quick"}}}`, id, agent)
}

func workspaceOf(t *testing.T, e *env, session string) store.Workspace {
	t.Helper()
	id, found, err := e.store.WorkspaceOf(ids.SessionID(session))
	if err != nil || !found {
		t.Fatalf("session %s has no workspace: %v", session, err)
	}
	w, found, err := e.store.Workspace(id)
	if err != nil || !found {
		t.Fatalf("workspace %s: %v %v", id, found, err)
	}
	return w
}

func jobMode(t *testing.T, e *env, turn string) (agent, turnMode string) {
	t.Helper()
	j, err := e.q.JobByTurn(queue.DefaultTeam, turn)
	if err != nil {
		t.Fatal(err)
	}
	return j.Spec.AgentMode, queue.TurnMode(j.Kind, j.Spec)
}

// A Direct turn asks a Copy agent and names no place. Its new session opens in
// a scratch of its own, on the asker's machine, as every ask from a folder does
// since the agents stopped using Copy: no workspace is made, and the asker's
// stays Direct. A retry of the same call finds the same session. A follow-up
// turn in that session runs in the same scratch. (0.6.15 to 0.7.7 made a new
// Copy workspace on the asker's folder for it; with the folder named it still
// gets a copy of the folder, by its mode.)
func TestDirectAskOfACopyAgentGetsAScratchOfItsOwn(t *testing.T) {
	t.Parallel()
	e, dir, lead, worker := askModeEnv(t)
	root := e.firstTurn(t, t.TempDir(), string(lead.ID), "root", false)
	tok := tokenOf(t, dir, "root")
	before := len(kindEvents(t, e, event.WorkspaceCreated))

	turn, session := callAskAgent(t, e, tok, askModeCall(1, worker.ID))
	if owner, ok, err := e.store.ScratchOf(ids.SessionID(session)); err != nil || !ok || string(owner) != session {
		t.Fatalf("the asked session's place: %q %v %v, want a scratch of its own", owner, ok, err)
	}
	if again := workspaceOf(t, e, root.Session); again.Mode != store.ModeDirect {
		t.Fatalf("the asker's workspace became %q", again.Mode)
	}
	j, err := e.q.JobByTurn(queue.DefaultTeam, turn)
	if err != nil {
		t.Fatal(err)
	}
	if string(j.Spec.Scratch) != session || j.Spec.Machine == "" || j.Spec.AgentMode != settings.ModeCopy {
		t.Fatalf("the asked turn: %+v, want a copy agent in a scratch of its own on the asker's machine", j.Spec)
	}
	if t2, s2 := callAskAgent(t, e, tok, askModeCall(1, worker.ID)); t2 != turn || s2 != session {
		t.Fatalf("a retry made %s in %s, want %s in %s", t2, s2, turn, session)
	}
	if n := len(kindEvents(t, e, event.WorkspaceCreated)); n != before {
		t.Fatalf("%d workspaces made for the ask, want none", n-before)
	}
	code, out := as(t, e, tok, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"prompt":"quick"}`, session))
	if code != http.StatusAccepted {
		t.Fatalf("a follow-up turn in the asked session: %d %s", code, out)
	}
	var st Started
	if err := decodeInto(out, &st); err != nil {
		t.Fatal(err)
	}
	if j, err := e.q.JobByTurn(queue.DefaultTeam, st.Turn); err != nil || string(j.Spec.Scratch) != session {
		t.Fatalf("the follow-up runs in %+v, %v, want the same scratch", j.Spec, err)
	}
}

// An ask whose agent's mode is not narrower than the asker's workspace opens
// in the asker's workspace, as before 0.6.15: a Copy turn asking a Copy
// agent shares its copy, and a Copy turn asking a Direct agent too, where
// the Direct agent runs in Copy mode, never wider.
func TestAskOpensInTheAskersWorkspaceUnlessTheAgentIsNarrower(t *testing.T) {
	t.Parallel()
	e, dir, lead, worker := askModeEnv(t)
	root := e.firstTurn(t, gitRepo(t), string(worker.ID), "root", true)
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, root.Session)

	turn, session := callAskAgent(t, e, tok, askModeCall(1, worker.ID))
	if w := workspaceOf(t, e, session); w.ID != home.ID {
		t.Fatalf("copy asks copy: workspace %s, want the asker's %s", w.ID, home.ID)
	}
	if agent, mode := jobMode(t, e, turn); agent != settings.ModeCopy || mode != queue.ModeCopy {
		t.Fatalf("copy asks copy: %q in %q", agent, mode)
	}
	turn, session = callAskAgent(t, e, tok, askModeCall(2, lead.ID))
	if w := workspaceOf(t, e, session); w.ID != home.ID {
		t.Fatalf("copy asks direct: workspace %s, want the asker's %s", w.ID, home.ID)
	}
	// Copy asks direct: no refusal; the direct agent runs in the asker's copy
	// with less room than its mode, never more.
	if agent, mode := jobMode(t, e, turn); agent != settings.ModeDirect || mode != queue.ModeCopy {
		t.Fatalf("copy asks direct: %q in %q, want direct agent in a copy turn", agent, mode)
	}
	if w := workspaceOf(t, e, session); w.Asked {
		t.Fatal("copy asks direct: a workspace was made")
	}
}

// An agent whose mode AgentBus does not know (a row edited by hand) is refused
// before anything is made: no workspace, no session, no turn.
func TestAskOfAnAgentWithAnUnknownModeMakesNothing(t *testing.T) {
	t.Parallel()
	e, dir := askEnv(t)
	odd := `{"id":"a_0123456789abcdef","name":"Odd","harness":"claude","access":"subscription","mode":"wide"}`
	lead := `{"id":"a_1123456789abcdef","name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`
	for id, data := range map[string]string{"a_0123456789abcdef": odd, "a_1123456789abcdef": lead} {
		if _, err := e.q.AddAgent(id, []byte(data), policy.Spec{}, agentrow.Change{Keys: []string{id}}); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if e.api.cfg.Agents, err = agents.Open(e.q, event.Owner{Kind: event.OwnerPerson, ID: ids.OwnerID(e.store.Owner())}, nil); err != nil {
		t.Fatal(err)
	}
	e.firstTurn(t, t.TempDir(), "a_1123456789abcdef", "root", false)
	tok := tokenOf(t, dir, "root")
	before, _ := e.store.EventsOfKind("workspace.created", 0, 100)
	code, out := as(t, e, tok, "POST", "/api/v0/mcp", askModeCall(1, "a_0123456789abcdef"))
	if code != http.StatusOK || !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "not one AgentBus knows") {
		t.Fatalf("an ask of an agent with an unknown mode: %d %s", code, out)
	}
	after, _ := e.store.EventsOfKind("workspace.created", 0, 100)
	sessions, _ := e.store.EventsOfKind("session.created", 0, 100)
	if len(after) != len(before) || len(sessions) != 1 {
		t.Fatalf("the refused ask made %d workspaces and %d sessions", len(after)-len(before), len(sessions)-1)
	}
}

// One idempotency key, sent first with the asker's workspace named and then
// with it left out, is two requests: only the second may get a narrower
// workspace, so it is refused with 409, never handed the first's session
// (CodeRabbit, 2026-12-09). The asker works in a copy, so the first request
// is a valid one: a Copy agent may be named in a Copy workspace (naming a
// wider one is refused, TestSessionMadeWithAgentHeldToItsMode).
func TestANamedWorkspaceAndANarrowedOneAreTwoRequests(t *testing.T) {
	t.Parallel()
	e, dir, lead, worker := askModeEnv(t)
	root := e.firstTurn(t, t.TempDir(), string(lead.ID), "root", true)
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, root.Session)
	code, out := as(t, e, tok, "POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q,"agent":%q,"idempotency_key":"k1"}`, home.ID, worker.ID))
	if code != http.StatusCreated {
		t.Fatalf("named: %d %s", code, out)
	}
	if code, out = as(t, e, tok, "POST", "/api/v0/sessions", fmt.Sprintf(`{"agent":%q,"idempotency_key":"k1"}`, worker.ID)); code != http.StatusConflict || !strings.Contains(out, "idempotency_key") {
		t.Fatalf("left out, same key: %d %s, want 409 for the key", code, out)
	}
}
