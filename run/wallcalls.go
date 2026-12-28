package run

// The calls of a turn that something refused, for the record (issue #866).
// The gateway stored each tool call and its result, so the record itself
// says which results hold the system's refusal words (replay.CallRefused).
// They are read once, as the turn ends and its calls have settled, so a
// history the vendor's requests repeat records nothing twice, and a turn a
// stopped runner left open is read as the next one starts (recordLeft). Each
// call's event has an id of its own (callEventID), so whatever reads the same
// turn again, a restart or a retry, stores it once here and on control.
//
// The words are the system's, not the wall's: a file's flags or another
// guard bring them too. Only the wall's own report says the wall refused
// something, and it names no call. So a call is tied to a refused write only
// where its result names the write's path beside the words (namesPath). Any
// other is recorded as unconfirmed, with no path: Linux's always, whose wall
// keeps no report.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/replay"
	"github.com/staysup/agentbus/store"
)

// refusedCommand is the most bytes of one command a wall.refused holds; its
// tool.requested has it whole.
const refusedCommand = 4 << 10

// unconfirmedText is the text of a wall.refused that only the words say.
const unconfirmedText = "This call's result holds the system's words for a refusal (\"Operation not permitted\" or \"Read-only file system\"). " +
	"AgentBus saw only the words: the wall may have refused something the call did, or something else did, or the call only printed them."

// turnCall is a refused call of a turn's record.
type turnCall struct {
	replay.RefusedCall
	key   string   // names the call in the turn: its id, and its result when the id repeats
	lines []string // its result's lines that hold the words
}

// on is ev naming the call, the nth event of it.
func (c turnCall) on(ev event.Event, session, turn string, n int) event.Event {
	ev.ID = callEventID(session, turn, c.key, n)
	ev.ToolID, ev.ToolName = c.ID, c.Tool
	for _, cmd := range c.Commands {
		ev.Commands = append(ev.Commands, redact.Cut(redact.Known.Hide(cmd), refusedCommand))
	}
	return ev
}

// callEventID is the id of a call's nth wall.refused: the same whenever the
// turn is read.
func callEventID(session, turn, key string, n int) string {
	b, _ := json.Marshal([]string{session, turn, key, strconv.Itoa(n)})
	sum := sha256.Sum256(b)
	return "evt_" + hex.EncodeToString(sum[:8])
}

// refusedCalls are the refused calls of (session, turn) in its record, each
// once, in the order their results came.
func (e *Engine) refusedCalls(session, turn string) ([]turnCall, error) {
	type request struct {
		tool     string
		commands []string
	}
	asked := map[string][]request{}
	var results []event.Event
	for after, more := int64(0), true; more; {
		var recs []store.Record
		var err error
		recs, more, err = e.cfg.Store.Page(after, store.Filter{Turn: turn, TurnSession: session}, 1000, store.PageBytes)
		if err != nil {
			return nil, err
		}
		for _, r := range recs {
			after = r.Seq
			if r.Kind != event.ToolRequested && r.Kind != event.ToolCompleted {
				continue
			}
			var ev event.Event
			if err := json.Unmarshal(r.Data, &ev); err != nil {
				return nil, err
			}
			if ev.Kind == event.ToolRequested {
				asked[ev.ToolID] = append(asked[ev.ToolID], request{ev.ToolName, gateway.ToolCommands(ev.Vendor, ev.ToolName, ev.ToolInput)})
			} else if lines := replay.RefusalLines(ev.ToolOutput); len(lines) > 0 {
				results = append(results, ev)
			}
		}
	}
	var out []turnCall
	seen := map[string]bool{}
	for _, ev := range results {
		c := turnCall{RefusedCall: replay.RefusedCall{ID: ev.ToolID}, key: ev.ToolID}
		switch reqs := asked[ev.ToolID]; {
		case len(reqs) == 1:
			c.Tool, c.Commands = reqs[0].tool, reqs[0].commands
		case len(reqs) > 1:
			// The Gemini API's own calls carry no id, and several share their
			// tool's name: which of them this result is of is not known.
			c.Tool, c.key = reqs[0].tool, ev.ToolID+"\n"+ev.ToolOutput
		}
		if seen[c.key] || !replay.CallRefused(c.Commands, ev.ToolError, ev.ToolOutput) {
			continue
		}
		seen[c.key] = true
		c.lines = replay.RefusalLines(ev.ToolOutput)
		out = append(out, c)
	}
	return out, nil
}

// names says one of the call's refusal lines names path p.
func (c turnCall) names(p string) bool {
	for _, l := range c.lines {
		if namesPath(l, p) {
			return true
		}
	}
	return false
}

// namesPath says line names path p whole, as the kernel names it or as macOS
// shows it (/tmp for /private/tmp): never a part of a longer path.
func namesPath(line, p string) bool {
	ways := []string{p}
	if short, ok := strings.CutPrefix(p, "/private"); ok && strings.HasPrefix(short, "/") {
		ways = append(ways, short)
	}
	for _, w := range ways {
		for from := 0; ; {
			i := strings.Index(line[from:], w)
			if i < 0 {
				break
			}
			i += from
			end := i + len(w)
			if (i == 0 || strings.IndexByte(" \t'\"`(:=", line[i-1]) >= 0) &&
				(end == len(line) || strings.IndexByte("'\"`):,\\", line[end]) >= 0) {
				return true
			}
			from = i + 1
		}
	}
	return false
}

// recordLeft records the refused calls of the walled turns a stopped runner
// left open, before their run.ended is stored (store.CloseStaleHolds). Their
// walls' reports are not read, so each is unconfirmed; a call the stopped
// runner recorded already stays as it was.
func (e *Engine) recordLeft(at time.Time) error {
	holds, err := e.cfg.Store.OpenHolds(e.cfg.Store.Last())
	if err != nil {
		return err
	}
	for _, h := range holds {
		if h.Turn == "" {
			continue
		}
		level, err := e.cfg.Store.TurnWall(h.Session, h.Turn)
		if err != nil {
			return err
		}
		if level == WallCopy {
			e.recordRefusals(h.Session, h.Turn, nil, false, at, nil)
		}
	}
	return nil
}
