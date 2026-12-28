package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// An ask from a turn that names no place opens a new, empty scratch of its own
// on the asking turn's machine: from a turn in a folder and from one in a
// scratch, by one call and by ask_agent's session, for a copy agent too. Named,
// scratch asker shares the asker's scratch. From a copy it opens in that copy,
// as before. (A command still runs where its caller works:
// TestACommandRunsWhereItsCallerWorks.) The result of the work reaches the
// asker.
func TestAnAskWithNoPlaceHasAScratchOfItsOwn(t *testing.T) {
	t.Parallel()
	x := newAutoEnv(t)
	saveAgent(t, x.env, "POST", "/api/v0/agents", `{"name":"Plain","harness":"claude","access":"subscription","mode":"direct"}`)
	ref, m := x.folderRef(t, namedDir(t, "home"))
	held, _ := x.folderRef(t, namedDir(t, "held"))
	// The asking turns, each at work on the folder's machine, as a turn that
	// asks is.
	atWorkOn := func(body string) Started {
		t.Helper()
		code, st, raw := postTurnBody(t, x.env, body)
		if code != http.StatusAccepted {
			t.Fatalf("%d %s", code, raw)
		}
		x.finish(t, turnJob(t, x.env, st.Turn), "", atWork)
		return st
	}
	direct := atWorkOn(fmt.Sprintf(`{"session":%q,"agent":"Plain","prompt":"hi"}`, x.makeSession(t, x.makeWorkspace(t, ref, m, false))))
	scratch := atWorkOn(`{"agent":"Plain","prompt":"hi"}`)
	copyWS := x.makeWorkspace(t, held, m, true)
	inCopy := atWorkOn(fmt.Sprintf(`{"session":%q,"agent":"Writer","prompt":"hi"}`, x.makeSession(t, copyWS)))

	ask := func(asker Started, body string) (Started, queue.Spec) {
		t.Helper()
		code, raw := with(t, x.env, "tok_"+asker.Turn, "POST", "/api/v0/turns", body)
		st := startedOf(t, code, raw)
		return st, turnJob(t, x.env, st.Turn).Spec
	}
	ownScratch := func(name string, asker Started, st Started, sp queue.Spec) {
		t.Helper()
		if st.Session == asker.Session || string(sp.Scratch) != st.Session || string(sp.Workspace) != st.Session || sp.FolderRef != "" || sp.Machine != m {
			t.Errorf("%s: %+v, want a scratch of %s's own on %s", name, sp, st.Session, m)
		}
		for _, ev := range kindEvents(t, x.env, event.SessionCreated) {
			if ev.Session == st.Session && (!ev.ScratchOwn || ev.Machine != m) {
				t.Errorf("%s: its session.created is %+v, want scratch own on %s", name, ev, m)
			}
		}
	}

	asked, sp := ask(direct, `{"agent":"Plain","prompt":"a"}`)
	ownScratch("from a folder", direct, asked, sp)
	st, sp := ask(direct, `{"agent":"Writer","prompt":"a"}`)
	ownScratch("a copy agent from a folder", direct, st, sp)
	if sp.AgentMode != queue.ModeCopy {
		t.Errorf("a copy agent from a folder runs as %q", sp.AgentMode)
	}
	code, raw := with(t, x.env, "tok_"+direct.Turn, "POST", "/api/v0/sessions", `{"agent":"Plain"}`)
	var made CreateSessionResponse
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &made) != nil || made.Workspace != "" || made.Session == direct.Session {
		t.Fatalf("ask_agent's session from a folder: %d %s", code, raw)
	}
	st, sp = ask(direct, fmt.Sprintf(`{"session":%q,"agent":"Plain","prompt":"a"}`, made.Session))
	ownScratch("ask_agent's session from a folder", Started{Session: direct.Session}, Started{Session: made.Session}, sp)

	st, sp = ask(scratch, `{"agent":"Plain","prompt":"a"}`)
	ownScratch("from a scratch", scratch, st, sp)
	if _, sp = ask(scratch, `{"agent":"Plain","prompt":"a","scratch":"asker"}`); string(sp.Scratch) != scratch.Session {
		t.Errorf("scratch asker: %+v, want the asker's scratch %s", sp, scratch.Session)
	}
	if _, sp = ask(inCopy, `{"agent":"Plain","prompt":"a"}`); string(sp.Workspace) != copyWS || !sp.Isolate || sp.Scratch != "" {
		t.Errorf("from a copy: %+v, want the copy %s", sp, copyWS)
	}

	// The asked work's result comes back to the asker's session.
	x.finish(t, turnJob(t, x.env, direct.Turn), "asked", "")
	x.finish(t, turnJob(t, x.env, asked.Turn), "the answer", "")
	x.loop(t)
	for _, j := range x.jobs(t) {
		if of := j.Links.ResultOf; of != nil && of.Turn == asked.Turn {
			if j.Session != direct.Session {
				t.Errorf("the result went to %s, want the asker's %s", j.Session, direct.Session)
			}
			return
		}
	}
	t.Errorf("no result of %s reached the asker", asked.Turn)
}
