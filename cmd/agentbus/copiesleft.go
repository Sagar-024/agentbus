package main

// What Copy left (0.7.7): at each start, control says once, in its output and
// in its log, that copies made before are still on their machines' disks, when
// its queue knows of one, and which agents are still saved in Copy mode. It
// reads the queue only: it opens no copy, and it changes and deletes nothing.

import (
	"strconv"
	"strings"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// copiesKnown is what copiesLeft reads of the queue (queue.Queue).
type copiesKnown interface {
	CopiesLeft(team string) (bool, error)
}

// copiesLeft is the lines control says at its start: one for the copies that
// are left, and one for each agent saved in Copy mode. None when there is
// neither.
func copiesLeft(known copiesKnown, saved []agents.Agent) ([]string, error) {
	left, err := known.CopiesLeft(queue.DefaultTeam)
	if err != nil {
		return nil, err
	}
	var out []string
	if left {
		out = append(out, copiesLeftCopies)
	}
	head := false
	for _, a := range saved {
		if a.Mode != settings.ModeCopy {
			continue
		}
		if !head {
			out, head = append(out, copiesLeftAgents), true
		}
		out = append(out, "  agent "+strconv.Quote(a.Name)+" ("+string(a.ID)+")")
	}
	return out, nil
}

// The words of the start's lines. Fixed wording.
const (
	copiesLeftCopies = "Copy is retired. Copies made before 0.7.7 are still on their machine's disk, and AgentBus does not touch them."
	copiesLeftAgents = "Copy is retired. These agents are still saved in Copy mode. Each works on with no folder, in a scratch of its own; on a folder it is refused until you set it to direct:"
)

// sayCopiesLeft says copiesLeft's lines once: in control's output (say) and
// in its log (logf). A queue that cannot be read is logged, and the start
// goes on: the lines are a notice, and nothing waits for them.
func sayCopiesLeft(known copiesKnown, saved []agents.Agent, say, logf func(string, ...any)) {
	lines, err := copiesLeft(known, saved)
	if err != nil {
		logf("copies.left error=%q", "the queue could not be read")
		return
	}
	for _, l := range lines {
		say("%s", l)
		logf("copies.left %s", strings.TrimSpace(l))
	}
}
