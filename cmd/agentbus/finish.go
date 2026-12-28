package main

// A runner started with -finish-within lets its turns finish when its service
// restarts (#845). SIGTERM, what systemd sends on restart and stop, makes it
// retire as up's built-in runner does (runner.Config.Retire): it takes no
// more jobs, the jobs it runs go on to their end and reach control, and it
// leaves, at once when none runs. The next runner, the new program, takes
// what was queued meanwhile. At the limit, or on a second SIGTERM or a
// Ctrl-C, it stops the jobs still running as a runner always did on SIGTERM:
// each is finished as failed, runner_stopped, so a turn is never recorded
// worse than by a plain stop. Without -finish-within SIGTERM stops them at
// once, as before, for docker stop and a plain kill.

import (
	"fmt"
	"os"
	"time"
)

// finishOnTerm is what a runner with -finish-within does once SIGTERM came:
// it retires, then waits for its jobs to end, for another signal, or for the
// limit, and stops. sig carries the signals the run still gets.
func (s *service) finishOnTerm(c config, sig <-chan os.Signal, say func(string, ...any)) int {
	n := s.busy()
	s.leave("signal")
	say("%s", finishingLine(n, c.finishWithin))
	limit := time.NewTimer(c.finishWithin)
	defer limit.Stop()
	select {
	case <-s.runnerDone:
	case <-sig:
		n := s.busy()
		s.log.Printf("runner.finish_stopped why=signal running=%d", n)
		say("stopping the %s still running now", jobsWord(n))
	case <-limit.C:
		n := s.busy()
		s.log.Printf("runner.finish_stopped why=limit running=%d", n)
		say("-finish-within %s ran out: stopping the %s still running", c.finishWithin, jobsWord(n))
	case err := <-s.done:
		say("stopped: %v", err)
		s.stop()
		return 1
	}
	s.stop()
	say("%s", stoppedLine(c.mode, 0))
	return 0
}

// finishingLine is what a runner with -finish-within says on SIGTERM, with
// the n jobs it runs then.
func finishingLine(n int, within time.Duration) string {
	if n == 0 {
		return "SIGTERM: no job is running; agentbus runner stops"
	}
	return fmt.Sprintf("SIGTERM: taking no more jobs; the %s running may finish, for at most %s, then agentbus runner stops. Send SIGTERM again, or Ctrl-C, to stop them now",
		jobsWord(n), within)
}

// jobsWord is "1 job" or "n jobs".
func jobsWord(n int) string {
	if n == 1 {
		return "1 job"
	}
	return fmt.Sprintf("%d jobs", n)
}
