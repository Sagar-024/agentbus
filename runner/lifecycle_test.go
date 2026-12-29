package runner

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
)

// plentyFree is free space above every mark of any disk.
func plentyFree() (int64, error) { return 1 << 50, nil }

// ageAll sets the change time of every name under each of paths, and of the
// paths themselves, to at.
func ageAll(t *testing.T, at time.Time, paths ...string) {
	t.Helper()
	for _, root := range paths {
		err := filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chtimes(p, at, at)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// A run log not written for 31 days goes; one of 29 days stays, and so does
// an old one whose session's job runs.
func TestTidyClearsRunLogsOverThirtyDays(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Storage.TestFree = plentyFree
	runs := filepath.Join(root, "state", "logs", "runs")
	now := time.Now()
	old, recent, busy := filepath.Join(runs, "s_old.log"), filepath.Join(runs, "s_recent.log"), filepath.Join(runs, "s_busy.log")
	rotated := filepath.Join(root, "state", "logs", "runner.log.1")
	for _, p := range []string{old, recent, busy, rotated} {
		writeN(t, p, 4000)
	}
	ageAll(t, now.Add(-31*24*time.Hour), old, busy, rotated)
	ageAll(t, now.Add(-29*24*time.Hour), recent)
	r.meter.jobBegan(sessionTouch("s_busy"))
	r.tidy(context.Background(), now)
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Errorf("the 31-day run log: %v, want it cleared", err)
	}
	for _, p := range []string{recent, busy, rotated} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v, want it kept", p, err)
		}
	}
}

// homeOf makes a session home the runner made.
func homeOf(t *testing.T, root, session string) string {
	t.Helper()
	writeN(t, filepath.Join(root, "state", "homes-made", session), 10)
	p := filepath.Join(root, "work", "homes", "sessions", session)
	writeN(t, filepath.Join(p, ".claude", "settings.json"), 3000)
	return p
}

// A copy's ignored build output comes with the clone of the folder it was
// made from (isolation's copy is one clonefile on APFS), and shares its
// blocks: the walk counts what is the copy's own, so a cloned file counts
// next to nothing, where its blocks would count it in full.
func TestWalkCountsClonedFilesByOwnBytes(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("private bytes are read on APFS only")
	}
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	ws := "ws_0123456789abcdef"
	writeRecord(t, copies, ws, "")
	src := filepath.Join(root, "work", "source.bin")
	writeN(t, src, 4<<20)
	dst := filepath.Join(copies, ws, "build", "out.bin")
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := isolation.Clone(src, dst); err != nil {
		t.Skipf("no clonefile on this disk: %v", err)
	}
	rep := r.measureStorage(time.Now())
	if b := kindOf(t, rep, queue.StorageCopies).Bytes; b >= 1<<20 {
		t.Errorf("copies %d bytes with a 4 MB clone, want it counted by its own bytes", b)
	}
}

// Nothing the runner does on its own touches a copy an older release left: not a
// start, not days without use, not a disk under its full mark. Its cache, its
// temps and what a close had set aside stay too. The old blobs stay as well, in
// the runner's folder and beside it. The report counts them by size only: one row
// for the copies, one for the blobs, and no row says it cleared any.
func TestOldCopiesAndBlobsAreLeftWhole(t *testing.T) {
	r, root := storageRunner(t)
	storageControl(t, r)
	long := time.Now().Add(-400 * 24 * time.Hour)
	copies, control := filepath.Join(root, "work", "copies"), filepath.Join(t.TempDir(), "blobs")
	copyAt(t, copies, "ws_0123456789abcdef", long)
	writeN(t, filepath.Join(r.cfg.Storage.BlobCache, "ab", "abcd"), 20000)
	writeN(t, filepath.Join(control, "cd", "cdef"), 30000)
	ageAll(t, long, r.cfg.Storage.BlobCache, control)
	r.cfg.Storage.OldBlobs = []string{control}
	read := func() string { return treeOf(t, copies) + treeOf(t, r.cfg.Storage.BlobCache) + treeOf(t, control) }
	was := read()

	r.cfg.Storage.TestFree = plentyFree
	r.storageStep(context.Background())
	r.cfg.Storage.TestFree = func() (int64, error) { return 0, nil }
	r.storageStep(context.Background())
	if now := read(); now != was {
		t.Errorf("it is now:\n%s\nwas:\n%s", now, was)
	}
	rep := r.measureStorage(time.Now())
	r.disk.fill(rep, r.readDisk(), t.Logf)
	for k, least := range map[string]int64{queue.StorageCopies: 12000, queue.StorageBlobCache: 50000} {
		if c := kindOf(t, rep, k); c.Bytes < least || c.Count != nil || c.Freed != 0 {
			t.Errorf("%s: %+v, want at least %d bytes, no count and nothing cleared", k, c, least)
		}
	}
	for _, k := range []string{queue.StorageCaches, queue.StorageUnrecorded} {
		if c := kindOf(t, rep, k); c.Bytes != 0 {
			t.Errorf("%s: %+v, want none of the copies' counted there", k, c)
		}
	}
}
