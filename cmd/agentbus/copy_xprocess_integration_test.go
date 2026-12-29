//go:build integration

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// copyRunner is a runner process of a test that needs its process: to stop
// it, and to read its copies on disk.
type copyRunner struct {
	cmd  *exec.Cmd
	home string
	done chan struct{} // closed when its stderr ends, as it exits
}

// startCopyRunner signs a runner in to x's control and starts it with folder,
// as addRunner does, and answers its process and home.
func (x *xproc) startCopyRunner(t *testing.T, name, folder string) *copyRunner {
	t.Helper()
	home := t.TempDir()
	x.copyRoots = append(x.copyRoots, home)
	signInRunner(t, x.base, x.tok, home, name)
	env := append(ownEnv(t).Environ(), runnerFolderEnv(home),
		"PATH="+fakeAgentDir(t)+string(os.PathListSeparator)+ownEnv(t).Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+t.TempDir())
	env = append(env, x.agentEnv...)
	cmd := exec.Command(x.bin, "runner", "-server", x.base, "-name", name, "-folder", folder, "-replay=false")
	cmd.Env = env
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	rn := &copyRunner{cmd: cmd, home: home, done: make(chan struct{})}
	ready := make(chan struct{})
	go func() {
		defer close(rn.done)
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		once := false
		for sc.Scan() {
			t.Logf("[runner:%s] %s", name, sc.Text())
			if !once && reRunnerReady.MatchString(sc.Text()) {
				once = true
				close(ready)
			}
		}
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		<-rn.done // a runner that does not stop on SIGTERM waits here
		_ = cmd.Wait()
	})
	select {
	case <-ready:
	case <-rn.done:
		t.Fatalf("runner %s exited before it was ready", name)
	}
	x.waitFolders(1)
	return rn
}

// copies is where the runner makes its copies, in its own folder.
func (rn *copyRunner) copies() string { return newCopies(rn.home) }

// turnState is a turn's state on control.
func (x *xproc) turnState(turn string) string {
	x.t.Helper()
	code, raw := x.get("/api/v0/turns/" + turn)
	var st struct {
		Turn struct {
			State string `json:"state"`
		} `json:"turn"`
	}
	if code != 200 || json.Unmarshal(raw, &st) != nil {
		return ""
	}
	return st.Turn.State
}

// #95: a Copy workspace's first turn stopped making its copy when the turn
// was stopped, and when its runner stopped. Copy is retired (0.7.7): such a
// turn, in a Copy workspace an earlier release recorded before its first turn
// ran, makes no copy at all. The runner holds a copy after its first file
// (AGENTBUS_TEST_HOLD_COPY), so one begun would hold the turn working; it
// ends failed with the words at once, and the runner's copies hold nothing.
func TestXProcStopWhileTheCopyIsMade(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	for i := range 50 {
		if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("f%02d.txt", i)), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: t.TempDir()}
	loginFake(t)
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"},
		append(ownEnv(t).Environ(), usedHome(t, x.serverHome)), reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","session_id":"copy-stop","result":"done"}`,
		"AGENTBUS_TEST_HOLD_COPY=1")
	rn := x.startCopyRunner(t, "far", folder)
	f := x.folders()[0]
	root, path := x.folderOn(f.Machine, f.Ref)
	left := &leftByEarlier{copies: []leftCopy{{ref: f.Ref, machine: f.Machine, folder: path, runnerRoot: root, recordOnly: true}}}
	x.leaveAsEarlier(left)
	code, raw := x.post("/api/v0/sessions", map[string]any{"workspace": left.copies[0].ws})
	var sc struct{ Session string }
	if code != 201 || json.Unmarshal(raw, &sc) != nil {
		t.Fatalf("a session in the Copy workspace: %d %s", code, raw)
	}
	code, turn := x.startTurnX(map[string]any{"session": sc.Session, "agent": "claude", "prompt": "edit"})
	if code/100 != 2 {
		t.Fatalf("turn: %d %+v", code, turn)
	}
	x.waitTurnEnd(turn.Turn, "failed")
	if _, why := x.turnOf(turn.Turn); !strings.Contains(why, queue.CopyRetired) {
		t.Fatalf("the first turn: %q, want %q", why, queue.CopyRetired)
	}
	entries, _ := os.ReadDir(rn.copies())
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("a copy was begun: %s", e.Name())
		}
	}
}

// entriesIn is how many entries the folder p holds, at any depth.
func entriesIn(p string) int {
	n := 0
	_ = filepath.WalkDir(p, func(string, fs.DirEntry, error) error { n++; return nil })
	return n
}

// closeWorkspace sends Close, which answers 202 queued at once, and waits for
// its workspace.closed, then for the workspace to read closed later than
// before.
func (x *xproc) closeWorkspace(id string) {
	x.t.Helper()
	closed := func() time.Time {
		code, raw := x.get("/api/v0/workspaces/" + id)
		var w struct {
			Closed *time.Time `json:"closed"`
		}
		if code != 200 || json.Unmarshal(raw, &w) != nil {
			x.t.Fatalf("workspace: %d %s", code, raw)
		}
		if w.Closed == nil {
			return time.Time{}
		}
		return *w.Closed
	}
	before := closed()
	if e := x.act(id, "close", nil); e.Kind != event.WorkspaceClosed {
		x.t.Fatalf("close: %+v", e)
	}
	waitFor(x.t, "the workspace to read closed", func() bool { return closed().After(before) })
}

// #96 through control and a separate runner: a lock does not stop a close,
// and the turn after it runs in a whole copy. Before, the close removed every
// file of the copy but the locked one, kept the workspace open, and the next
// turn's changes listed the person's files as deleted, so Apply deleted them
// from the folder. "copy closed and locked" is review evt_11939830d9ee167b
// P1: a command in the copy made its top folder chmod 0 and uchg. Before, the
// close took the record away, could not move the copy, and every later turn
// failed on what was left.
func TestXProcCloseWithALockedFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("Finder's Locked is macOS's")
	}
	for _, lock := range []string{"person's file", "copy closed and locked"} {
		t.Run(lock, func(t *testing.T) { closeLocked(t, lock) })
	}
}

func closeLocked(t *testing.T, lock string) {
	folder := t.TempDir()
	for name, body := range map[string]string{"notes.md": "notes\n", "src/app.js": "app\n", "contract.pdf": "pdf\n"} {
		p := filepath.Join(folder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	locked := filepath.Join(folder, "contract.pdf")
	if lock == "person's file" {
		if out, err := exec.Command("chflags", "uchg", locked).CombinedOutput(); err != nil {
			t.Fatalf("chflags: %v %s", err, out)
		}
		t.Cleanup(func() { exec.Command("chflags", "nouchg", locked).Run() })
	}

	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: t.TempDir()}
	loginFake(t)
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"},
		append(ownEnv(t).Environ(), usedHome(t, x.serverHome)), reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	x.setAgentEnv("ABTEST_FAKE_WRITE=hello.txt=hello\n",
		`ABTEST_FAKE_STDOUT={"type":"result","session_id":"close-locked","result":"done"}`)
	rn := x.startCopyRunner(t, "far", folder)
	f := x.folders()[0]
	var ws struct{ Workspace string }
	ws.Workspace = x.copyWorkspaceOf(f.Ref, f.Machine) // a copy made before Copy was retired
	var code int
	var raw []byte
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
	var session struct {
		Session string `json:"session"`
	}
	if code != 201 || json.Unmarshal(raw, &session) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}
	run := func() {
		t.Helper()
		code, turn := x.startTurnX(map[string]any{"session": session.Session, "agent": "claude", "prompt": "edit"})
		if code/100 != 2 {
			t.Fatalf("turn: %d %+v", code, turn)
		}
		waitFor(t, "the turn to finish", func() bool { return x.turnState(turn.Turn) == "completed" })
	}
	base := "/api/v0/workspaces/" + ws.Workspace
	run()
	if e := x.act(ws.Workspace, "apply", map[string]any{}); e.Applied == nil || e.Applied.Result != "applied" {
		t.Fatalf("apply: %+v", e)
	}
	if lock == "copy closed and locked" {
		// As a command in the copy can: its top folder and a file in it
		// closed to everyone and locked.
		root := filepath.Join(rn.copies(), ws.Workspace)
		t.Cleanup(func() {
			filepath.WalkDir(rn.copies(), func(p string, d fs.DirEntry, err error) error {
				exec.Command("chflags", "nouchg", p).Run()
				os.Chmod(p, 0o700)
				return nil
			})
		})
		// The mode first: a locked file's mode cannot change.
		for _, p := range []string{filepath.Join(root, "hello.txt"), root} {
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("chflags", "uchg", p).CombinedOutput(); err != nil {
				t.Fatalf("chflags: %v %s", err, out)
			}
		}
	}
	x.closeWorkspace(ws.Workspace)
	run()
	code, raw = x.get(base + "/changes?fresh=true")
	if code != 200 {
		t.Fatalf("changes: %d %s", code, raw)
	}
	for _, name := range []string{"notes.md", "app.js", "contract.pdf"} {
		if strings.Contains(string(raw), name) {
			t.Fatalf("the turn after the close changed %s: %s", name, raw)
		}
	}
	if e := x.act(ws.Workspace, "apply", map[string]any{}); e.Applied == nil || e.Applied.Result != "applied" {
		t.Fatalf("apply after the close: %+v", e)
	}
	for name, want := range map[string]string{"notes.md": "notes\n", "src/app.js": "app\n", "contract.pdf": "pdf\n", "hello.txt": "hello\n"} {
		if got, err := os.ReadFile(filepath.Join(folder, filepath.FromSlash(name))); err != nil || string(got) != want {
			t.Fatalf("the folder's %s: %q %v", name, got, err)
		}
	}
	// The fresh copy goes as the first did.
	x.closeWorkspace(ws.Workspace)
}
