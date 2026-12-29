package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/folders"
)

// The folder side leaves a folder inside an old copy alone, by its own path or
// by a link to it: it is refused before anything of it is read, written or
// mounted. A folder beside the copies is as any other.
func TestTheFolderSideLeavesOldCopiesAlone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	copies, beside := filepath.Join(root, "copies"), filepath.Join(root, "copies-of-mine")
	in := filepath.Join(copies, "ws_0123456789abcdef", "src")
	for _, d := range []string{in, beside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(in, link); err != nil {
		t.Fatal(err)
	}
	c := folderSide(t.TempDir(), copies, (*folders.Registry)(nil), nil)
	for path, refused := range map[string]bool{in: true, link: true, copies: true, beside: false, root: false} {
		if err := c.Prepare(path); (err != nil) != refused {
			t.Errorf("%s: %v, want refused %v", path, err, refused)
		}
	}
}
