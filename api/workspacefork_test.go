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

// POST /api/v0/workspaces with from made a workspace from another's copy.
// Copy is retired (0.7.7): it makes none, whatever else the body says, and
// records nothing. One made before reads back with from, and its changes are
// never applied: apply, update and the preview refuse it.
func TestCreateWorkspaceFrom(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	post := func(body string) (int, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(body)))
		return resp.StatusCode, raw
	}
	const machine = "con_0123456789abcdef"
	src := e.copyWorkspace(t, "fld_0123456789abcdef", machine)
	before, _ := e.store.Workspaces()
	for _, body := range []string{
		`{"from":{"workspace":"` + src + `","checkpoint":"base"},"idempotency_key":"f1"}`,
		`{"from":{"workspace":"` + src + `","checkpoint":"base"}}`,
		`{"from":{"workspace":"` + src + `","checkpoint":"base"},"mode":"direct"}`,
		`{"from":{"workspace":"ws_dead0000dead0000","checkpoint":"base"}}`,
	} {
		if code, raw := post(body); code != http.StatusGone || !strings.Contains(raw, queue.CopyWorkspaceRetired) {
			t.Errorf("%s: %d %s, want 410", body, code, raw)
		}
	}
	if after, _ := e.store.Workspaces(); len(after) != len(before) {
		t.Fatalf("a refused fork was recorded: %d workspaces, was %d", len(after), len(before))
	}

	// A fork made before Copy was retired.
	fork := queue.NewID("ws_")
	sb := true
	if _, _, err := e.store.Append(event.Event{ID: "wc_" + fork, Kind: event.WorkspaceCreated, Time: time.Now().UTC(), Workspace: fork,
		FolderRef: "fld_0123456789abcdef", Machine: machine, Sandbox: &sb, Mode: store.ModeCopy,
		MadeFrom: &event.WorkspaceFrom{Workspace: src, Checkpoint: "base"}}); err != nil {
		t.Fatal(err)
	}
	resp, raw := do(t, e.req(t, "GET", "/api/v0/workspaces/"+fork, nil))
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, `"from":{"workspace":"`+src+`","checkpoint":"base"}`) {
		t.Fatalf("get fork: %d %s", resp.StatusCode, raw)
	}
	for _, path := range []string{"/apply", "/update"} {
		resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces/"+fork+path, nil))
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, forkNotApplied) {
			t.Errorf("%s of a fork: %d %s, want 400", path, resp.StatusCode, raw)
		}
	}
	resp, raw = do(t, e.req(t, "GET", "/api/v0/workspaces/"+fork+"/changes", nil))
	var page WorkspaceChangesPage
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &page) != nil || page.Why != forkNotApplied || len(page.Files) != 0 {
		t.Fatalf("preview of a fork: %d %s", resp.StatusCode, raw)
	}
}
