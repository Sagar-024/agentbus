//go:build integration

package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/connector"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// tracked is an updateWorld with control's queue and record behind it: each job
// is asked of the queue, done by this runner's own code on the real copy and
// folder, and ended through the record as control's finisher ends it.
type tracked struct {
	*updateWorld
	t     *testing.T
	q     *queue.Queue
	st    *store.Store
	rn    queue.Runner
	clock time.Time
	first queue.Job
	wrote []string // every file each apply wrote
}

const recordedWS = "ws_1"

func newTracked(t *testing.T, first func(folder string)) *tracked {
	t.Helper()
	w := &tracked{updateWorld: newUpdateWorldWith(t, first), t: t, clock: time.Now()}
	var err error
	if w.q, err = openQueue(filepath.Join(t.TempDir(), "jobs.db"), func() time.Time { return w.clock }, "own_0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if w.st, err = store.Open(filepath.Join(t.TempDir(), "events.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.q.Close(); w.st.Close() })
	w.q.ReadAppliedWith(w.st.Applied)
	w.rn, err = w.q.RegisterRunner(queue.DefaultTeam, "r", nil, "hash",
		&queue.Capabilities{Machine: w.reg.Machine(), Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}, InPlace: true}})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	w.record(event.Event{ID: "evt_ws", Kind: event.WorkspaceCreated, Workspace: recordedWS, FolderRef: w.spec.FolderRef, Sandbox: &yes})
	w.spec.Workspace, w.spec.Prompt = recordedWS, "x"
	return w
}

func (w *tracked) record(e event.Event) {
	w.t.Helper()
	if _, err := w.st.AppendOnce(e); err != nil {
		w.t.Fatal(err)
	}
}

// taken is the next job, started, on a runner that puts blobs in sink.
func (w *tracked) taken(lane queue.Lane, sink blobs.Sink) (*attempt, *Runner) {
	w.t.Helper()
	w.clock = w.clock.Add(time.Second)
	j, a, ok, _, err := w.q.Take(w.rn.ID, time.Minute, lane)
	if err != nil || !ok {
		w.t.Fatalf("take: %v %v", ok, err)
	}
	if _, _, err := w.q.Start(w.rn.ID, a.ID, a.Number, time.Minute); err != nil {
		w.t.Fatal(err)
	}
	r := w.runner(w.t, http.NotFoundHandler(), sink)
	r.cfg.FolderSide = connector.Jobs{Connector: &connector.Connector{Folders: w.reg, Store: w.store, State: w.finishes}}
	at := w.attempt(r)
	at.job, at.a, at.session = j, a, j.Session
	return at, r
}

func (w *tracked) end(at *attempt, f queue.Finish) {
	w.t.Helper()
	w.clock = w.clock.Add(time.Second)
	if _, err := jobs.EndAs(w.st, w.q, w.rn.ID, at.a.ID, at.a.Number, at.job, f); err != nil {
		w.t.Fatal(err)
	}
}

// lose lets the lease of every running attempt run out.
func (w *tracked) lose() {
	w.t.Helper()
	w.clock = w.clock.Add(2 * time.Minute)
	if _, err := w.q.Sweep(); err != nil {
		w.t.Fatal(err)
	}
	if _, err := jobs.CloseLostApplies(w.q, w.st); err != nil {
		w.t.Fatal(err)
	}
}

// begin starts a turn in the copy, as the runner does before its agent runs.
func (w *tracked) begin() *attempt {
	w.t.Helper()
	sp := w.spec
	if w.first.Session != "" {
		sp = queue.Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Session: ids.SessionID(w.first.Session), Workspace: recordedWS, Isolate: true, Prompt: "y",
			FolderRef: w.spec.FolderRef, Machine: w.spec.Machine}
	}
	j, _, err := w.q.Create(queue.DefaultTeam, queue.KindTurn, "", sp, queue.Links{})
	if err != nil {
		w.t.Fatal(err)
	}
	if w.first.Session == "" {
		w.first = j
	}
	at, r := w.taken(queue.LaneInteractive, w.store)
	w.record(event.Event{ID: "evt_ts_" + j.Turn, Kind: event.TurnStarted, Session: j.Session, Turn: j.Turn, Workspace: recordedWS})
	if why := r.checkpointStart(at); why != nil {
		w.t.Fatalf("the turn did not start: %+v", why)
	}
	return at
}

// turn is a whole turn that writes files.
func (w *tracked) turn(files map[string]string) queue.Job {
	w.t.Helper()
	at := w.begin()
	for name, content := range files {
		write(w.t, filepath.Join(w.space.Dir, name), content)
	}
	b, _ := isolation.Get(w.space.Backend)
	end, err := b.Checkpoint(w.space, at.job.Turn)
	if err != nil {
		w.t.Fatal(err)
	}
	ctx := context.Background()
	res := queue.Result{Checkpoint: end.Name}
	if res.Changeset, err = at.r.publish(ctx, w.space, end.Name); err != nil {
		w.t.Fatal(err)
	}
	if res.Updates, err = at.publishUpdates(ctx, at.start, end.Name); err != nil {
		w.t.Fatal(err)
	}
	c, err := at.ownChanges(b, end.Name)
	if err != nil {
		w.t.Fatal(err)
	}
	res.Changes = &c
	w.end(at, queue.Finish{Status: queue.Finished, Session: at.job.Session, Result: mustJSON(res),
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: recordedWS}})
	return at.job
}

// How an update ends.
const (
	told        = "an update that publishes"
	unpublished = "an update that fails to publish"
	lost        = "an update that is lost"
	turnLost    = "a turn that took the folder in and is lost"
)

func (w *tracked) update(how string) queue.UpdateResult {
	w.t.Helper()
	if how == turnLost {
		at := w.begin()
		if err := w.q.AskUpdate(queue.DefaultTeam, at.job.Turn, nil); err != nil {
			w.t.Fatal(err)
		}
		ask, err := w.q.AttemptUpdate(w.rn.ID, at.a.ID, at.a.Number)
		if err != nil {
			w.t.Fatal(err)
		}
		at.updBase = ask.Base
		if text := at.merge(); !strings.Contains(text, "took your folder's changes") {
			w.t.Fatal(text)
		}
		w.lose()
		return queue.UpdateResult{}
	}
	w.here()
	if _, _, err := w.q.Update(queue.DefaultTeam, recordedWS, w.reg.Machine(), nil, true); err != nil {
		w.t.Fatal(err)
	}
	sink := blobs.Sink(w.store)
	if how == unpublished {
		sink = noStore{}
	}
	at, r := w.taken(queue.LaneInteractive, sink)
	f := r.updateWork(context.Background(), at)
	if how == lost {
		w.lose()
		return queue.UpdateResult{}
	}
	if (f.Status == queue.Finished) != (how == told) {
		w.t.Fatalf("%s: %s %s", how, f.Status, f.Result)
	}
	res, err := queue.ReadResult(f.Result)
	if err != nil {
		w.t.Fatal(err)
	}
	w.end(at, f)
	if res.Update == nil {
		return queue.UpdateResult{}
	}
	return *res.Update
}

// here has the runner ask for work, so its machine is not taken for one that is off.
func (w *tracked) here() {
	w.t.Helper()
	if _, _, _, _, err := w.q.Take(w.rn.ID, time.Minute, queue.LaneFolders); err != nil {
		w.t.Fatal(err)
	}
}

// apply asks for an apply up to turn ("" for all), runs it if one is made, and
// answers the files it was refused for.
func (w *tracked) apply(turn string) (made bool, refused []string, err error) {
	w.t.Helper()
	w.here()
	_, made, err = w.q.ApplyWorkspace(queue.DefaultTeam, recordedWS, turn, nil)
	if err != nil || !made {
		return false, nil, err
	}
	at, r := w.taken(queue.LaneFolders, w.store)
	f := r.folderWork(context.Background(), at)
	res, rerr := queue.ReadResult(f.Result)
	if rerr != nil || res.Apply == nil {
		w.t.Fatalf("the apply: %s %s", f.Status, f.Result)
	}
	for _, c := range res.Apply.Conflicts {
		refused = append(refused, c.Path)
	}
	w.wrote = append(w.wrote, res.Apply.Files...)
	w.end(at, f)
	return true, refused, nil
}

// discard discards the workspace, and says whether there was anything to.
func (w *tracked) discard() bool {
	w.t.Helper()
	w.here()
	j, _, err := w.q.Discard(queue.DefaultTeam, recordedWS, w.reg.Machine(), nil)
	if errors.Is(err, queue.ErrAllApplied) {
		return false
	}
	if err != nil {
		w.t.Fatal(err)
	}
	at, r := w.taken(queue.LaneInteractive, w.store)
	if at.job.ID != j.ID {
		w.t.Fatalf("took %s, want the discard", at.job.Kind)
	}
	f := r.discardWork(at)
	if f.Status != queue.Finished {
		w.t.Fatalf("discard: %s", f.Result)
	}
	w.end(at, f)
	return true
}

func (w *tracked) inFolder(name string) string {
	b, err := os.ReadFile(filepath.Join(w.folder, name))
	if err != nil {
		return ""
	}
	return string(b)
}

// Codex's sequence (2026-12-28, P1): an update merges the person's change and
// fails to publish, an older turn is applied, and the person takes the change
// back. The next update must not read the change as the session's own work. So it
// is when the update, or a turn that took the folder in, is lost.
func TestApplyWaitsForAnUpdateNotRecorded(t *testing.T) {
	for _, how := range []string{unpublished, lost, turnLost} {
		t.Run(how, func(t *testing.T) {
			w := newTracked(t, func(folder string) { write(t, filepath.Join(folder, "person.txt"), "p0\n") })
			t1 := w.turn(map[string]string{"a.txt": "session\n"})
			write(t, filepath.Join(w.folder, "person.txt"), "p1\n")
			w.update(how)
			for _, turn := range []string{t1.Turn, ""} {
				if _, _, err := w.apply(turn); !errors.Is(err, queue.ErrUpdateUnrecorded) {
					t.Errorf("an apply of %q after it: %v, want ErrUpdateUnrecorded", turn, err)
				}
			}
			if waits, err := w.q.MergeWaits(queue.DefaultTeam, recordedWS); err != nil || !waits {
				t.Errorf("a stored preview is still used: %v %v", waits, err)
			}
			write(t, filepath.Join(w.folder, "person.txt"), "p0\n")
			w.update(told)
			w.turn(map[string]string{"b.txt": "more\n"})
			if _, refused, err := w.apply(""); err != nil || len(refused) > 0 {
				t.Fatalf("the apply after the next update and turn: %v %v", refused, err)
			}
			if a, p := w.inFolder("a.txt"), w.inFolder("person.txt"); a != "session\n" || p != "p0\n" {
				t.Fatalf("the folder holds a.txt %q and person.txt %q", a, p)
			}
		})
	}
}

// With every turn applied, an apply and a preview still say that an update is not
// recorded, not that there is nothing to apply (Codex, 2026-12-28, P2).
func TestNothingToApplySaysAnUpdateIsNotRecorded(t *testing.T) {
	w := newTracked(t, func(folder string) { write(t, filepath.Join(folder, "person.txt"), "p0\n") })
	w.turn(map[string]string{"a.txt": "session\n"})
	if _, refused, err := w.apply(""); err != nil || len(refused) > 0 {
		t.Fatalf("the apply: %v %v", refused, err)
	}
	write(t, filepath.Join(w.folder, "person.txt"), "p1\n")
	w.update(unpublished)
	if _, _, err := w.apply(""); !errors.Is(err, queue.ErrUpdateUnrecorded) {
		t.Errorf("an apply: %v, want ErrUpdateUnrecorded", err)
	}
	if _, _, _, err := w.q.Preview(queue.DefaultTeam, recordedWS); !errors.Is(err, queue.ErrUpdateUnrecorded) {
		t.Errorf("a preview: %v, want ErrUpdateUnrecorded", err)
	}
}

// An update that took nothing in blocks no apply: one refused before it began, one
// that only met a conflict, and one the runner was told to stop before it ran.
func TestUpdateThatTookNothingInBlocksNoApply(t *testing.T) {
	for _, how := range []string{"refused", "conflict", "stopped"} {
		t.Run(how, func(t *testing.T) {
			w := newTracked(t, func(folder string) { write(t, filepath.Join(folder, "person.txt"), "p0\n") })
			t1 := w.turn(map[string]string{"person.txt": "session\n"})
			write(t, filepath.Join(w.folder, "person.txt"), "p1\n")
			if _, _, err := w.q.Update(queue.DefaultTeam, recordedWS, w.reg.Machine(), nil, false); err != nil {
				t.Fatal(err)
			}
			at, r := w.taken(queue.LaneInteractive, w.store)
			f := queue.Finish{Status: queue.Cancelled}
			if how == "refused" {
				moved := w.folder + ".moved"
				if err := os.Rename(w.folder, moved); err != nil {
					t.Fatal(err)
				}
				f = r.updateWork(context.Background(), at)
				if err := os.Rename(moved, w.folder); err != nil {
					t.Fatal(err)
				}
			} else if how == "conflict" {
				f = r.updateWork(context.Background(), at)
			}
			w.end(at, f)
			if made, refused, err := w.apply(t1.Turn); err != nil || !made || !slices.Equal(refused, []string{"person.txt"}) {
				t.Fatalf("the apply after %s: %v %v %v, want it made", f.Result, made, refused, err)
			}
		})
	}
}

// Codex's sequence (2026-12-28, P2): a file the copy made and left out, which the
// folder stops ignoring. No apply writes it while it is as it was, also not the
// one after an apply of the merge itself; one a turn changed is that turn's work.
func TestApplyRefusesWhatTheFolderNoLongerIgnores(t *testing.T) {
	for _, applyFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("the merge applied first %v", applyFirst), func(t *testing.T) {
			w := newTracked(t, func(folder string) {
				write(t, filepath.Join(folder, ".gitignore"), "*.log\n")
				write(t, filepath.Join(folder, ".git", "HEAD"), "ref: refs/heads/main\n")
				for _, d := range []string{"objects", "refs"} {
					if err := os.MkdirAll(filepath.Join(folder, ".git", d), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			})
			w.turn(map[string]string{"a.txt": "session\n", "cache.log": "made\n"})
			write(t, filepath.Join(w.folder, ".gitignore"), "\n")
			u := w.update(told)
			if len(u.Left) != 1 || u.Left[0].Path != "cache.log" || !slices.Equal(u.Unresolved, []string{"cache.log"}) {
				t.Errorf("the update tells %+v, want cache.log left", u)
			}
			if applyFirst {
				if made, refused, err := w.apply(""); err != nil || !made || len(refused) > 0 {
					t.Fatalf("the apply of the merge: %v %v %v", made, refused, err)
				}
			}
			w.turn(map[string]string{"b.txt": "more\n"})
			if made, refused, err := w.apply(""); err != nil || !made || !slices.Equal(refused, []string{"cache.log"}) {
				t.Errorf("the apply after the next turn: %v %v %v, want cache.log refused", made, refused, err)
			}
			if got := w.inFolder("cache.log"); got != "" {
				t.Fatalf("the person's folder holds cache.log: %q", got)
			}
			w.turn(map[string]string{"cache.log": "looked at\n"})
			if made, refused, err := w.apply(""); err != nil || !made || len(refused) > 0 || w.inFolder("cache.log") != "looked at\n" {
				t.Errorf("once a turn changed it: %v %v %v, the folder holds %q", made, refused, err, w.inFolder("cache.log"))
			}
		})
	}
}

// Every order of an update (each way it can end), an apply of an older turn, a turn
// and a discard, the last two or either left out, then a second update, a turn and an apply of all, against a plain
// model.
// The person changes a file the session never touched before the first update reads
// it, and takes that back after. At every step the file holds what they last wrote,
// and an apply waits exactly while a merge is in the copy and not in the record. At
// the end the folder holds the session's work that was not discarded, written once.
//
// Only an update reads the person's file, so where else their two steps stand makes
// no other order. Nor does a step after the second update: that one leaves nothing
// unrecorded, as the first does when it publishes. The orders with no turn or no
// discard count too: either one brings the record up to date, and hides what an
// apply before it did. Each of those with the apply after the update runs with every
// end of the update; the others, where no apply can meet a merge the record lacks
// that nothing heals, take one end each, in turn, to keep the test to a minute.
func TestUpdatesAndAppliesInEveryOrder(t *testing.T) {
	var orders [][]string
	var place func(order, rest []string)
	place = func(order, rest []string) {
		if slices.Contains(order, "update") && slices.Contains(order, "apply") {
			orders = append(orders, order)
		}
		for i, s := range rest {
			next := append(order[:len(order):len(order)], s)
			if s == "update" {
				next = append(next, "undo")
			}
			place(next, slices.Delete(slices.Clone(rest), i, i+1))
		}
	}
	place([]string{"change"}, []string{"update", "apply", "turn", "discard"})
	if len(orders) != 38 {
		t.Fatalf("%d orders, want 38", len(orders))
	}
	for i, order := range orders {
		for j, how := range []string{told, unpublished, lost} {
			if i%3 != j && (len(order) == 6 || slices.Index(order, "apply") < slices.Index(order, "update")) {
				continue
			}
			t.Run(how+", "+strings.Join(order, " "), func(t *testing.T) {
				t.Parallel()
				w := newTracked(t, func(folder string) {
					write(t, filepath.Join(folder, "person.txt"), "p0\n")
					write(t, filepath.Join(folder, "b.txt"), "b\n")
				})
				person := "p0\n"
				unrecorded := false         // a merge the record lacks
				open := map[string]string{} // the session's work not applied
				want := map[string]string{} // and applied
				t1 := w.turn(map[string]string{"a.txt": "session\n"})
				open["a.txt"] = "session\n"
				apply := func(turn string) {
					made, refused, err := w.apply(turn)
					none := errors.Is(err, queue.ErrNotApplicable) || errors.Is(err, queue.ErrAllApplied) || errors.Is(err, queue.ErrUnrecorded)
					switch {
					case len(refused) > 0 || err != nil && !none && !errors.Is(err, queue.ErrUpdateUnrecorded):
						t.Fatalf("apply: refused %v, %v", refused, err)
					case made && unrecorded, errors.Is(err, queue.ErrUpdateUnrecorded) && !unrecorded:
						t.Fatalf("apply: made %v, %v; a merge unrecorded: %v", made, err, unrecorded)
					}
					for name, content := range open {
						if made && w.inFolder(name) == content {
							want[name] = content
							delete(open, name)
						}
					}
				}
				for _, s := range append(slices.Clone(order), "second update", "last turn", "apply all") {
					switch s {
					case "change", "undo":
						person = map[string]string{"change": "p1\n", "undo": "p0\n"}[s]
						write(t, filepath.Join(w.folder, "person.txt"), person)
					case "update":
						w.update(how)
						unrecorded = how != told
					case "second update":
						w.update(told)
						unrecorded = false
					case "turn":
						w.turn(map[string]string{"b.txt": "session too\n"})
						open["b.txt"], unrecorded = "session too\n", false
					case "last turn":
						w.turn(map[string]string{"c.txt": "last\n"})
						open["c.txt"] = "last\n"
					case "discard":
						if w.discard() {
							clear(open)
							unrecorded = false
						}
					case "apply":
						apply(t1.Turn)
					case "apply all":
						apply("")
						if len(open) > 0 {
							t.Errorf("the session's work was not applied: %v", open)
						}
					}
					if got := w.inFolder("person.txt"); got != person {
						t.Fatalf("after %s the person's file holds %q, want %q", s, got, person)
					}
				}
				for name, was := range map[string]string{"a.txt": "line1\nline2\nline3\n", "b.txt": "b\n", "c.txt": ""} {
					n := 0
					for _, f := range w.wrote {
						if f == name {
							n++
						}
					}
					if c, ok := want[name]; ok && (w.inFolder(name) != c || n != 1) || !ok && (w.inFolder(name) != was || n != 0) {
						t.Errorf("%s holds %q, written %d times; applied: %v", name, w.inFolder(name), n, ok)
					}
				}
				if slices.Contains(w.wrote, "person.txt") {
					t.Error("an apply wrote the person's file")
				}
			})
		}
	}
}
