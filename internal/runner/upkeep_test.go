package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
)

func TestTidy(t *testing.T) {
	w := newWorld(t)
	usb, b2 := w.disk("USB disk", "usb"), w.cloud("B2")
	gone := w.backup("Old", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.backup("Files", b2, w.folders(filepath.Join(w.user, "Photos")))
	w.start()
	_, _ = w.r.RunBackups([]string{gone}, true)
	w.r.settle()
	if err := w.js.RemoveBackup(gone, true); err != nil {
		t.Fatal(err)
	}
	// Another server's backup under the same id isn't this one's to delete.
	repo, _ := w.ds.Repo(usb)
	if _, err := w.rs.Fake.Backup(context.Background(), repo, []string{"/mnt/user/theirs"}, restic.BackupOptions{Host: "other", Tags: []string{jobs.BackupTag(gone)}}, nil); err != nil {
		t.Fatal(err)
	}
	runs, _ := w.r.Tidy()
	w.r.settle()
	if len(runs) != 2 {
		t.Fatalf("%+v", runs)
	}
	d := w.details(runs[0].ID)
	if d.State != Done || d.Removed != 1 || d.Freed != 4000 || d.DestinationID != usb {
		t.Errorf("%+v", d.Run)
	}
	if snaps, _ := w.rs.Snapshots(context.Background(), repo, nil); len(snaps) != 1 || snaps[0].Host != "other" {
		t.Errorf("left %+v", snaps)
	}
	if c := w.details(runs[1].ID); c.Unused != 300 || c.Downloaded != 0 {
		t.Errorf("cloud %+v", c.Run)
	}
	want := []restic.PruneOptions{{}, {MaxUnused: "unlimited"}, {DryRun: true}}
	if len(w.rs.pruned) != 3 || w.rs.pruned[0] != want[0] || w.rs.pruned[1] != want[1] || w.rs.pruned[2] != want[2] {
		t.Errorf("pruned %+v", w.rs.pruned)
	}
	if u, _ := w.ds.Get(usb); u.Stored == nil || *u.Stored != 9000 || u.Held != 1 || u.HeldElsewhere != 1 || u.TidyDownload != nil {
		t.Errorf("USB %+v", u.Figures)
	}
	if b, _ := w.ds.Get(b2); b.TidyDownload == nil || *b.TidyDownload != 2000 {
		t.Errorf("B2 %+v", b.Figures)
	}
	if again, _ := w.r.Tidy(); len(again) != 2 {
		t.Fatal(again)
	}
	w.r.settle()
	w.r.mu.Lock()
	left := len(w.r.st.Discard)
	w.r.mu.Unlock()
	if left != 0 {
		t.Errorf("discards left %d", left)
	}
}

func TestCheck(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	w.start()
	w.rs.found = restic.CheckResult{Errors: 2, BrokenPacks: []string{"p1", "p2"}, Messages: []string{"pack p1: does not match"}}
	run, err := w.r.Check(usb)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	d := w.details(run.ID)
	if d.State != Failed || d.Detail != "Damage found: 2 pieces don't match what was written." || d.Percent != 5 || d.Damaged != 2 || !w.logged(d, "pack p1") {
		t.Errorf("%+v", d)
	}
	if c, ok := w.r.Damage(usb); !ok || len(c.BrokenPacks) != 2 {
		t.Errorf("damage %+v", c)
	}
	if u, _ := w.ds.Get(usb); u.LastCheck == nil || u.LastCheck.Outcome != "damage" || u.LastCheck.Damaged != 2 {
		t.Errorf("%+v", u.LastCheck)
	}
	w.rs.found = restic.CheckResult{}
	_, _ = w.r.Check(usb)
	w.r.settle()
	if _, ok := w.r.Damage(usb); ok {
		t.Error("damage kept")
	}
	if u, _ := w.ds.Get(usb); u.LastCheck.Outcome != "ok" {
		t.Errorf("%+v", u.LastCheck)
	}
	if _, err := w.r.Check("nowhere"); err == nil {
		t.Error("checked nothing")
	}
}

func TestDeleteStored(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Files", usb, w.folders(filepath.Join(w.user, "Photos")))
	w.start()
	_, _ = w.r.RunBackups([]string{id}, true)
	w.r.settle()
	repo, _ := w.ds.Repo(usb)
	config := filepath.Join(repo.Dir, "config")
	if err := errors.Join(os.MkdirAll(repo.Dir, 0o755), os.WriteFile(config, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := w.r.DeleteStored(context.Background(), usb); err != nil {
		t.Fatal(err)
	}
	if snaps, _ := w.rs.Snapshots(context.Background(), repo, nil); len(snaps) != 0 {
		t.Errorf("left %+v", snaps)
	}
	if _, err := os.Stat(config); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the repository is still there: %v", err)
	}

	// The owner wasn't told of this one.
	if _, err := w.rs.Backup(context.Background(), repo, []string{"/x"}, restic.BackupOptions{Host: "other", Tags: []string{"backup:x"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.r.DeleteStored(context.Background(), usb); err == nil || refuse.Words(err) != "Nothing was deleted: USB disk now holds 1 backup that other servers made. Remove it again if they can go too." {
		t.Errorf("%v", err)
	}
	if err := w.r.DeleteStored(context.Background(), usb); err != nil {
		t.Errorf("told of it: %v", err)
	}
	w.places.set(filepath.Join(w.tmp, "usb"), false)
	if err := w.r.DeleteStored(context.Background(), usb); err == nil || refuse.Words(err) != "USB disk isn't there now, so what is stored there can't be deleted." {
		t.Errorf("%v", err)
	}
}

// A list that comes in after its destination was removed isn't kept: a new
// destination can get the same id.
func TestRemovedWhileListed(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	task, err := w.ds.Remove(usb, false)
	if err != nil {
		t.Fatal(err)
	}
	w.rs.Fail = func(op string, _ restic.Repo) error {
		if op != "snapshots" || task == nil {
			return nil
		}
		remove := task
		task = nil
		_, err := remove(context.Background(), nil)
		return err
	}
	if _, err := w.r.List(context.Background(), usb); err == nil || task != nil {
		t.Errorf("listed what was removed: %v", err)
	}
	if _, at := w.r.Listed(usb); !at.IsZero() {
		t.Error("kept")
	}
}

func TestRemoved(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	w.r.mu.Lock()
	w.r.st.Discard = map[string][]string{"backup:a": {usb}, "backup:b": {usb, "b2"}}
	w.r.mu.Unlock()
	w.r.Removed(usb)
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	if len(w.r.st.Discard) != 1 || len(w.r.st.Discard["backup:b"]) != 1 || w.r.snaps[usb] != nil {
		t.Errorf("%+v %+v", w.r.st.Discard, w.r.snaps)
	}
}
