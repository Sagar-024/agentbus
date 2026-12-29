package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// POST /api/v0/workspaces takes mode: direct, or copy, which is retired
// (0.7.7). A workspace of mode copy, asked for or by default, or made from a
// copy, is refused with 410 and nothing is recorded; a direct one is made. A
// copy workspace made before reads back with its mode, a session in it lists
// with it, and a retry of the request that made it gets it back.
func TestWorkspaceMode(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	make := func(body string) (int, store.Workspace, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(body)))
		var ws store.Workspace
		_ = json.Unmarshal([]byte(raw), &ws)
		return resp.StatusCode, ws, raw
	}
	made := func() int {
		t.Helper()
		all, err := e.store.Workspaces()
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	code, ws, raw := make(`{"folder_ref":"fld_0000000000000005","mode":"direct"}`)
	if code != http.StatusCreated || ws.Mode != store.ModeDirect || ws.Sandbox {
		t.Errorf("direct: %d %s", code, raw)
	}
	if made, found, err := e.store.EventByID("", "", "wc_"+ws.ID); err != nil || !found || made.Mode != store.ModeDirect {
		t.Errorf("workspace.created mode %q (%v %v), want direct", made.Mode, found, err)
	}
	cp := store.Workspace{ID: e.copyWorkspace(t, "fld_000000000000000b", "")}
	before := made()
	for _, body := range []string{
		`{"folder_ref":"fld_0000000000000001"}`,
		`{"folder_ref":"fld_0000000000000003","mode":"copy"}`,
		`{"folder_ref":"fld_0000000000000003","mode":"copy","idempotency_key":"new"}`,
		`{"folders":[{"folder_ref":"fld_0000000000000003"},{"folder_ref":"fld_0000000000000004"}]}`,
		`{"from":{"workspace":"` + cp.ID + `","checkpoint":"base"}}`,
		`{"from":{"workspace":"` + cp.ID + `","checkpoint":"base"},"mode":"copy","idempotency_key":"f1"}`,
		`{"folders_of":{"workspace":"` + cp.ID + `"}}`,
	} {
		if code, _, raw := make(body); code != http.StatusGone || !strings.Contains(raw, queue.CopyWorkspaceRetired) {
			t.Errorf("%s: %d %s, want 410 with queue.CopyWorkspaceRetired", body, code, raw)
		}
	}
	if n := made(); n != before {
		t.Errorf("the refused requests made %d workspaces", n-before)
	}
	for _, mode := range []string{"locked", "sandbox"} {
		if code, _, raw := make(`{"folder_ref":"fld_0000000000000009","mode":"` + mode + `"}`); code != http.StatusBadRequest || !strings.Contains(raw, "mode must be direct or copy") {
			t.Errorf("mode %s: %d %s, want 400", mode, code, raw)
		}
	}
	// sandbox, the switch from before mode, is gone: a body that sends it is
	// refused as any unknown field is.
	for _, body := range []string{
		`{"folder_ref":"fld_0000000000000009","sandbox":true}`,
		`{"folder_ref":"fld_0000000000000009","mode":"direct","sandbox":false}`,
	} {
		if code, _, raw := make(body); code != http.StatusBadRequest || !strings.Contains(raw, badWorkspace) {
			t.Errorf("%s: %d %s, want 400", body, code, raw)
		}
	}

	// A copy workspace one key made before Copy was retired: the request sent
	// again gets it, with no mode or with copy spelled out, and nothing more
	// is made. Another mode under the key is another request.
	sb := true
	keyed := queue.NewID("ws_")
	hash := requestHash("", "fld_000000000000000a", "", "true")
	if _, _, err := e.store.Append(event.Event{ID: "wc_" + keyed, Kind: event.WorkspaceCreated, Time: time.Now().UTC(), Workspace: keyed,
		FolderRef: "fld_000000000000000a", Sandbox: &sb, Mode: store.ModeCopy, IdempotencyKey: "m1", RequestHash: hash}); err != nil {
		t.Fatal(err)
	}
	before = made()
	for _, body := range []string{`{"folder_ref":"fld_000000000000000a","idempotency_key":"m1"}`, `{"folder_ref":"fld_000000000000000a","idempotency_key":"m1","mode":"copy"}`} {
		if code, ws, raw := make(body); code/100 != 2 || ws.ID != keyed || ws.Mode != store.ModeCopy {
			t.Errorf("%s, a retry of the key: %d %s, want %s", body, code, raw, keyed)
		}
	}
	if code, _, raw := make(`{"folder_ref":"fld_000000000000000a","idempotency_key":"m1","mode":"direct"}`); code != http.StatusConflict {
		t.Errorf("the key with another mode: %d %s, want 409", code, raw)
	}
	if n := made(); n != before {
		t.Errorf("the retries made %d workspaces", n-before)
	}

	// A copy workspace reads back with its mode, and a session in it lists
	// with it.
	resp, raw := do(t, e.req(t, "GET", "/api/v0/workspaces/"+cp.ID, nil))
	var back store.Workspace
	if resp.StatusCode != 200 || json.Unmarshal([]byte(raw), &back) != nil || back.Mode != store.ModeCopy || !back.Sandbox {
		t.Errorf("GET of a copy workspace: %d %s", resp.StatusCode, raw)
	}
	resp, raw = do(t, e.req(t, "POST", "/api/v0/sessions", strings.NewReader(`{"workspace":"`+cp.ID+`"}`)))
	var sc SessionCreated
	if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &sc) != nil {
		t.Fatalf("session: %d %s", resp.StatusCode, raw)
	}
	_, raw = do(t, e.req(t, "GET", "/api/v0/sessions", nil))
	var snap store.Snapshot
	if json.Unmarshal([]byte(raw), &snap) != nil {
		t.Fatalf("sessions: %s", raw)
	}
	found := false
	for _, s := range snap.Sessions {
		if s.ID == sc.Session {
			found = s.Mode == store.ModeCopy && s.Sandbox && s.Workspace == cp.ID
		}
	}
	if !found {
		t.Errorf("the session does not list with mode copy: %s", raw)
	}
}
