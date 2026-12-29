package connector

// The answers of an apply and its preview, which no job asks for any more: this
// code goes with the copies' own (isolation).

import "encoding/json"

// ApplyConflict is one file an apply would not overwrite, and why.
type ApplyConflict struct {
	Path string `json:"path"`
	Why  string `json:"why"`
	// Markers: the file is refused because it still holds the conflict
	// markers an update's merge left, or is as an update left it
	// (Spec.CheckLeft), not because the folder changed. The agent combining
	// it clears it; an update does not.
	Markers bool `json:"markers,omitempty" doc:"The file still holds the conflict markers an update's merge left (<<<<<<< this session ... >>>>>>> your folder), rather than having changed in the folder: the agent combining it in a turn clears it, an update does not."`
}

// LeftFile is event.LeftFile's shape: a path an update left as it was.
type LeftFile struct {
	Path   string
	Hash   string
	Update string
}

// PreviewResult is what an apply would do, as its dry run (KindPreview)
// found it: nothing was written.
type PreviewResult struct {
	// Files: each file the apply would write or remove, and each file that
	// would refuse it, sorted by path. Count is all of them; Files may hold
	// fewer, with Truncated (Fit).
	Files     []PreviewFile `json:"files"`
	Count     int           `json:"count"`
	Truncated bool          `json:"truncated,omitempty"`
	// DiffsCut: some files have no diff because all diffs together passed
	// their budget, or to keep the result small.
	DiffsCut bool `json:"diffs_cut,omitempty"`
	// DiffsWhy: why no file has a diff, when the runner could make none
	// (workspace.DiffsNoGit). Fixed wording.
	DiffsWhy string `json:"diffs_why,omitempty"`
	// Conflicts: the files that would refuse the apply, each with why, as
	// the apply itself would name them.
	Conflicts []ApplyConflict `json:"conflicts,omitempty"`
}

// PreviewFile is one file of a preview: its change against the person's
// folder now.
type PreviewFile struct {
	Path   string `json:"path"`
	Change string `json:"change"` // added, modified or deleted
	// Added and Removed: the diff's lines, as git counts them. 0 when there
	// is no diff.
	Added   int `json:"added"`
	Removed int `json:"removed"`
	// Diff: the unified diff from the folder now to what the apply would
	// write, for a small text file on both sides.
	Diff        *string `json:"diff,omitempty"`
	DiffLeftOut bool    `json:"diff_left_out,omitempty"`
	// OldMode and NewMode: the file's permission bits in the folder now and
	// as the apply leaves them, in octal ("0644"), when the apply changes
	// them. Empty when the mode stays, and for a file added or removed.
	OldMode string `json:"old_mode,omitempty"`
	NewMode string `json:"new_mode,omitempty"`
}

// Fit shrinks p so that its JSON is at most max bytes: first every diff
// goes, with its line counts, then the files no conflict names, from the
// end, then conflicts from the end, each with its file. So every conflict
// kept has its entry in Files. DiffsCut, DiffLeftOut and Truncated say so.
// Count stays the whole count.
func (p *PreviewResult) Fit(max int) {
	size := func() int { b, _ := json.Marshal(p); return len(b) }
	if size() <= max {
		return
	}
	for i := range p.Files {
		if f := &p.Files[i]; f.Diff != nil {
			f.Diff, f.Added, f.Removed, f.DiffLeftOut, p.DiffsCut = nil, 0, 0, true, true
		}
	}
	for size() > max && (len(p.Files) > 0 || len(p.Conflicts) > 0) {
		p.Truncated = true
		conflicted := map[string]bool{}
		for _, c := range p.Conflicts {
			conflicted[c.Path] = true
		}
		var others []int
		for i, f := range p.Files {
			if !conflicted[f.Path] {
				others = append(others, i)
			}
		}
		if len(others) > 0 {
			// Half of the other files go, the last ones.
			gone := map[int]bool{}
			for _, i := range others[len(others)/2:] {
				gone[i] = true
			}
			p.Files = keepFiles(p.Files, func(i int, _ PreviewFile) bool { return !gone[i] })
			continue
		}
		p.Conflicts = p.Conflicts[:len(p.Conflicts)/2]
		kept := map[string]bool{}
		for _, c := range p.Conflicts {
			kept[c.Path] = true
		}
		p.Files = keepFiles(p.Files, func(_ int, f PreviewFile) bool { return kept[f.Path] })
	}
}

// keepFiles is the files of fs that keep says to keep, in order.
func keepFiles(fs []PreviewFile, keep func(int, PreviewFile) bool) []PreviewFile {
	out := fs[:0:0]
	for i, f := range fs {
		if keep(i, f) {
			out = append(out, f)
		}
	}
	return out
}
