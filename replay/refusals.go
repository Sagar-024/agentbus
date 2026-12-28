package replay

// A refusal the agent read (item 8g of the 0.7.0 queue, his rule 2026-12-15).
// When a turn's wall refuses something, the program that tried prints the
// system's own words ("Operation not permitted"), and AgentBus cannot reword
// them. What AgentBus does see is the agent's next request: what the agent
// read since it last spoke, its tool results, or a delivered result as its
// prompt. When those hold the system's refusal words, the turn's runner is
// told (Notes.Refused), and gives the turn its wall's note (run/wallhint.go),
// by the one note path (notes.go), on that same call.
//
// The words say when; the wall's own report says what. The report holds
// only writes, only on macOS, and a write only a moment after it was
// refused, while a refused ps (macOS will not start a setuid program in a
// wall) is no write at all. So the note names the refusal when the report
// holds it, and is the general one when it does not. A match is a help,
// never a guard: a refusal that is not the wall's brings a note too, and one
// whose program printed other words brings none. The runner gives each kind
// of note once a turn, so a match costs one note at most, and a turn three.
//
// The runner is told which tool calls' results hold the words too
// (refusedCalls), so the note names them, and the record names them by the
// same rule at the turn's end (CallRefused, run/wallcalls.go).
//
// A harness own replay does not serve (agy today) gets no hint: its turn's
// instructions still say where scratch files go (run.WallScratchLine).

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
)

// refusalWords are the system's words for a refusal, lower case: EPERM, which
// macOS's wall gives (Seatbelt), and EROFS, which Linux's gives for a path
// bound read-only (bubblewrap). EACCES ("Permission denied") is left out: a
// file's own mode gives it everywhere, wall or not.
var refusalWords = [][]byte{[]byte("operation not permitted"), []byte("read-only file system")}

// hasRefusalWords says text holds one of the system's refusal words, in any
// case: zsh prints "operation not permitted", sh "Operation not permitted".
func hasRefusalWords(text []byte) bool {
	low := bytes.ToLower(text)
	for _, w := range refusalWords {
		if bytes.Contains(low, w) {
			return true
		}
	}
	return false
}

// readRefusal says the agent read a refusal since it last spoke: a message of
// msgs after the last one the model wrote (format.fromModel) holds the
// system's refusal words. A request that opens with no model message is read
// whole: its prompt, a delivered command's result among them.
func readRefusal(f format, msgs []json.RawMessage) bool {
	for i := len(msgs) - 1; i >= 0 && !f.fromModel(msgs[i]); i-- {
		if hasRefusalWords(msgs[i]) {
			return true
		}
	}
	return false
}

// notesRefusal says one of notes holds the system's refusal words: a
// command's result sent to the session while the turn ran.
func notesRefusal(notes []event.Added) bool {
	for _, n := range notes {
		if hasRefusalWords([]byte(n.Text)) {
			return true
		}
	}
	return false
}

// fromModel: Anthropic Messages, the assistant's messages.
func (claude) fromModel(m json.RawMessage) bool { return role(m) == "assistant" }

// fromModel: OpenAI Responses, the assistant's messages and the items the
// model makes, its reasoning and its tool calls (function_call,
// custom_tool_call, local_shell_call and the like), never their outputs.
func (codex) fromModel(m json.RawMessage) bool {
	if role(m) == "assistant" {
		return true
	}
	t := body.Label(m, "type")
	return t == "reasoning" || strings.HasSuffix(t, "_call")
}

// fromModel: Chat Completions, the assistant's messages.
func (chatCompletions) fromModel(m json.RawMessage) bool { return role(m) == "assistant" }

// RefusedCall is a tool call whose result holds the system's refusal words
// (CallRefused): its id, its tool, and the shell commands it ran, none for a
// tool that runs no command.
type RefusedCall struct {
	ID, Tool string
	Commands []string
}

// CallRefused is the one rule for a tool call that something refused, for the
// note and for the record: its result holds the system's refusal words, and it
// may have been a refusal. A tool that runs no command and that its harness
// says worked (failed is false), such as a file read, only showed the words.
// A command that worked may still have been refused something on its way
// (touch x; echo done), and printing the same words from a file looks the
// same, so it counts: whoever records it says that only the words were seen.
// failed is nil where the format carries no error flag.
func CallRefused(commands []string, failed *bool, result string) bool {
	return hasRefusalWords([]byte(result)) && (len(commands) > 0 || failed == nil || *failed)
}

// RefusalLines are the lines of a result that hold the system's refusal
// words.
func RefusalLines(result string) []string {
	var out []string
	for l := range strings.Lines(result) {
		if hasRefusalWords([]byte(l)) {
			out = append(out, strings.TrimSpace(l))
		}
	}
	return out
}

// toolCall is a tool call as a request repeats it, its input as the record
// holds it (tool.requested's tool_input).
type toolCall struct {
	id, name string
	input    json.RawMessage
}

// toolResult is a tool call's result in a request: failed is nil where the
// format has no error flag.
type toolResult struct {
	id     string
	out    json.RawMessage
	failed *bool
}

// refusedCalls are the calls refused among the results the agent read since
// it last spoke, in order (readRefusal's messages, CallRefused's rule).
func refusedCalls(f format, msgs []json.RawMessage) []RefusedCall {
	first := len(msgs)
	for first > 0 && !f.fromModel(msgs[first-1]) {
		first--
	}
	var out []RefusedCall
	for _, m := range msgs[first:] {
		for _, res := range f.toolResults(m) {
			if !hasRefusalWords(res.out) {
				continue
			}
			c := RefusedCall{ID: res.id}
			// Its call is in what the model wrote just before.
			for i := first - 1; i >= 0 && f.fromModel(msgs[i]) && c.Tool == ""; i-- {
				for _, call := range f.toolCalls(msgs[i]) {
					if call.id == res.id {
						c.Tool, c.Commands = call.name, gateway.ToolCommands(f.vendor(), call.name, call.input)
						break
					}
				}
			}
			if CallRefused(c.Commands, res.failed, string(res.out)) {
				out = append(out, c)
			}
		}
	}
	return out
}

func (claude) vendor() string { return "anthropic" }

// toolCalls: Anthropic Messages, an assistant message's tool_use blocks.
func (claude) toolCalls(m json.RawMessage) (out []toolCall) {
	blocks, _ := body.Elements(field(m, "content"))
	for _, b := range blocks {
		if body.Label(b, "type") == "tool_use" {
			out = append(out, toolCall{body.Label(b, "id"), body.Label(b, "name"), field(b, "input")})
		}
	}
	return out
}

// toolResults: Anthropic Messages, a user message's tool_result blocks. One
// with no is_error worked.
func (claude) toolResults(m json.RawMessage) (out []toolResult) {
	blocks, _ := body.Elements(field(m, "content"))
	for _, b := range blocks {
		if body.Label(b, "type") == "tool_result" {
			failed := string(field(b, "is_error")) == "true"
			out = append(out, toolResult{body.Label(b, "tool_use_id"), field(b, "content"), &failed})
		}
	}
	return out
}

func (codex) vendor() string { return "openai" }

// toolCalls: OpenAI Responses, one item for each call: a function_call's
// arguments are JSON in a string, a custom_tool_call's input is text.
func (codex) toolCalls(m json.RawMessage) []toolCall {
	if !strings.HasSuffix(body.Label(m, "type"), "_call") {
		return nil
	}
	c := toolCall{body.Label(m, "call_id"), body.Label(m, "name"), field(m, "input")}
	if args := field(m, "arguments"); args != nil {
		c.input = json.RawMessage(textOf(args))
	}
	return []toolCall{c}
}

// toolResults: OpenAI Responses, one item for each output.
func (codex) toolResults(m json.RawMessage) []toolResult {
	if !strings.HasSuffix(body.Label(m, "type"), "_output") {
		return nil
	}
	return []toolResult{{id: body.Label(m, "call_id"), out: field(m, "output")}}
}

func (chatCompletions) vendor() string { return "openai" }

// toolCalls: Chat Completions, an assistant message's tool_calls.
func (chatCompletions) toolCalls(m json.RawMessage) (out []toolCall) {
	calls, _ := body.Elements(field(m, "tool_calls"))
	for _, c := range calls {
		fn := field(c, "function")
		out = append(out, toolCall{body.Label(c, "id"), body.Label(fn, "name"), json.RawMessage(textOf(field(fn, "arguments")))})
	}
	return out
}

// toolResults: Chat Completions, a role-tool message.
func (chatCompletions) toolResults(m json.RawMessage) []toolResult {
	if role(m) != "tool" {
		return nil
	}
	return []toolResult{{id: body.Label(m, "tool_call_id"), out: field(m, "content")}}
}
