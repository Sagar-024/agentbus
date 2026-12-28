package run

import (
	"strings"

	"github.com/staysup/agentbus/harness"
)

// SignedOutHome is the sentence a plan turn ends with when its agent's home
// holds a login of its own and its machine's probe reads it signed out, or
// its tool says that login ran out (signInRanOut). The turn never moves to
// the person's login in silence; an agent with home person uses it. An
// agent's home never changes (agents.HomeFixed), and a session keeps its
// agent. It ends with the line that signs it in again.
func SignedOutHome(info harness.Info, machine, line string) string {
	return info.Label + " is signed out in this agent's own home on " + machine +
		". Sign it in again, or, to use your own login there, create another agent with home person and start a new session with it. " + SignInHow(machine, line)
}

// SignInHow says how to sign an agent's home in on machine: the line, when
// the machine reported one, last.
func SignInHow(machine, line string) string {
	if line == "" {
		return "To sign it in, run on " + machine + " the line GET /api/v0/runners shows for its home."
	}
	return "To sign it in, run this on " + machine + " as you: " + line
}

// unnamedMachine names the machine in signInRanOut's sentences when the
// runner does not know its own name on control (Config.RunnerName).
const unnamedMachine = "the machine that runs it"

// signInRanOut is what a failed turn of info says when its error line
// holds the text its tool writes when its own sign-in ran out
// (harness.Info.SignInExpired), or "" when the vendor's line stands. Only
// the turn knows which login ran out and whether it could have saved a
// renewed one, so the sentence is picked here, not in harness/:
//   - on its agent home's own login (homeLogin): SignedOutHome, with the
//     line that signs that home in;
//   - walled, on the person's own login: the box let the tool read that
//     login but never write it (on purpose), so it could not save a
//     renewed one. Running the tool once outside the box often renews it.
//     An agent with a home of its own gets that home's sign-in line too,
//     the way to stop this for good;
//   - any other turn (no wall, or on a key): the vendor's line.
//
// No sentence says the login is good: that is not known. machine is the
// runner's name on control, "" when it does not know it.
func signInRanOut(info harness.Info, line, machine string, walled, ownLogin, homeLogin bool, agentHome string) string {
	if info.SignInExpired == "" || !strings.Contains(line, info.SignInExpired) || !ownLogin {
		return ""
	}
	if machine == "" {
		machine = unnamedMachine
	}
	homeLine := ""
	if agentHome != "" {
		homeLine = harness.HomeLoginLine(info, agentHome)
	}
	switch {
	case homeLogin:
		return SignedOutHome(info, machine, homeLine)
	case walled:
		s := info.Label + " could not renew its sign-in from inside the box: a box never writes your own sign-in. Run `" + info.Name +
			"` once in a terminal on " + machine + ", then send again."
		if homeLine != "" {
			s += " To stop this for good, sign this agent's own home in: run this on " + machine + " as you: " + homeLine
		}
		return s
	}
	return ""
}
