package connector

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/folders"
)

// A stopped job does nothing: no folder is registered, listed or made.
func TestStoppedFolderJobsStop(t *testing.T) {
	reg, err := folders.Open(filepath.Join(t.TempDir(), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	j := Jobs{Connector: &Connector{Folders: reg}, Home: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := j.FolderJob(ctx, folder); err == nil || len(reg.List(10)) != 0 {
		t.Errorf("a stopped check registered the folder: %v", err)
	}
	if _, err := j.ListJob(ctx, folder); err == nil {
		t.Error("a stopped list answered")
	}
	if _, err := j.MakeJob(ctx, folder, "new"); err == nil {
		t.Error("a stopped make answered")
	}
	if ref, err := j.FolderJob(context.Background(), folder); err != nil || ref != folders.Ref(folder) {
		t.Errorf("the folder's check: %q %v", ref, err)
	}
}
