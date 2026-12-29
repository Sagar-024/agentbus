package runner

// The folder jobs of a runner's own machine. A runner holds its machine's folders
// (Config.Folders) and does their jobs through Config.FolderSide (package
// connector): it checks and registers a folder a person typed, and lists or
// makes one as they browse. A runner never touches a folder of another machine,
// and a session's work comes only to the runner of its folder's machine
// (queue.Take).

import (
	"context"
	"net/http"

	"github.com/staysup/agentbus/queue"
)

// FolderSide is what a runner does to its machine's folders (connector.Jobs).
// Its errors are in fixed wording for the person: they name no path.
type FolderSide interface {
	// FolderJob checks the folder at path, a folder a person typed, and
	// registers it: it answers the folder's reference, or why it cannot
	// be used, in one sentence.
	FolderJob(ctx context.Context, path string) (ref string, err error)
	// ListJob lists the folders inside the folder at path ("~" or a path
	// starting with ~/ is the home): names only, never a file's content.
	ListJob(ctx context.Context, path string) (queue.FolderListing, error)
	// MakeJob makes a new folder, name, inside the folder at parent, and
	// answers its path. It registers nothing.
	MakeJob(ctx context.Context, parent, name string) (made string, err error)
}

// folderWork does a folder job of this machine. It stops reading the folder once
// the job is cancelled, the attempt is no longer current, or the runner stops.
func (r *Runner) folderWork(ctx context.Context, at *attempt) queue.Finish {
	ctx, stop := attemptContext(ctx, at)
	defer stop()
	sp := at.job.Spec
	refuse := func(msg string) queue.Finish {
		return queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup, Result: mustJSON(queue.Result{Refused: msg, Status: http.StatusConflict})}
	}
	if r.cfg.FolderSide == nil || sp.Machine != r.cfg.Folders.Machine() {
		return refuse("this runner is not on the machine of the job's folder")
	}
	if sp.FolderOp != "" {
		return r.browseWork(ctx, sp)
	}
	paths := sp.TypedFolders
	if len(paths) == 0 && sp.Folder != "" {
		paths = []string{sp.Folder}
	}
	if len(paths) == 0 {
		// Control keeps a typed path in memory only, and hands it out
		// once: it restarted since, or an earlier attempt took it.
		return refuse("the folder's path is no longer known; send it again")
	}
	// One folder that cannot be used refuses the whole job. Those
	// checked before it stay registered on this machine, as any typed
	// folder does.
	refs := make([]string, 0, len(paths))
	for _, p := range paths {
		ref, err := r.cfg.FolderSide.FolderJob(ctx, p)
		if err != nil {
			return queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup,
				Result: mustJSON(queue.Result{Refused: err.Error(), Status: http.StatusBadRequest})}
		}
		refs = append(refs, ref)
	}
	// Reported before the job ends, so GET /api/v0/folders lists them
	// by the time the job's result says they are registered.
	r.beat(ctx)
	res := queue.Result{FolderRef: refs[0]}
	if len(refs) > 1 {
		res.FolderRef, res.FolderRefs = "", refs
	}
	return queue.Finish{Status: queue.Finished, Result: mustJSON(res)}
}

// browseWork does a folder list or make job of this machine: its folder (and
// a make's name) came with the take (Spec.FolderArgs). It answers the
// listing or the new folder's path, or why not in one sentence.
func (r *Runner) browseWork(ctx context.Context, sp queue.Spec) queue.Finish {
	refuse := func(msg string) queue.Finish {
		return queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup,
			Result: mustJSON(queue.Result{Refused: msg, Status: http.StatusBadRequest})}
	}
	args := sp.FolderArgs
	switch {
	case sp.FolderOp == queue.FolderList && len(args) == 1:
		l, err := r.cfg.FolderSide.ListJob(ctx, args[0])
		if err != nil {
			return refuse(err.Error())
		}
		return queue.Finish{Status: queue.Finished, Result: mustJSON(queue.Result{Listing: &l})}
	case sp.FolderOp == queue.FolderMake && len(args) == 2:
		made, err := r.cfg.FolderSide.MakeJob(ctx, args[0], args[1])
		if err != nil {
			return refuse(err.Error())
		}
		return queue.Finish{Status: queue.Finished, Result: mustJSON(queue.Result{Made: made})}
	case len(args) == 0:
		// Held in control's memory only, and handed out once.
		return refuse("the folder's path is no longer known; send it again")
	}
	return refuse("this runner does not know that folder job; update agentbus on this machine")
}

// attemptContext is ctx, ended also when the attempt's job is cancelled or
// the attempt is no longer current.
func attemptContext(ctx context.Context, at *attempt) (context.Context, context.CancelFunc) {
	c, stop := context.WithCancel(ctx)
	go func() {
		select {
		case <-at.cancel:
		case <-at.stale:
		case <-c.Done():
		}
		stop()
	}()
	return c, stop
}
