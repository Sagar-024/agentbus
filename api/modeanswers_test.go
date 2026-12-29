package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// forbidsOf are the forbid lines of key id, as text.
func forbidsOf(t *testing.T, e *env, id string) []string {
	t.Helper()
	code, raw := with(t, e, token, "GET", "/api/v0/keys/"+id, "")
	var k struct {
		Policy policy.Spec `json:"policy"`
	}
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &k) != nil {
		t.Fatalf("key %s: %d %s", id, code, raw)
	}
	out := []string{}
	for _, r := range k.Policy.Forbid {
		out = append(out, r.String())
	}
	return out
}

var copyForbids = []string{"permissions", "applyWorkspace"}

// Copy is retired (0.7.7): the create of an agent that works in a copy is
// refused, its own lines or none, and nothing is saved. An agent that works in
// the folder as it is gets no line it did not send.
func TestACopyAgentIsMadeWithItsForbids(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	for _, body := range []string{
		`{"name":"C","harness":"claude","access":"subscription","mode":"copy"}`,
		`{"name":"E","harness":"claude","access":"subscription","mode":"copy","policy":{}}`,
		`{"name":"F","harness":"claude","access":"subscription","mode":"copy","policy":{"forbid":[{"action":"send"}]}}`,
	} {
		before := len(e.api.cfg.Agents.List())
		if code, raw := with(t, e, token, "POST", "/api/v0/agents", body); code != http.StatusBadRequest || !strings.Contains(raw, agents.CopyRetired) {
			t.Errorf("%s: %d %s, want 400 with agents.CopyRetired", body, code, raw)
		}
		if n := len(e.api.cfg.Agents.List()); n != before {
			t.Errorf("%s: a refused agent was saved", body)
		}
	}
	code, raw := with(t, e, token, "POST", "/api/v0/agents", `{"name":"D","harness":"claude","access":"subscription","mode":"direct"}`)
	var a SavedAgent
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &a) != nil || a.Policy == nil {
		t.Fatalf("direct: %d %s, want 201 with the key's policy", code, raw)
	}
	if got := forbidsOf(t, e, a.KeyID); len(got) != 0 || len(a.Policy.Forbid) != 0 {
		t.Errorf("direct: its key forbids %q and the reply shows %v, want none", got, a.Policy.Forbid)
	}
}

// An edit that moves an agent into a copy is refused, and its key is left as
// it was. One saved in Copy mode before (its key got the copy lines then) takes
// an edit that keeps its mode, with no warning; the edit back to direct takes
// no line off, and says so.
func TestAnEditIntoACopyWritesItsForbids(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	id := saveAgentBody(t, e, `{"name":"D","harness":"claude","access":"subscription","mode":"direct","policy":{"forbid":[{"action":"send"},{"action":"permissions"}]}}`)
	put := func(mode string, want int) SavedAgent {
		t.Helper()
		code, raw := with(t, e, token, "PUT", "/api/v0/agents/"+string(id), `{"name":"D","harness":"claude","access":"subscription","mode":"`+mode+`"}`)
		var a SavedAgent
		if code != want || code == http.StatusOK && json.Unmarshal([]byte(raw), &a) != nil {
			t.Fatalf("mode %s: %d %s, want %d", mode, code, raw, want)
		}
		if want == http.StatusBadRequest && !strings.Contains(raw, agents.CopyRetired) {
			t.Fatalf("mode %s: %s, want agents.CopyRetired", mode, raw)
		}
		return a
	}
	key := agentKeyID(t, e, id)
	if a := put("direct", http.StatusOK); len(a.Warnings) > 0 {
		t.Errorf("an edit that keeps direct: warnings %q", a.Warnings)
	}
	put("copy", http.StatusBadRequest)
	if got := forbidsOf(t, e, key); !slices.Equal(got, []string{"send", "permissions"}) {
		t.Errorf("after the refused edit its key forbids %q", got)
	}
	e.copyAgent(t, id, policy.CopyLines()) // as an edit into a copy saved it before 0.7.7
	want := []string{"send", "permissions", "applyWorkspace"}
	for _, c := range []struct{ mode, says string }{{"copy", ""}, {"direct", nowDirect}} {
		if a := put(c.mode, http.StatusOK); c.says != "" && !slices.Contains(a.Warnings, c.says) || c.says == "" && len(a.Warnings) > 0 {
			t.Errorf("mode %s: warnings %q, want %q", c.mode, a.Warnings, c.says)
		}
	}
	if got := forbidsOf(t, e, key); !slices.Equal(got, want) {
		t.Errorf("its key forbids %q, want %q", got, want)
	}
	k, err := e.q.Key(queue.DefaultTeam, key)
	if err != nil || k.Version != 2 {
		t.Errorf("its key is at version %d (%v), want 2: one change", k.Version, err)
	}
	// One whose lines its owner took off gets none back from another edit.
	opened := saveCopyAgent(t, e, `{"name":"O","harness":"claude","access":"subscription","mode":"copy","policy":{}}`).ID
	if code, raw := with(t, e, token, "PUT", "/api/v0/agents/"+string(opened), `{"name":"O2","harness":"claude","access":"subscription","mode":"copy"}`); code != http.StatusOK {
		t.Fatalf("rename: %d %s", code, raw)
	}
	if got := forbidsOf(t, e, agentKeyID(t, e, opened)); len(got) != 0 {
		t.Errorf("a rename wrote %q on its key", got)
	}
}

// A turn with no folder reads the stream of no session as any caller does, each
// event by the read that guards it: no key, no secret, and no folder.
func TestAScratchTurnsEventsAreGuarded(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	jobTurnTokens(e)
	folder := t.TempDir()
	readers := map[string]*eventReader{}
	for name, policy := range map[string]string{"C": "", "O": `,"policy":{}`} {
		ag := saveWorker(t, e, `{"name":"`+name+`","harness":"claude","access":"subscription","mode":"direct"`+policy+`}`).ID
		code, _, raw := postTurnBody(t, e, `{"agent":"`+string(ag)+`","prompt":"hi"}`)
		tok := "tok_" + startedOf(t, code, raw).Turn
		r := httptest.NewRequest("GET", "/api/v0/events", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		g, ok := e.api.authorized(r)
		if !ok {
			t.Fatalf("%s: no grant", name)
		}
		readers[name] = e.api.eventsFor(e.api.callerFor(g), "streamEvents")
	}
	ws, found, err := e.store.Workspace(ids.WorkspaceID(e.workspaceOf(t, e.newSession(t, folder, false))))
	if err != nil || !found {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		ev   event.Event
		c, o bool
	}{
		{"a secret", event.Event{Kind: event.SecretSet}, false, true},
		{"a key", event.Event{Kind: event.KeyCreated, KeyID: "key_1", KeyName: "k"}, false, true},
		{"another folder", event.Event{Kind: event.FolderRegistered, FolderRef: "fld_0000000000000000", Machine: ws.Machine}, false, false},
		{"a folder a session has", event.Event{Kind: event.FolderRegistered, FolderRef: ws.FolderRef, Machine: ws.Machine}, false, false},
		{"another session's", event.Event{Kind: event.TurnCompleted, Session: "s_other"}, true, true},
	} {
		data, err := json.Marshal(c.ev)
		if err != nil {
			t.Fatal(err)
		}
		if _, got := readers["C"].serves(data); got != c.c {
			t.Errorf("%s: one whose key forbids permissions reads it: %v, want %v", c.name, got, c.c)
		}
		if _, got := readers["O"].serves(data); got != c.o {
			t.Errorf("%s: one whose key forbids nothing reads it: %v, want %v", c.name, got, c.o)
		}
	}
}

// workspaceOf is the workspace of session s.
func (e *env) workspaceOf(t *testing.T, s string) string {
	t.Helper()
	ws, found, err := e.store.WorkspaceOf(ids.SessionID(s))
	if err != nil || !found {
		t.Fatalf("the workspace of %s: %v %v", s, found, err)
	}
	return string(ws)
}

// Control's own ons, over the record, are no caller's to remove.
func TestControlsOwnOnStays(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	on, err := e.q.RegisterRecordOn(queue.DefaultTeam, "workspace.applied", queue.Action{Queue: queue.KindPutAway}, "builtin/x", 0)
	if err != nil {
		t.Fatal(err)
	}
	if code, raw := with(t, e, token, "DELETE", "/api/v0/ons/"+on.ID, ""); code != http.StatusNotFound {
		t.Errorf("remove it: %d %s, want 404", code, raw)
	}
	if ons, err := e.q.ListOns(queue.DefaultTeam); err != nil || !slices.ContainsFunc(ons, func(o queue.On) bool { return o.ID == on.ID }) {
		t.Errorf("it is gone (%v): %+v", err, ons)
	}
}

// A workspace made of another's folders reads them off it, so the caller's key
// decides that read, on the sessions in it.
func TestFoldersOfIsARead(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	sess := e.newSession(t, t.TempDir(), false)
	ws := e.workspaceOf(t, sess)
	blind := keyWith(t, e, token, "blind", `"policy":{"forbid":[{"action":"read","on":"Session::`+sess+`"}]}`)
	body := `{"folders_of":{"workspace":"` + ws + `"},"mode":"direct"}`
	if code, raw := with(t, e, blind.Key, "POST", "/api/v0/workspaces", body); code != http.StatusForbidden || !strings.Contains(raw, "forbid read on Session::"+sess) {
		t.Errorf("a key that may not read it: %d %s, want 403 by its line", code, raw)
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/workspaces", body); code != http.StatusCreated {
		t.Errorf("one that may: %d %s", code, raw)
	}
}
