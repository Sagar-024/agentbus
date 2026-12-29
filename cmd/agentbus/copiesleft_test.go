package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/settings"
)

// leftCopies is a queue that knows of a copy, or of none, or cannot be read.
type leftCopies struct {
	left bool
	err  error
}

func (l leftCopies) CopiesLeft(string) (bool, error) { return l.left, l.err }

// At its start control says, once, in its output and its log, that copies made
// before are left on their machines, only when its queue knows of one, and which
// agents are still saved in Copy mode. It gives no advice to apply: nothing can.
func TestControlSaysWhatCopyLeft(t *testing.T) {
	copier := agents.Agent{ID: "a_copier", Name: "Copier", Mode: settings.ModeCopy}
	lead := agents.Agent{ID: "a_lead", Name: "Lead", Mode: settings.ModeDirect}
	copies := "Copy is retired. Copies made before 0.7.7 are still on their machine's disk, and AgentBus does not touch them."
	for name, c := range map[string]struct {
		known leftCopies
		saved []agents.Agent
		want  []string
	}{
		"a copy and a Copy agent": {leftCopies{left: true}, []agents.Agent{copier, lead}, []string{copies, copiesLeftAgents, `  agent "Copier" (a_copier)`}},
		"a copy alone":            {leftCopies{left: true}, []agents.Agent{lead}, []string{copies}},
		"a Copy agent alone":      {leftCopies{}, []agents.Agent{lead, copier}, []string{copiesLeftAgents, `  agent "Copier" (a_copier)`}},
		"nothing left":            {leftCopies{}, []agents.Agent{lead}, nil},
	} {
		var said, logged []string
		sayCopiesLeft(c.known, c.saved,
			func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) },
			func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
		if strings.Join(said, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: said:\n%s\nwant:\n%s", name, strings.Join(said, "\n"), strings.Join(c.want, "\n"))
		}
		if len(logged) != len(c.want) {
			t.Errorf("%s: logged %q, want %d lines", name, logged, len(c.want))
			continue
		}
		for i, l := range logged {
			if l != "copies.left "+strings.TrimSpace(c.want[i]) {
				t.Errorf("%s: log line %d: %q", name, i, l)
			}
		}
	}
	// A queue that cannot be read is logged alone, in fixed words.
	var logged []string
	sayCopiesLeft(leftCopies{err: errors.New("a secret path")}, []agents.Agent{copier},
		func(f string, a ...any) { t.Errorf("said "+f, a...) },
		func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) })
	if len(logged) != 1 || strings.Contains(logged[0], "secret") {
		t.Errorf("logged %q", logged)
	}
}
