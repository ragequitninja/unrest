package dest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/restic"
)

// TestRestic runs the restic named by RESTIC_BIN through a disk
// destination's life: tested, confirmed, given a copy, and connected to
// again.
func TestRestic(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	dir := t.TempDir()
	for _, d := range []string{"cache", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	rs := restic.New(restic.Settings{Bin: bin, CacheDir: filepath.Join(dir, "cache"), TempDir: filepath.Join(dir, "tmp")})
	db := repotest.Open(t, dir)
	s, err := New(Options{Config: db.Config, Repo: db.Repo, Secrets: filepath.Join(dir, "config", "secrets"), Temp: filepath.Join(dir, "tmp"), Host: "tower-k7qd", Restic: rs, Feed: db.Feed})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	place := t.TempDir()
	disk := func(name, folder string) Input {
		return Input{Name: name, Kind: Disk, Disk: &DiskDetails{Place: place, Folder: folder}, PackSize: 8}
	}

	res, _, err := runWork(s.Test(TestInput{Destination: disk("A", "a")}))
	if err != nil || res["existing"] != false {
		t.Fatalf("a new one: %v %v", res, err)
	}
	a, err := s.Create(ctx, NewInput{Input: disk("A", "a")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmKey(ctx, "a", ""); err != nil {
		t.Fatal(err)
	}
	if res, _, err := runWork(s.TestSaved("a")); err != nil || res["existing"] != true || res["count"] != 0 {
		t.Fatalf("confirmed: %v %v", res, err)
	}
	repoA, _ := s.Repo("a")
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "letter.txt"), []byte("dear owner"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Backup(ctx, repoA, []string{src}, restic.BackupOptions{Tags: []string{"backup:docs"}, Host: "other"}, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Create(ctx, NewInput{Input: disk("B", "b")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmKey(ctx, "b", "a passphrase of my own for B"); err != nil {
		t.Fatal(err)
	}
	// Emptied, B is a folder for a new backup, whatever its owner keeps there.
	if err := s.Clear(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(place, "b", "keys", "mine.txt")
	if err := os.WriteFile(mine, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runWork(s.Remove("b", false)); err != nil {
		t.Fatal(err)
	}
	if res, _, err := runWork(s.Test(TestInput{Destination: disk("B", "b")})); err != nil || res["existing"] != false {
		t.Fatalf("emptied: %v %v", res, err)
	}
	if err := os.Remove(mine); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, NewInput{Input: disk("B", "b")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmKey(ctx, "b", "another passphrase for B"); err != nil {
		t.Fatal(err)
	}
	repoB, _ := s.Repo("b")
	if copied, err := rs.Copy(ctx, repoA, repoB, restic.CopyOptions{}, nil); err != nil || len(copied) != 1 {
		t.Fatalf("copy: %v %v", copied, err)
	}

	if err := s.Clear(ctx, "a"); detail(err) != "another server is using A" {
		t.Errorf("cleared one with a backup: %v", err)
	}
	if _, _, err := runWork(s.Remove("a", false)); err != nil {
		t.Fatal(err)
	}
	if res, _, err := runWork(s.Test(TestInput{Destination: disk("A again", "a")})); err != nil || res["existing"] != true || res["count"] != 1 {
		t.Fatalf("found: %v %v", res, err)
	}
	if _, err := s.Create(ctx, NewInput{Input: disk("A again", "a"), RecoveryKey: "not the key"}); detail(err) != "That recovery key doesn't open the backup there." {
		t.Errorf("a wrong key: %v", err)
	}
	typed := strings.ToLower(strings.ReplaceAll(a.RecoveryKey, " ", ""))
	again, err := s.Create(ctx, NewInput{Input: disk("A again", "a"), RecoveryKey: typed})
	if err != nil {
		t.Fatal(err)
	}
	if d := again.Destination; d.State != Ready || d.Held != 1 || d.HeldElsewhere != 1 || len(again.Held) != 1 || again.Held[0].BackupID != "docs" {
		t.Errorf("%+v %+v", d, again.Held)
	}
	if k, _ := s.RecoveryKey(again.Destination.ID); k != a.RecoveryKey {
		t.Errorf("kept %q", k)
	}
}
