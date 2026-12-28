//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// A boxed scratch, with control and a runner each a process of its own: a
// key's scratch own whose agent runs in the box gets a wall started in the
// wall's own folder, with the scratch named for its starter, and its agent's
// write lands in the scratch. A scratch with no scratch own is walled as
// today, started in the scratch. Once its agent is changed to box: none, the
// boxed scratch's next turn ends failed, saying scratch: own on the record,
// and the agent never runs.
func TestXProcABoxedScratch(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "walls.jsonl")
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_MARK=made.txt", "ABTEST_FAKE_WALL_LOG="+log)
	x.addRunner("one")
	agent := boxAgent(t, x, "Builder", "")
	first := func(body map[string]any) (turnStart, wallLine) {
		t.Helper()
		before := len(wallLines(t, log))
		code, raw := x.post("/api/v0/turns", body)
		var st turnStart
		if code != 202 || json.Unmarshal(raw, &st) != nil || st.Turn == "" {
			t.Fatalf("POST /api/v0/turns %v: %d %s", body, code, raw)
		}
		if state, why := waitEndedState(t, x, st.Turn); state != queue.TurnCompleted {
			t.Fatalf("%v: %s %q", body, state, why)
		}
		walls := wallLines(t, log)
		if len(walls) != before+1 {
			t.Fatalf("%v: %d walls, want one more than %d", body, len(walls), before)
		}
		return st, walls[len(walls)-1]
	}

	own, w := first(map[string]any{"agent": agent, "prompt": "build", "scratch": "own"})
	// The runner works by its folder's real path (realRunnerFolder): on a
	// Mac the test's temp folder is under a link.
	spelled, there := scratchOn(x, "one", own.Session)
	if !there {
		t.Fatalf("no scratch of %s on the runner", own.Session)
	}
	dir, _ := filepath.EvalSymlinks(spelled)
	if w.In != dir {
		t.Errorf("the boxed scratch's starter was told %q, want %s", w.In, dir)
	}
	if wd, _ := filepath.EvalSymlinks(w.Dir); wd == dir || strings.HasPrefix(wd, dir+string(filepath.Separator)) {
		t.Errorf("the boxed scratch's wall started in %s, in the scratch, not in its own folder", w.Dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "made.txt")); err != nil {
		t.Errorf("the agent's write is not in the scratch: %v", err)
	}

	plain, w := first(map[string]any{"agent": agent, "prompt": "plain"})
	pspelled, _ := scratchOn(x, "one", plain.Session)
	pdir, _ := filepath.EvalSymlinks(pspelled)
	if wd, _ := filepath.EvalSymlinks(w.Dir); w.In != "" || wd != pdir {
		t.Errorf("a scratch with no scratch own: wall in %s told %q, want started in %s as today", w.Dir, w.In, pdir)
	}

	if code, raw := x.do("PUT", "/api/v0/agents/"+agent, map[string]any{"name": "Builder", "mode": "direct", "harness": "claude", "access": "subscription", "box": "none"}); code != 200 {
		t.Fatalf("change the agent to box: none: %d %s", code, raw)
	}
	_ = os.Remove(filepath.Join(dir, "made.txt"))
	turn := startAs(t, x, x.tok, own.Session, agent, "again").Turn
	if state, _ := waitEndedState(t, x, turn); state != queue.TurnFailed {
		t.Fatalf("an agent of box: none in the boxed scratch: %s, want failed", state)
	}
	waitFor(t, "the refusal on the record", func() bool {
		return slices.ContainsFunc(x.onControl(event.TurnEnded), func(e event.Event) bool {
			return e.Turn == turn && strings.Contains(e.Error, "scratch: own")
		})
	})
	if _, err := os.Stat(filepath.Join(dir, "made.txt")); err == nil {
		t.Error("the agent of box: none ran in the boxed scratch")
	}
}
