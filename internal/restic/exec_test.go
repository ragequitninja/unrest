package restic

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A list that can't be read isn't an empty one.
func TestUnreadableAnswer(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "restic")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '[{\"id\":\"ab'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, e, r := context.Background(), New(Settings{Bin: bin}), Repo{Dir: t.TempDir(), PasswordFile: bin}
	if _, err := e.Snapshots(ctx, r, nil); err == nil {
		t.Error("snapshots")
	}
	if _, err := e.Find(ctx, r, "cat", nil); err == nil {
		t.Error("find")
	}
	if _, err := e.FindPacks(ctx, r, []string{"ab"}); err == nil {
		t.Error("find --pack")
	}
	if _, err := e.Stats(ctx, r, StatsOptions{}); err == nil {
		t.Error("stats")
	}
}
