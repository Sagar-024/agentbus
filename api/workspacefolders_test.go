package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/store"
)

// A workspace of several folders was a copy that held each side by side.
// Copy is retired (0.7.7): POST /api/v0/workspaces with folders makes none,
// and records nothing. A copy workspace of several folders made before reads
// back with the list, and without folder or folder_ref, so no reader takes one
// folder for the whole workspace.
func TestCreateWorkspaceFolders(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	dir := t.TempDir()
	var refs []string
	for _, n := range []string{"framework", "cockpit", "notes"} {
		p := filepath.Join(dir, n)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		ref, _ := e.folderRef(t, p)
		refs = append(refs, ref)
	}
	machine := e.fr.Machine()
	before, _ := e.store.Workspaces()
	body := fmt.Sprintf(`{"folders":[{"folder_ref":%q},{"folder_ref":%q},{"folder_ref":%q}],"machine":%q}`, refs[0], refs[1], refs[2], machine)
	for _, b := range []string{body, strings.Replace(body, `"machine"`, `"mode":"copy","machine"`, 1)} {
		if resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(b))); resp.StatusCode != http.StatusGone {
			t.Fatalf("create: %d %s, want 410", resp.StatusCode, raw)
		}
	}
	if after, _ := e.store.Workspaces(); len(after) != len(before) {
		t.Fatalf("a refused workspace was recorded: %d, was %d", len(after), len(before))
	}
	id := e.copyWorkspaceOf(t, machine, event.WorkspaceFolderEntry{Name: "framework", FolderRef: refs[0]},
		event.WorkspaceFolderEntry{Name: "cockpit", FolderRef: refs[1]}, event.WorkspaceFolderEntry{Name: "notes", FolderRef: refs[2]})
	resp, raw := do(t, e.req(t, "GET", "/api/v0/workspaces/"+id, nil))
	var ws store.Workspace
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &ws) != nil {
		t.Fatalf("read: %d %s", resp.StatusCode, raw)
	}
	if ws.Folder != "" || ws.FolderRef != "" || !ws.Sandbox || ws.Machine != machine || len(ws.Folders) != 3 {
		t.Fatalf("workspace: %s", raw)
	}
	for i, n := range []ids.FolderName{"framework", "cockpit", "notes"} {
		if f := ws.Folders[i]; f.Name != n || f.FolderRef != refs[i] {
			t.Errorf("folder %d: %+v, want %s %s", i, f, n, refs[i])
		}
	}
}

// One entry in folders is today's workspace: folder and folder_ref set, one
// folder with no name, as its workspace is the folder itself.
func TestCreateWorkspaceOneFolderList(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(fmt.Sprintf(`{"folders":[{"folder_ref":%q}],"machine":%q,"mode":"direct"}`, ref, machine))))
	var ws store.Workspace
	if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &ws) != nil {
		t.Fatalf("create: %d %s", resp.StatusCode, raw)
	}
	if ws.FolderRef != ref || len(ws.Folders) != 1 || ws.Folders[0].Name != "" || ws.Folders[0].FolderRef != ref {
		t.Fatalf("one folder: %s", raw)
	}
}

// What a workspace with several folders refuses: direct mode, with 400, and,
// once Copy is retired, every other shape with 410 before it is read further.
func TestCreateWorkspaceFoldersRefused(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ra, machine := e.folderRef(t, t.TempDir())
	rb, _ := e.folderRef(t, t.TempDir())
	many := make([]string, MaxWorkspaceFolders+1)
	for i := range many {
		r, _ := e.folderRef(t, t.TempDir())
		many[i] = fmt.Sprintf(`{"folder_ref":%q}`, r)
	}
	for _, body := range []string{
		fmt.Sprintf(`{"folders":[{"folder_ref":%q},{"folder_ref":%q}],"machine":%q,"mode":"direct"}`, ra, rb, machine),
		fmt.Sprintf(`{"folders":[{"folder_ref":%q},{"folder_ref":%q}],"folder_ref":%q,"machine":%q}`, ra, rb, ra, machine),
		fmt.Sprintf(`{"folders":[{"folder_ref":%q},{"folder_ref":%q}],"machine":%q}`, ra, ra, machine),
		fmt.Sprintf(`{"folders":[{"folder_ref":%q},{}],"machine":%q}`, ra, machine),
		fmt.Sprintf(`{"folders":[{"folder_ref":%q},{"folder_ref":"fld_9999999999999999"}],"machine":%q}`, ra, machine),
		fmt.Sprintf(`{"folders":[%s],"machine":%q}`, strings.Join(many, ","), machine),
	} {
		want := http.StatusGone
		if strings.Contains(body, `"mode":"direct"`) {
			want = http.StatusBadRequest
		}
		if resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(body))); resp.StatusCode != want {
			t.Errorf("POST /workspaces %s: %d %s, want %d", body, resp.StatusCode, raw, want)
		}
	}
}

// A folder's name is one safe path part: accents and other characters become
// -, a long name is cut to fit with its suffix, and . or any spelling of
// .git is no name.
func TestFolderName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"agentbus-framework":     "agentbus-framework",
		"caf\u00e9":              "caf-",
		"cafe\u0301":             "cafe-",
		"my repo":                "my-repo",
		".":                      "folder",
		"..":                     "folder",
		".git":                   "folder",
		".git.":                  "folder",
		".GIT..":                 "folder",
		"git~1":                  "git-1",
		".dotfiles":              ".dotfiles",
		strings.Repeat("a", 300): strings.Repeat("a", maxFolderName),
	} {
		if got := folderName(in); got != want {
			t.Errorf("folderName(%q) = %q, want %q", in, got, want)
		}
	}
	used := map[string]bool{}
	long := folderName(strings.Repeat("b", 300))
	if a, b := uniqueName(long, used), uniqueName(long, used); a == b || len(b) > 255 {
		t.Errorf("unique long names: %q %q", a, b)
	}
}
