package jobs

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// Without a record the queue cannot say what is applied, and says so rather
// than answering from its job rows.
func TestQueueWithoutRecordRefuses(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if _, _, _, err := q.AppliableCursor(queue.DefaultTeam, "ws_x"); !errors.Is(err, queue.ErrNoRecord) {
		t.Fatalf("%v", err)
	}
}
