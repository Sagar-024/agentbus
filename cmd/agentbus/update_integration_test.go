//go:build integration

package main

// Update from the person's folder, end to end over HTTP in agentbus up: a
// sandbox session's copy falls behind the folder (the person edited it), an
// apply is refused, an update brings the folder in by a three-way merge, and
// the apply then writes only the session's own work. A stand-in claude edits
// the files, so no model is called.

import (
	"net/http"
	"testing"
)

type updateAnswer struct {
	State      string
	Updated    bool
	Conflicts  []string
	Unresolved []string
	Error      string
}

func (c *client) update(ws string) (int, updateAnswer) {
	return c.updateWith(ws, map[string]any{})
}

// updateWith posts an update of ws, which answers 202 at once, and answers
// the outcome the reply named, read from the record.
func (c *client) updateWith(ws string, body map[string]any) (int, updateAnswer) {
	var u updateAnswer
	code, out := c.call("POST", "/api/v0/workspaces/"+ws+"/update", body, &u)
	if code != http.StatusAccepted {
		return code, u
	}
	e := awaitAction(c.t, c.get, ws, code, []byte(out))
	if up := e.Updated; up != nil {
		u = updateAnswer{State: up.Result, Updated: up.Result != "conflict", Conflicts: up.Conflicts, Unresolved: up.Unresolved, Error: up.Error}
	} else if f := e.Failed; f != nil {
		u = updateAnswer{State: "failed", Error: f.Error}
	}
	return code, u
}

// A direct (sandbox false) workspace has no copy, so an update is refused.
func TestUpdateDirectWorkspaceRefused(t *testing.T) {
	t.Parallel()
	bin, bins := built(t), standInDir(t)
	home := t.TempDir()
	p := startProc(t, bin, home, bins, "up", "-listen", anyPort, "-replay=false")
	c := waitService(t, p, home)
	folder := personFolder(t)

	var ws struct {
		Workspace string `json:"workspace"`
	}
	if code, out := c.postWorkspace(map[string]any{"folder": folder, "mode": "direct"}, &ws); code != http.StatusCreated || ws.Workspace == "" {
		t.Fatalf("create direct workspace: %d %s", code, out)
	}
	if code, u := c.update(ws.Workspace); code != http.StatusBadRequest {
		t.Fatalf("update of a direct workspace: %d %+v, want 400", code, u)
	}
}
