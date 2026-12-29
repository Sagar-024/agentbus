package agents

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/settings"
)

// A new agent needs a mode: one with none, or a word that names no mode, is
// refused with BadMode and nothing is stored: sandbox too, which 0.7.4 removed. An update that names none
// keeps the agent's mode.
func TestAgentModeOnCreateAndUpdate(t *testing.T) {
	s, _ := openAt(t, t.TempDir())
	for _, m := range []string{"", "admin", "sandbox"} {
		var bad *Invalid
		if _, err := s.Create(Fields{Name: "Plain", Harness: Claude, Access: Subscription, Mode: m}); !errors.As(err, &bad) || bad.Why != BadMode {
			t.Fatalf("a new agent with mode %q: %v, want %q", m, err, BadMode)
		}
	}
	if len(s.List()) != 0 {
		t.Fatalf("a refused agent was saved: %+v", s.List())
	}
	b, err := s.Create(Fields{Name: "Lead", Harness: Claude, Access: Subscription, Mode: settings.ModeDirect})
	if err != nil || b.Mode != settings.ModeDirect {
		t.Fatalf("a direct agent: %q %v", b.Mode, err)
	}
	if b, err = s.Update(b.ID, Fields{Name: "Lead two", Harness: Claude, Access: Subscription}); err != nil || b.Mode != settings.ModeDirect {
		t.Fatalf("an update naming no mode: %q %v, want direct kept", b.Mode, err)
	}
}

// Copy is retired (0.7.7): no agent is made or changed to mode copy, and
// nothing is saved. One saved in Copy mode before keeps it: an edit that
// leaves its mode alone, or names copy again, is saved, and one to direct too.
func TestNoAgentIsMadeOrChangedToCopy(t *testing.T) {
	dir := t.TempDir()
	s, n := openAt(t, dir)
	var bad *Invalid
	if _, err := s.Create(Fields{Name: "Copier", Harness: Claude, Access: Subscription, Mode: settings.ModeCopy}); !errors.As(err, &bad) || bad.Why != CopyRetired {
		t.Fatalf("a new agent of mode copy: %v, want %q", err, CopyRetired)
	}
	if len(s.List()) != 0 {
		t.Fatalf("a refused agent was saved: %+v", s.List())
	}
	b, err := s.Create(Fields{Name: "Lead", Harness: Claude, Access: Subscription, Mode: settings.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(b.ID, Fields{Name: "Lead", Harness: Claude, Access: Subscription, Mode: settings.ModeCopy}); !errors.As(err, &bad) || bad.Why != CopyRetired {
		t.Fatalf("an update to copy: %v, want %q", err, CopyRetired)
	}
	if got, _ := s.Get(b.ID); got.Mode != settings.ModeDirect {
		t.Fatalf("after the refused update: mode %q, want direct", got.Mode)
	}
	// One saved in Copy mode by a release before 0.7.7: its row says copy.
	b.Mode = settings.ModeCopy
	row, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Queue.SetAgent(string(b.ID), row, nil, agentrow.Change{}); err != nil {
		t.Fatal(err)
	}
	n.Close()
	s, _ = openAt(t, dir)
	for _, mode := range []string{"", settings.ModeCopy} {
		if got, err := s.Update(b.ID, Fields{Name: "Lead " + mode, Harness: Claude, Access: Subscription, Mode: mode}); err != nil || got.Mode != settings.ModeCopy {
			t.Fatalf("an edit of a Copy agent with mode %q: %+v %v, want it saved, still copy", mode, got, err)
		}
	}
	if got, err := s.Update(b.ID, Fields{Name: "Lead", Harness: Claude, Access: Subscription, Mode: settings.ModeDirect}); err != nil || got.Mode != settings.ModeDirect {
		t.Fatalf("a Copy agent set to direct: %+v %v", got, err)
	}
}
