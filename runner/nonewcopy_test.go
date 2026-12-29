package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/isolation/copytest"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/workspace"
)

// Copy is retired (0.7.7): the runner makes no new copy, by any path that
// made one. Each turn is refused with queue.CopyRetired, nothing is made in
// the workdir, and the person's folder is as it was. isolate is the one place
// that made a copy; each path reaches it.
func TestNoNewCopyOnAnyPath(t *testing.T) {
	control := &settings.RunnerSettings{Permissions: settings.DefaultPolicy(), PermissionsVersion: "v1"}
	const ws = "ws_0123456789abcdef"
	const src = "ws_fedcba9876543210"
	reg, err := folders.Open(filepath.Join(t.TempDir(), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	folder, other := t.TempDir(), t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), "one\n")
	write(t, filepath.Join(other, "b.txt"), "two\n")
	one, err := reg.Register(folder)
	if err != nil {
		t.Fatal(err)
	}
	two, err := reg.Register(other)
	if err != nil {
		t.Fatal(err)
	}
	mine := reg.Machine()
	turn := queue.Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Prompt: "hi", Workspace: ws, Isolate: true}
	with := func(f func(*queue.Spec)) queue.Spec {
		s := turn
		f(&s)
		return s
	}
	cases := []struct {
		name string
		spec queue.Spec
		w    *queue.Workspace
		// source: the workspace a fork is made from has a copy here,
		// holding the checkpoint, so only a new copy is missing.
		source bool
	}{
		{name: "a first turn on a folder by path", spec: with(func(s *queue.Spec) { s.Folder = folder })},
		{name: "a first turn on a folder by reference", spec: with(func(s *queue.Spec) { s.FolderRef, s.Machine = one, mine })},
		{name: "an asked session's first turn", spec: with(func(s *queue.Spec) { s.FolderRef, s.Machine, s.Asked = one, mine, true })},
		{name: "a first turn of several folders", spec: with(func(s *queue.Spec) {
			s.Machine, s.Folders = mine, []workspace.Place{{Name: "a", Ref: one}, {Name: "b", Ref: two}}
		})},
		{name: "a turn after a close or a put-away", spec: with(func(s *queue.Spec) { s.FolderRef, s.Machine = one, mine }),
			w: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: ws, CopyClosed: true}},
		{name: "a fork from a checkpoint", spec: with(func(s *queue.Spec) {
			s.FolderRef, s.Machine = one, mine
			s.Fork = &queue.Fork{Workspace: ids.WorkspaceID(src), Checkpoint: isolation.Base}
		}), source: true},
		{name: "a fork whose copy was put away", spec: with(func(s *queue.Spec) {
			s.FolderRef, s.Machine = one, mine
			s.Fork = &queue.Fork{Workspace: ids.WorkspaceID(src), Checkpoint: isolation.Base}
		}), w: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: ws, CopyClosed: true}, source: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			workdir := filepath.Join(t.TempDir(), "copies")
			if c.source {
				s := existingCopy(t, workdir, src, folder)
				defer isolation.Close(s)
			}
			r := &Runner{cfg: Config{Workdir: workdir, Folders: reg, Logf: t.Logf}}
			at := &attempt{settings: control, job: queue.Job{ID: "j1", Kind: queue.KindTurn, Spec: c.spec, Workspace: c.w}}
			res := r.prepare(context.Background(), at)
			if res == nil || res.Refused != queue.CopyRetired {
				t.Fatalf("prepare: %+v, want the turn refused with queue.CopyRetired", res)
			}
			if at.space != nil || at.ws != nil {
				t.Fatalf("a refused turn holds a copy: %+v %+v", at.space, at.ws)
			}
			if _, err := isolation.LoadID(workdir, ws); err == nil {
				t.Fatal("a new copy was made")
			}
			for _, e := range entries(t, workdir) {
				if e != src && e != ".isolation" {
					t.Fatalf("the workdir holds %q, want nothing new", e)
				}
			}
			if b, err := os.ReadFile(filepath.Join(folder, "a.txt")); err != nil || string(b) != "one\n" {
				t.Fatalf("the folder's a.txt: %q %v", b, err)
			}
		})
	}
}

// A copy that exists goes on working: a turn of its workspace, recorded or
// found before control recorded it, runs in it, so does a turn of an asked
// session in the same copy, and nothing new is made.
func TestAnExistingCopyStillTakesTurns(t *testing.T) {
	control := &settings.RunnerSettings{Permissions: settings.DefaultPolicy(), PermissionsVersion: "v1"}
	const ws = "ws_0123456789abcdef"
	folder := t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), "one\n")
	spec := queue.Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Prompt: "hi", Workspace: ws, Isolate: true, Folder: folder}
	for _, c := range []struct {
		name string
		w    *queue.Workspace
		sess ids.SessionID
	}{
		{name: "recorded", w: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: ws}},
		{name: "recorded, an asked session in the same copy", w: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: ws}, sess: "s_asked"},
		{name: "not recorded yet"},
	} {
		t.Run(c.name, func(t *testing.T) {
			workdir := filepath.Join(t.TempDir(), "copies")
			s := existingCopy(t, workdir, ws, folder)
			defer isolation.Close(s)
			write(t, filepath.Join(s.Dir, "work.txt"), "earlier work\n")
			r := &Runner{cfg: Config{Workdir: workdir, Logf: t.Logf}}
			sp := spec
			sp.Session = c.sess
			at := &attempt{settings: control, job: queue.Job{ID: "j2", Kind: queue.KindTurn, Spec: sp, Workspace: c.w}}
			if res := r.prepare(context.Background(), at); res != nil {
				t.Fatalf("prepare: %+v, want the turn to run in the copy", res)
			}
			if at.space == nil || at.space.Root != s.Root {
				t.Fatalf("the turn runs in %+v, want the copy that exists", at.space)
			}
			if b, err := os.ReadFile(filepath.Join(at.folder, "work.txt")); err != nil || string(b) != "earlier work\n" {
				t.Fatalf("the copy's work: %q %v", b, err)
			}
		})
	}
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

// existingCopy is a copy of folder that exists already, made as a runner made
// one before Copy was retired (copytest), under the workspace id ws.
func existingCopy(t *testing.T, workdir, ws, folder string) *isolation.Space {
	t.Helper()
	return copytest.Made(t, workdir, workspace.KeyOf(ws, ""), folder)
}
