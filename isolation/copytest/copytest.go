// Package copytest gives a test a copy that already exists. Copy is retired
// (0.7.7): no runner makes a new copy, and copies made before go on working
// (their turns, apply, update, discard, checkpoints, changes). A test of that
// work needs such a copy, and gets it the one way a copy exists now: made by
// the code that made copies before the retirement (the isolation backend's
// Open, as isolation.Pick chose it: an overlay on Linux, else a copy), in the
// runner's workdir under its workspace's id, as a runner of an earlier release
// left it. Nothing in the product makes one this way: the runner only loads
// it (runner.isolate). Only tests import this package.
package copytest

import (
	"testing"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/workspace"
)

// Made is a copy of folder made as a runner made it before Copy was retired
// (isolation.Pick), in workdir under the workspace id ws. The runner's next
// turn of ws loads it, and mounts it again where it is an overlay. The test
// closes it, or stops its runner, so the temp folder can go.
func Made(t testing.TB, workdir, ws, folder string) *isolation.Space {
	t.Helper()
	return MadeWith(t, isolation.Pick(), isolation.Request{Workdir: workdir, Folder: folder, Key: workspace.KeyOf(ws, "")})
}

// MadeWith is Made by the backend b with the request as given: several
// folders (Places), a fork (From), or the copy backend a test pins. The id
// defaults to the request's key, as the runner names a copy.
func MadeWith(t testing.TB, b isolation.Backend, req isolation.Request) *isolation.Space {
	t.Helper()
	if req.ID == "" {
		req.ID = req.Key.String()
	}
	s, err := b.Open(req)
	if err != nil {
		t.Fatalf("copytest: the copy could not be made: %v", err)
	}
	return s
}

// Copy is the copy backend, for a test that pins it as a runner's test did
// before (only it copies several folders, and a test reads one way on every
// platform with it).
func Copy() isolation.Backend {
	b, _ := isolation.Get(isolation.Copy)
	return b
}
