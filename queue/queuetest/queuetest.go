// Package queuetest opens a queue for tests as an install that was upgraded to
// 0.7.6 has it: with the person's first key, the root, and the general agents
// claude, codex and agy (General). Only tests use it.
package queuetest

import (
	"encoding/json"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// Open is queue.Open, with a first key and the agents a test names when the queue
// has had none, and nothing of them due to the record.
func Open(path string, now func() time.Time, owner ids.OwnerID, agents ...string) (*queue.Queue, error) {
	q, err := queue.Open(path, now, owner)
	if err != nil {
		return nil, err
	}
	has, err := q.HasKeys(queue.DefaultTeam)
	if err == nil && !has {
		if _, _, err = q.CreateKey(queue.DefaultTeam, "root", false, policy.Root(), nil, "hash-of-the-test-root", q.Now()); err == nil {
			if err = General(q, owner); err == nil {
				err = Agents(q, agents...)
			}
		}
		if err == nil {
			_, err = q.SettleDue(100, func(queue.Due) error { return nil }, nil)
		}
	}
	if err != nil {
		q.Close()
		return nil, err
	}
	return q, nil
}

// General saves an agent of each harness with a login of its own, called and
// named by the harness, as tools/upgrade076 makes one of a harness an install
// used by its name: with no mode, and in the box of whoever asks it.
func General(q *queue.Queue, owner ids.OwnerID) error {
	for _, h := range []string{"claude", "codex", "agy"} {
		data := `{"id":"` + h + `","name":"` + h + `","owner":{"kind":"person","id":"` + string(owner) + `"},"harness":"` + h +
			`","access":"subscription","mode":"","box":"asker","home":"person"}`
		if _, err := q.AddAgent(h, json.RawMessage(data), policy.Spec{}, agentrow.Change{Keys: []string{h}}); err != nil {
			return err
		}
	}
	return nil
}

// Agents saves a bare agent row for each id, made by the root.
func Agents(q *queue.Queue, ids ...string) error {
	for _, id := range ids {
		if _, err := q.AddAgent(id, json.RawMessage(`{"id":"`+id+`"}`), policy.Spec{}, agentrow.Change{Keys: []string{id}}); err != nil {
			return err
		}
	}
	return nil
}
