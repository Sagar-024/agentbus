package run

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/store"
)

// refusedEvent is a wall.refused as the record's JSON holds it.
type refusedEvent struct {
	ID       string   `json:"id"`
	Tool     string   `json:"tool_id"`
	Name     string   `json:"tool_name"`
	Commands []string `json:"commands"`
	Text     string   `json:"text"`
	Refused  struct {
		Path        string `json:"path"`
		Operation   string `json:"operation"`
		Process     string `json:"process"`
		Unconfirmed bool   `json:"unconfirmed"`
		More        int    `json:"more"`
	} `json:"refused"`
}

// callsRecord is a walled turn t_1 of session s_1 in a record of its own,
// still running, and the engine that ends it. report is its wall's.
type callsRecord struct {
	t      *testing.T
	st     *store.Store
	e      *Engine
	report []WallRefusal
	n      int
}

func newCallsRecord(t *testing.T) *callsRecord {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &callsRecord{t: t, st: st}
	r.start()
	r.add(event.Event{Kind: event.TurnStarted, Text: "hi", Wall: &event.Wall{Level: WallCopy}})
	r.add(event.Event{Kind: event.RunStarted, Hold: "h_1"})
	return r
}

// start is a runner's engine started on the record.
func (r *callsRecord) start() {
	r.t.Helper()
	e, err := New(Config{Store: r.st, WallRefused: func(string) ([]WallRefusal, bool) { return r.report, false }})
	if err != nil {
		r.t.Fatal(err)
	}
	r.e = e
}

func (r *callsRecord) add(ev event.Event) {
	r.t.Helper()
	r.n++
	ev.ID, ev.Time, ev.Session, ev.Turn = fmt.Sprintf("e_%d", r.n), time.Unix(int64(r.n), 0), "s_1", "t_1"
	if _, _, err := r.st.Append(ev); err != nil {
		r.t.Fatal(err)
	}
}

// call stores a tool call of vendor's format and its result; failed is nil
// where the format has no error flag.
func (r *callsRecord) call(vendor, id, tool, input, out string, failed *bool) {
	r.t.Helper()
	r.add(event.Event{Kind: event.ToolRequested, Vendor: vendor, ToolID: id, ToolName: tool, ToolInput: json.RawMessage(input)})
	r.result(vendor, id, out, failed)
}

func (r *callsRecord) result(vendor, id, out string, failed *bool) {
	r.t.Helper()
	r.add(event.Event{Kind: event.ToolCompleted, Vendor: vendor, ToolID: id, ToolOutput: out, ToolError: failed})
}

// end records what the turn was refused, as its end does.
func (r *callsRecord) end() {
	r.e.recordRefused(turn{session: "s_1", id: "t_1"}, "/wall", time.Unix(99, 0), nil)
}

func (r *callsRecord) refused() []refusedEvent {
	r.t.Helper()
	recs, err := r.st.After(0, store.Filter{Turn: "t_1"}, 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []refusedEvent
	for _, rec := range recs {
		if rec.Kind != event.WallRefused {
			continue
		}
		var ev refusedEvent
		if err := json.Unmarshal(rec.Data, &ev); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func (r *callsRecord) ids() (out []string) {
	for _, ev := range r.refused() {
		out = append(out, ev.Tool)
	}
	return out
}

func is(b bool) *bool { return &b }

const linuxRefusal = "touch: cannot touch '/home/me/a': Read-only file system"

// Two refused calls of a turn are both recorded, with each one's id, tool and
// command, for each format own replay reads and for agy's. With no report of
// the wall, as on Linux, the record says that only the words were seen, and
// names no path.
func TestEveryRefusedCallIsRecorded(t *testing.T) {
	for _, c := range []struct {
		vendor, tool, input string
		failed              *bool
	}{
		{"anthropic", "Bash", `{"command":%q}`, is(true)},
		{"openai", "exec_command", `{"cmd":%q}`, nil},
		{"openai", "bash", `{"command":%q}`, nil},
		{"gemini", "run_command", `{"CommandLine":%q}`, nil},
	} {
		t.Run(c.vendor+"/"+c.tool, func(t *testing.T) {
			r := newCallsRecord(t)
			r.call(c.vendor, "k1", c.tool, fmt.Sprintf(c.input, "touch /home/me/a"), linuxRefusal, c.failed)
			r.call(c.vendor, "k2", c.tool, fmt.Sprintf(c.input, "ls"), "a.go", nil)
			r.call(c.vendor, "k3", c.tool, fmt.Sprintf(c.input, "ps"), "zsh: operation not permitted: ps", c.failed)
			r.end()
			got := r.refused()
			if len(got) != 2 {
				t.Fatalf("recorded %+v, want the 2 refused calls", got)
			}
			for i, want := range []struct{ id, cmd string }{{"k1", "touch /home/me/a"}, {"k3", "ps"}} {
				g := got[i]
				if g.Tool != want.id || g.Name != c.tool || !reflect.DeepEqual(g.Commands, []string{want.cmd}) ||
					!g.Refused.Unconfirmed || g.Refused.Path != "" || !strings.Contains(g.Text, "AgentBus saw only the words") {
					t.Errorf("refused call %d: %+v, want %+v, unconfirmed", i, g, want)
				}
			}
		})
	}
}

// On macOS a write the wall's report holds is tied to the call whose result
// names its path beside the words, and to the first such call only: a later
// one may have only printed them. A path that is part of a longer one, or on
// another line, ties nothing. Every refused call is recorded past the report's
// 20.
func TestRefusedWriteNamesItsCall(t *testing.T) {
	r := newCallsRecord(t)
	r.call("anthropic", "k1", "Bash", `{"command":"echo x > /tmp/gate"}`, "sh: /tmp/gate: Operation not permitted", is(true))
	r.call("anthropic", "k2", "Bash", `{"command":"cat log"}`, "sh: /tmp/gate: Operation not permitted", is(false))
	r.call("anthropic", "k3", "Bash", `{"command":"x"}`, "/Users/me/f0\nsh: /Users/me/f1.txt: Operation not permitted", is(true))
	for i := range RefusalsKept + 2 {
		r.report = append(r.report, WallRefusal{Path: fmt.Sprintf("/Users/me/f%d", i), Operation: "file-write-data", Process: "node"})
	}
	r.report = append(r.report, WallRefusal{Path: "/private/tmp/gate", Operation: "file-write-create", Process: "sh"})
	r.end()
	by := map[string]refusedEvent{}
	none := 0
	for _, ev := range r.refused() {
		if ev.Tool == "" {
			none++
			continue
		}
		if _, twice := by[ev.Tool]; twice {
			t.Errorf("call %s is recorded twice", ev.Tool)
		}
		by[ev.Tool] = ev
	}
	if k := by["k1"]; k.Refused.Path != "/private/tmp/gate" || k.Refused.Operation != "file-write-create" || k.Refused.Process != "sh" || k.Refused.Unconfirmed {
		t.Errorf("the call whose result names the refused write: %+v", k)
	}
	for _, id := range []string{"k2", "k3"} {
		if k := by[id]; !k.Refused.Unconfirmed || k.Refused.Path != "" {
			t.Errorf("call %s, tied to no write of the report: %+v", id, k)
		}
	}
	if none != RefusalsKept {
		t.Errorf("%d writes name no call, want the first %d", none, RefusalsKept)
	}
}

// A call is recorded once: when the vendor's requests repeat its result, when
// the turn's end is read again, and when the runner stopped before the turn's
// end was stored and starts again, twice.
func TestRefusedCallIsRecordedOnce(t *testing.T) {
	r := newCallsRecord(t)
	r.call("anthropic", "k1", "Bash", `{"command":"touch /home/me/a"}`, linuxRefusal, is(true))
	r.result("anthropic", "k1", linuxRefusal, is(true))
	r.end()
	r.end()
	if got := r.ids(); !reflect.DeepEqual(got, []string{"k1"}) {
		t.Fatalf("recorded %v, want k1 once", got)
	}
	r.call("anthropic", "k2", "Bash", `{"command":"ps"}`, "zsh: operation not permitted: ps", is(true))
	r.start()
	r.start()
	if got := r.ids(); !reflect.DeepEqual(got, []string{"k1", "k2"}) {
		t.Fatalf("after the runner started again: %v, want k1 and k2, each once", got)
	}
}

// The words in a file the agent only read are no refusal when the harness
// says the tool worked and it ran no command. Where nothing says so (a format
// with no error flag, or a command that prints the file), the call is
// recorded as unconfirmed: it looks the same as touch x; echo done.
func TestRefusalWordsInAFileRead(t *testing.T) {
	const file = "the docs say: Operation not permitted"
	r := newCallsRecord(t)
	r.call("anthropic", "read", "Read", `{"file_path":"/a.md"}`, file, is(false))
	r.call("anthropic", "write", "Write", `{"file_path":"/x"}`, "EPERM: operation not permitted, open '/x'", is(true))
	r.call("anthropic", "cat", "Bash", `{"command":"cat /a.md"}`, file, is(false))
	r.call("openai", "noflag", "read", `{"filePath":"/a.md"}`, file, nil)
	r.end()
	if got := r.ids(); !reflect.DeepEqual(got, []string{"write", "cat", "noflag"}) {
		t.Fatalf("recorded %v, want write, cat and noflag, never read", got)
	}
	for _, ev := range r.refused() {
		if !ev.Refused.Unconfirmed {
			t.Errorf("%s says the wall refused it: %+v", ev.Tool, ev)
		}
	}
}

// Calls that share an id, as the Gemini API's own do, are each recorded, with
// no command: which of them a result is of is not known.
func TestRefusedCallsThatShareAnID(t *testing.T) {
	r := newCallsRecord(t)
	r.call("gemini", "run_command", "run_command", `{"CommandLine":"touch /home/me/a"}`, linuxRefusal, nil)
	r.call("gemini", "run_command", "run_command", `{"CommandLine":"ps"}`, "ps: Operation not permitted", nil)
	r.end()
	got := r.refused()
	if len(got) != 2 || got[0].Commands != nil || got[1].Commands != nil || got[0].Name != "run_command" {
		t.Fatalf("recorded %+v, want both, with no command", got)
	}
}

// A secret in a refused command is hidden in its wall.refused as everywhere
// in the record, also one AgentBus learned only after the call was stored, and
// a long command is cut at a word.
func TestSecretInARefusedCommandIsHidden(t *testing.T) {
	const secret = "FAKErefusedcommandsecret0123456789"
	r := newCallsRecord(t)
	in, _ := json.Marshal(map[string]string{"command": "TOKEN=" + secret + " touch /home/me/a " + strings.Repeat("word ", 2000)})
	r.call("anthropic", "k1", "Bash", string(in), linuxRefusal, is(true))
	redact.Known.Remember(secret)
	r.end()
	got := r.refused()
	if len(got) != 1 || len(got[0].Commands) != 1 {
		t.Fatalf("recorded %+v, want the call and its command", got)
	}
	cmd := got[0].Commands[0]
	if strings.Contains(cmd, secret) || !strings.HasPrefix(cmd, "TOKEN=[hidden] touch /home/me/a word") {
		t.Errorf("the command is recorded as %.80q", cmd)
	}
	if len(cmd) > 5000 || !strings.HasSuffix(cmd, "word (cut)") {
		t.Errorf("a long command is %d bytes, ending %q", len(cmd), cmd[len(cmd)-20:])
	}
}
