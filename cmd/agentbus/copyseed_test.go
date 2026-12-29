package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation/copytest"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/workspace"
)

// copySession is a session in a copy workspace of folder that exists already:
// what a release before 0.7.7 left, for a test of how such a copy goes on
// (Copy is retired: POST /api/v0/workspaces makes none). The folder is
// registered on its machine as any is, by a direct workspace of it; the copy
// workspace is the workspace.created that release wrote, appended to svc's
// record; and its copy is on up's built-in runner, of data folder home, made as
// that runner made it (isolation/copytest). It answers the session and the
// workspace.
func copySession(t *testing.T, svc *service, tok, folder string, wsBody map[string]any) (session, ws string) {
	t.Helper()
	body := map[string]any{"mode": "direct"}
	for k, v := range wsBody {
		body[k] = v
	}
	body["mode"] = "direct"
	if folder != "" && body["folder"] == nil && body["folder_ref"] == nil {
		body["folder"] = folder
	}
	direct := newWorkspaceOf(t, svc, tok, body)
	w, ok, err := svc.store.Workspace(ids.WorkspaceID(direct))
	if err != nil || !ok || w.FolderRef == "" {
		t.Fatalf("the folder's workspace %s: %+v %v %v", direct, w, ok, err)
	}
	ws = copyWorkspaceOf(t, svc, w.FolderRef, w.Machine)
	dir, ok := machineCopies.Load(string(w.Machine))
	if !ok {
		dir = copiesOf(t, svc)
	}
	copytest.Made(t, dir.(string), workspace.KeyOf(ws, ""), folder)
	return openSessionIn(t, svc, tok, ws), ws
}

// openSessionIn opens a session in the workspace ws of svc.
func openSessionIn(t *testing.T, svc *service, tok, ws string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"workspace": ws})
	code, out, raw := postAPI(t, svc, tok, "/api/v0/sessions", b)
	session, _ := out["session"].(string)
	if code != http.StatusCreated || session == "" {
		t.Fatalf("POST /api/v0/sessions in %s: %d %s", ws, code, raw)
	}
	return session
}

// copiesOf is where the runner of control svc keeps its copies (runnerCopies).
func copiesOf(t *testing.T, svc *service) string {
	t.Helper()
	dir, ok := runnerCopies.Load("http://" + svc.addr)
	if !ok {
		t.Fatal("copiesOf: no runner of this control was started by startT, so where it keeps copies is not known")
	}
	return dir.(string)
}

// copyWorkspaceOf appends to svc's record the workspace.created of a copy
// workspace of the folder ref on machine, as POST /api/v0/workspaces wrote it
// before Copy was retired, and answers its id.
func copyWorkspaceOf(t *testing.T, svc *service, ref, machine string) string {
	t.Helper()
	id := queue.NewID("ws_")
	yes := true
	if _, _, err := svc.store.Append(event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Time: time.Now().UTC(),
		Workspace: id, FolderRef: ref, Machine: machine, Sandbox: &yes, Mode: store.ModeCopy}); err != nil {
		t.Fatal(err)
	}
	return id
}

// newCopies is where a runner with its own folder at root makes copies, by
// the real path the runner uses (realRunnerFolder).
func newCopies(root string) string {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return copiesIn(workOf(root))
}

// runnerFolderOf is the path of the folder ref on the runner of machine, or
// with none known (machineCopies) the runner of control svc, read from that
// runner's folders (read only): the runner's folder holds its copies under
// work/copies and its folders under state.
func runnerFolderOf(t *testing.T, svc *service, machine, ref string) string {
	t.Helper()
	dir, ok := machineCopies.Load(machine)
	if !ok {
		dir = copiesOf(t, svc)
	}
	root := filepath.Dir(filepath.Dir(dir.(string)))
	b, err := os.ReadFile(filepath.Join(stateOf(root), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Folders map[string]struct {
			Path string `json:"path"`
		} `json:"folders"`
	}
	if json.Unmarshal(b, &f) != nil || f.Folders[ref].Path == "" {
		t.Fatalf("runnerFolderOf: no folder %s on the runner: %s", ref, b)
	}
	return f.Folders[ref].Path
}
