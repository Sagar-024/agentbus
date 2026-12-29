package main

// What Copy left (0.7.7): at each start, control says once, in its output and
// in its log, which copies still hold work that is not applied and which
// agents are still saved in Copy mode. It reads the record and the queue's
// machine reports only: it names a session, a folder and a machine, never a
// file or its contents, and it changes and deletes nothing. A person applies
// or discards that work in its session, as before; Copy is retired, so no new
// copy is made in its place.

import (
	"sort"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/applied"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// copyLeftRecord is what copiesLeft reads from the record.
type copyLeftRecord interface {
	Workspaces() ([]store.Workspace, error)
	Applied(ws ids.WorkspaceID) (applied.State, error)
	SessionsIn(ws ids.WorkspaceID) ([]string, error)
}

// copyLeftMachines is what copiesLeft reads of the machines: their names and
// the folders they report, by reference.
type copyLeftMachines interface {
	Runners(team string) ([]queue.Runner, error)
	Folders(team string) ([]queue.RunnerFolder, error)
}

// copiesLeft is the lines control says at its start: one that says Copy is
// retired, then a line for each copy with work not applied yet and for each
// agent saved in Copy mode. None when there is neither.
func copiesLeft(rec copyLeftRecord, machines copyLeftMachines, saved []agents.Agent) ([]string, error) {
	all, err := rec.Workspaces()
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	folders := map[string]string{}
	if machines != nil {
		runners, err := machines.Runners(queue.DefaultTeam)
		if err != nil {
			return nil, err
		}
		for _, r := range runners {
			names[r.ID] = r.Name
		}
		reported, err := machines.Folders(queue.DefaultTeam)
		if err != nil {
			return nil, err
		}
		for _, f := range reported {
			folders[f.Machine+" "+f.Ref] = f.Name
		}
	}
	var copies []string
	for _, w := range all {
		// A workspace made from another's copy is never applied: its work is
		// in the record. A closed or put-away copy is gone.
		if w.Mode != store.ModeCopy || w.Closed != nil || w.From != nil {
			continue
		}
		st, err := rec.Applied(ids.WorkspaceID(w.ID))
		if err != nil {
			return nil, err
		}
		// As a put-away reads it (queue.putAwayWhy): an asked workspace holds
		// work while anything in it would be applied, any other until an
		// apply or a discard settles it.
		if w.Asked && st.NothingToApply() || !w.Asked && st.Settled() {
			continue
		}
		sessions, err := rec.SessionsIn(ids.WorkspaceID(w.ID))
		if err != nil {
			return nil, err
		}
		sort.Strings(sessions)
		copies = append(copies, "  "+copyLine(w, sessions, names, folders))
	}
	var copyAgents []string
	for _, a := range saved {
		if a.Mode == settings.ModeCopy {
			copyAgents = append(copyAgents, "  agent "+strconv.Quote(a.Name)+" ("+string(a.ID)+")")
		}
	}
	if len(copies) == 0 && len(copyAgents) == 0 {
		return nil, nil
	}
	out := []string{copiesLeftHead}
	if len(copies) > 0 {
		out = append(out, copiesLeftCopies)
		out = append(out, copies...)
	}
	if len(copyAgents) > 0 {
		out = append(out, copiesLeftAgents)
		out = append(out, copyAgents...)
	}
	return out, nil
}

// The words of the start's lines. Fixed wording.
const (
	copiesLeftHead   = "Copy is retired: no new copy is made, and nothing was deleted."
	copiesLeftCopies = "These copies hold work that is not applied yet. Apply or discard it in its session; the copy keeps working until then:"
	copiesLeftAgents = "These agents are still saved in Copy mode. Each works on with no folder, in a scratch of its own; on a folder it is refused until you set it to direct:"
)

// copyLine names one copy: its sessions, its folders and its machine, by
// name where control knows one, and by id.
func copyLine(w store.Workspace, sessions []string, names, folders map[string]string) string {
	var b strings.Builder
	b.WriteString("workspace " + w.ID)
	if len(sessions) > 0 {
		b.WriteString(", session " + strings.Join(sessions, ", "))
	}
	var named []string
	for _, f := range w.Folders {
		named = append(named, folderName(w.Machine, f.FolderRef, f.Folder, folders))
	}
	if len(named) == 0 && (w.FolderRef != "" || w.Folder != "") {
		named = append(named, folderName(w.Machine, w.FolderRef, w.Folder, folders))
	}
	if len(named) > 0 {
		b.WriteString(", folder " + strings.Join(named, ", "))
	}
	if w.Machine != "" {
		m := w.Machine
		if n := names[w.Machine]; n != "" {
			m = strconv.Quote(n) + " (" + w.Machine + ")"
		}
		b.WriteString(", machine " + m)
	}
	return b.String()
}

// folderName is a folder by the name its machine reports, and its reference;
// a path, for a workspace made before control kept none.
func folderName(machine, ref, path string, folders map[string]string) string {
	if ref == "" {
		return strconv.Quote(path)
	}
	if n := folders[machine+" "+ref]; n != "" {
		return strconv.Quote(n) + " (" + ref + ")"
	}
	return ref
}

// sayCopiesLeft says copiesLeft's lines once: in control's output (say) and
// in its log (logf). A record that cannot be read is logged, and the start
// goes on: the list is a notice, and nothing waits for it.
func sayCopiesLeft(rec copyLeftRecord, machines copyLeftMachines, saved []agents.Agent, say, logf func(string, ...any)) {
	lines, err := copiesLeft(rec, machines, saved)
	if err != nil {
		logf("copies.left error=%q", "the record could not be read")
		say("%s", "the copies that hold work not applied could not be listed: the record could not be read")
		return
	}
	for _, l := range lines {
		say("%s", l)
		logf("copies.left %s", strings.TrimSpace(l))
	}
}
