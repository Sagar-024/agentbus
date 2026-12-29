//go:build integration

package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"time"
)

// A workspace made from another workspace's copy, through control and a
// separate runner, made a new copy from the source's checkpoint. Copy is
// retired (0.7.7): the source, a copy an earlier release left, takes its turn
// and records its checkpoint as before, the fork from that checkpoint is
// refused with the words and nothing is made, and the source keeps its copy
// as it was.
func TestXProcWorkspaceFromACopy(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	for rel, c := range map[string]string{"a.txt": "base\n", ".gitignore": "cache/\n"} {
		if err := os.WriteFile(filepath.Join(folder, rel), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: t.TempDir()}
	loginFake(t)
	env := append(ownEnv(t).Environ(), usedHome(t, x.serverHome))
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"}, env, reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	report := filepath.Join(t.TempDir(), "files.jsonl")
	x.setAgentEnv("ABTEST_FAKE_WRITE=made.txt=agent\n", "ABTEST_FAKE_FILES="+report,
		`ABTEST_FAKE_STDOUT={"type":"result","session_id":"fork-test","result":"done"}`)
	runnerHome := t.TempDir()
	signInRunner(t, x.base, x.tok, runnerHome, "far")
	fakeDir := fakeAgentDir(t)
	runnerEnv := append(ownEnv(t).Environ(), runnerFolderEnv(runnerHome),
		"PATH="+fakeDir+string(os.PathListSeparator)+ownEnv(t).Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+t.TempDir(),
		// The copy backend on every machine: the test edits the source's copy
		// from outside the runner, which an overlay's mount (Linux) would not
		// show, and it checks a fork holds the checkpoint, not the files as
		// they are. A runner outside a user namespace mounts no overlay, so
		// AgentBus picks copy there.
		"AGENTBUS_USERNS=off")
	runnerEnv = append(runnerEnv, x.agentEnv...)
	x.spawn(t, "runner:far", []string{"runner", "-server", x.base, "-name", "far", "-folder", folder, "-replay=false"}, runnerEnv, reRunnerReady)
	x.waitFolders(1)
	f := x.folders()[0]
	// Its turns are Copy turns, which go to a runner once it has reported
	// its wall: each wait below is for a turn, not for the runner's start.
	waitWallReport(t, x, "far")

	type workspace struct {
		Workspace string     `json:"workspace"`
		FolderRef string     `json:"folder_ref"`
		Closed    *time.Time `json:"closed"`
		From      *struct {
			Workspace  string `json:"workspace"`
			Checkpoint string `json:"checkpoint"`
		} `json:"from"`
	}
	readWS := func(id string) workspace {
		t.Helper()
		code, raw := x.get("/api/v0/workspaces/" + id)
		var w workspace
		if code != 200 || json.Unmarshal(raw, &w) != nil {
			t.Fatalf("workspace %s: %d %s", id, code, raw)
		}
		return w
	}
	turnIn := func(ws string) string {
		t.Helper()
		code, raw := x.post("/api/v0/sessions", map[string]any{"workspace": ws})
		var s struct {
			Session string `json:"session"`
		}
		if code != 201 || json.Unmarshal(raw, &s) != nil {
			t.Fatalf("session: %d %s", code, raw)
		}
		code, turn := x.startTurnX(map[string]any{"session": s.Session, "agent": "claude", "prompt": "edit"})
		if code/100 != 2 {
			t.Fatalf("turn: %d %+v", code, turn)
		}
		waitFor(t, "the turn to finish", func() bool {
			code, raw := x.get("/api/v0/turns/" + turn.Turn)
			var st struct {
				Turn struct {
					State string `json:"state"`
				} `json:"turn"`
			}
			if code != 200 || json.Unmarshal(raw, &st) != nil {
				return false
			}
			if st.Turn.State == "failed" {
				t.Fatalf("turn failed: %s", raw)
			}
			return st.Turn.State == "completed"
		})
		return turn.Turn
	}
	type seen struct {
		Cwd   string            `json:"cwd"`
		Files map[string]string `json:"files"`
	}
	reports := func() []seen {
		t.Helper()
		fh, err := os.Open(report)
		if err != nil {
			t.Fatal(err)
		}
		defer fh.Close()
		var out []seen
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			var s seen
			if json.Unmarshal(sc.Bytes(), &s) == nil {
				out = append(out, s)
			}
		}
		return out
	}

	var src workspace
	src.Workspace = x.copyWorkspaceOf(f.Ref, f.Machine) // a copy made before Copy was retired
	t1 := turnIn(src.Workspace)
	srcCopy := reports()[0].Cwd
	// The source's own work goes on after its checkpoint t1: a tracked file
	// changes, and a build fills an ignored folder.
	for rel, c := range map[string]string{"a.txt": "late\n", "cache/obj": "o"} {
		p := filepath.Join(srcCopy, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	code, raw := x.post("/api/v0/workspaces", map[string]any{"from": map[string]any{"workspace": src.Workspace, "checkpoint": t1}})
	if code != http.StatusGone || !strings.Contains(string(raw), queue.CopyWorkspaceRetired) {
		t.Fatalf("fork: %d %s, want 410 with the words", code, raw)
	}
	if len(reports()) != 1 {
		t.Fatalf("a turn ran after the refused fork: %d reports", len(reports()))
	}
	if readWS(src.Workspace).Closed != nil {
		t.Fatal("the source was put away")
	}
	if b, err := os.ReadFile(filepath.Join(srcCopy, "a.txt")); err != nil || !strings.HasPrefix(string(b), "late") {
		t.Fatalf("the source's copy changed: %q %v", b, err)
	}
}
