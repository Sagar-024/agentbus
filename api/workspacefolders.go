package api

// What a request's key made, and where a workspace's folders are for a job.

import (
	"net/http"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/workspace"
)

// workspaceByKey answers a retry of POST /api/v0/workspaces whose key already
// made a workspace: 201 with it, or 409 when the key made it of other
// fields. done is false when the key made none (or there is no key).
func (a *API) workspaceByKey(w http.ResponseWriter, key, hash string) (done bool) {
	if key == "" {
		return false
	}
	id, hitHash, found, err := a.cfg.Store.CreatedByKey(event.WorkspaceCreated, "$.workspace", key)
	switch {
	case err != nil:
		a.internal(w)
		return true
	case !found:
		return false
	case hitHash != hash:
		writeError(w, http.StatusConflict, workspaceConflict)
		return true
	}
	a.replyWorkspace(w, id)
	return true
}

// Places are a workspace's folders as a job names them, when it has several
// (queue.Spec.Folders): one folder goes in FolderRef, as always.
func Places(w store.Workspace) []workspace.Place {
	if len(w.Folders) < 2 {
		return nil
	}
	out := make([]workspace.Place, len(w.Folders))
	for i, f := range w.Folders {
		out[i] = workspace.Place{Name: f.Name, Ref: f.FolderRef}
	}
	return out
}

// ForkOf is where a workspace made from another workspace's copy comes from,
// as a job names it, or nil for a workspace made from its folders.
func ForkOf(w store.Workspace) *queue.Fork {
	if w.From == nil {
		return nil
	}
	return &queue.Fork{Workspace: ids.WorkspaceID(w.From.Workspace), Checkpoint: w.From.Checkpoint}
}
