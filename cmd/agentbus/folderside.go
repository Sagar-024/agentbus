package main

// The folder side, in the runner of each machine. A runner holds its
// machine's folders, makes each session's copy from its folder by clone or
// overlay, and applies changes back into the folder (package connector,
// which is no program of its own since 0.5). In agentbus up it shares the
// control plane's blob store on the same disk, so nothing is sent over
// HTTP; a runner of a server keeps its own store, with the server's behind
// it.

import (
	"errors"
	"net/http"
	"path/filepath"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/connector"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/jobs"
)

// blobClient is the control plane's blob store over HTTP, with a runner's
// token: no overall timeout, since a blob is as big as a file. A status
// control did not send (a proxy's, while control restarts) is no answer
// (jobs.FromControl).
func blobClient(server, token string) blobs.Client {
	return blobs.Client{URL: server, Token: token, HTTP: &http.Client{Transport: http.DefaultTransport}, Answered: jobs.FromControl,
		Limit: &blobs.Limit{}}
}

// cacheDir is a runner's own blob store, in its data
// folder: apart from the control plane's (blobs), whose sweep keeps what
// open sessions need, so a cache's sweep never reaches control's blobs even
// where the two share a data folder.
const cacheDir = "blob-cache"

// folderSide is this machine's folder side, for its runner to do its folder
// jobs and lend from (runner.Config.FolderSide, Lender). store is the
// runner's own, up's built-in one's too, and the control plane's is set as
// its Remote once the runner has its token.
func folderSide(home, copies string, fr *folders.Registry, store *blobs.Store) *connector.Connector {
	c := &connector.Connector{Folders: fr, Store: store, State: filepath.Join(home, "connector"), Link: isolation.Clone}
	// A folder inside an old copy is no folder of the person's: nothing reads or
	// writes it, and its overlay is not mounted again for it.
	c.Prepare = func(path string) error {
		if insideCopy(copies, path) {
			return errInCopy
		}
		return nil
	}
	return c
}

var errInCopy = errors.New("the folder is inside a copy")

// insideCopy says path, as the disk finds it (links followed), is copies or below
// it.
func insideCopy(copies, path string) bool {
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	rel, err := filepath.Rel(real(copies), real(path))
	return copies != "" && err == nil && filepath.IsLocal(rel)
}
