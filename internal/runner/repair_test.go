package runner

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
)

// damaged is w after two runs of Docs to the USB disk, copied to B2, and
// one of Pics to B2 itself, with a piece at B2 that tax.pdf and cat.jpg
// use broken and checked.
func damaged(t *testing.T) (w *world, usb, b2, docs string) {
	t.Helper()
	w = newWorld(t)
	usb, b2 = w.disk("USB disk", "usb"), w.cloud("B2")
	tax, cat := filepath.Join(w.user, "Documents", "tax.pdf"), filepath.Join(w.user, "Photos", "cat.jpg")
	docs = w.backup("Docs", usb, w.folders(filepath.Join(w.user, "Documents")))
	pics := w.backup("Pics", b2, w.folders(filepath.Join(w.user, "Photos")))
	cp := w.copy(usb, b2, jobs.ModeManual)
	w.start()
	for range 2 {
		// Short of 03:00, when the schedule would back up as well.
		w.clock.add(20 * time.Minute)
		_, _ = w.r.RunBackups([]string{docs, pics}, false)
		w.r.settle()
	}
	_, _ = w.r.RunCopy(cp)
	w.r.settle()
	w.rs.Packs = map[string][]string{"p1": {tax, cat}}
	repo, _ := w.ds.Repo(b2)
	w.rs.Break(repo, "p1")
	if _, err := w.r.Check(b2); err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	return w, usb, b2, docs
}

func TestCheckNamesDamage(t *testing.T) {
	w, usb, b2, _ := damaged(t)
	runs, _ := w.r.Activity(Query{Kind: "upkeep"})
	d := w.details(runs.Runs[0].ID)
	want := []string{"user › Documents › tax.pdf", "user › Photos › cat.jpg"}
	var got []string
	for _, f := range d.DamagedFiles {
		got = append(got, f.Label)
		if f.Count != 2 || f.First == nil || !f.Last.After(*f.First) {
			t.Errorf("%+v", f)
		}
	}
	if d.State != Failed || !slices.Equal(got, want) || d.RepairFrom != usb {
		t.Errorf("%s %q from %q", d.State, got, d.RepairFrom)
	}
	if from := w.r.RepairFrom(b2); from != usb {
		t.Errorf("repair from %q", from)
	}
}

func TestRepairFrom(t *testing.T) {
	w, usb, b2, _ := damaged(t)
	repo, _ := w.ds.Repo(b2)
	before, _ := w.rs.Snapshots(context.Background(), repo, nil)
	run, err := w.r.Repair(b2, usb, false)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	d := w.details(run.ID)
	if d.State != Warnings || d.Detail != "2 backups aren't whole on USB disk, so they are kept without what was damaged." || d.Copied != 2 || d.FromName != "USB disk" {
		t.Errorf("%s %q copied %d %+v", d.State, d.Detail, d.Copied, d.Log)
	}
	if got := states(d.Steps); !slices.Equal(got, []string{Done, Warnings, Done, Warnings}) {
		t.Errorf("steps %q %+v", got, d.Steps)
	}
	if len(d.DamagedFiles) != 1 || d.DamagedFiles[0].Label != "user › Photos › cat.jpg" || d.DamagedFiles[0].BackupName != "Pics" || d.DamagedFiles[0].Count != 2 {
		t.Errorf("lost %+v", d.DamagedFiles)
	}
	for _, l := range []string{"Repairing B2 from USB disk", "Got back Docs of 23 November 2026 at 02:20 whole from USB disk", "Lost part of user › Photos › cat.jpg", "Everything read back matches"} {
		if !w.logged(d, l) {
			t.Errorf("not logged %q: %+v", l, d.Log)
		}
	}
	if _, ok := w.r.Damage(b2); ok {
		t.Error("damage kept")
	}
	if b, _ := w.ds.Get(b2); b.LastCheck == nil || b.LastCheck.Outcome != "ok" || b.Held != 4 {
		t.Errorf("%+v", b.Figures)
	}
	after, _ := w.rs.Snapshots(context.Background(), repo, nil)
	inUSB, _ := w.rs.Snapshots(context.Background(), w.repo(usb), nil)
	whole := 0
	for _, s := range after {
		if slices.ContainsFunc(inUSB, s.SameAs) {
			whole++
		}
	}
	if len(after) != len(before) || whole != 2 {
		t.Errorf("%d of %d whole", whole, len(after))
	}
	if _, err := w.r.Repair(b2, usb, false); refuse.Problem(err).Status != 409 {
		t.Errorf("again: %v", err)
	}
}

func TestRepairDrop(t *testing.T) {
	w, _, b2, _ := damaged(t)
	copies := calls(w.rs.Fake, "copy")
	run, _ := w.r.Repair(b2, "", false)
	w.r.settle()
	d := w.details(run.ID)
	if d.State != Done || len(d.DamagedFiles) != 2 || !w.logged(d, "Lost part of user › Documents › tax.pdf") || !w.logged(d, "Finished: what was damaged is dropped") {
		t.Errorf("%s %q %+v %+v", d.State, d.Detail, d.DamagedFiles, d.Log)
	}
	if calls(w.rs.Fake, "copy") != copies {
		t.Error("copied")
	}
}

// A repair stopped while copying back carries on without removing the
// pieces again.
func TestRepairCarriesOn(t *testing.T) {
	w, usb, b2, _ := damaged(t)
	w.rs.Fail = func(op string, _ restic.Repo) error {
		if op == "copy" {
			return errors.New("lost the network")
		}
		return nil
	}
	run, _ := w.r.Repair(b2, usb, false)
	w.r.settle()
	if d := w.details(run.ID); d.State != Failed || d.Detail != "Copying back from USB disk stopped; the log says why. Repairing again carries on from here." {
		t.Errorf("%s %q", d.State, d.Detail)
	}
	if _, ok := w.r.Damage(b2); !ok {
		t.Error("damage forgotten")
	}
	w.rs.Fail = nil
	again := w.reopen()
	again.Start()
	t.Cleanup(func() { _ = again.Close(context.Background(), Shutdown) })
	run, err := again.Repair(b2, usb, false)
	if err != nil {
		t.Fatal(err)
	}
	again.settle()
	if d, _ := again.Details(run.ID); d.State != Warnings || d.Copied != 2 || calls(w.rs.Fake, "repair packs") != 1 {
		t.Errorf("%s %q copied %d", d.State, d.Detail, d.Copied)
	}
}

func TestRepairRefused(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	w.start()
	for _, c := range []struct {
		to, from string
		status   int
	}{
		{"nowhere", "", 404},
		{usb, "", 409},
	} {
		if _, err := w.r.Repair(c.to, c.from, false); refuse.Problem(err).Status != c.status {
			t.Errorf("%s from %q: %v", c.to, c.from, err)
		}
	}
	w.r.mu.Lock()
	w.r.st.Damage[usb] = restic.CheckResult{Errors: 1}
	w.r.mu.Unlock()
	if _, err := w.r.Repair(usb, usb, false); refuse.Problem(err).Status != 400 {
		t.Errorf("from itself: %v", err)
	}
}

func (w *world) repo(id string) restic.Repo {
	w.t.Helper()
	r, err := w.ds.Repo(id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// With only a piece of the index lost every backup looks damaged, and none is.
func TestRepairLostIndex(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Docs", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.start()
	w.backUp(id)
	w.backUp(id)
	before := w.ids(usb)
	w.rs.LoseIndex(w.repo(usb))
	_, _ = w.r.Check(usb)
	w.r.settle()
	run, err := w.r.Repair(usb, "", false)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	if d := w.details(run.ID); d.State != Done || !w.logged(d, "Finished: nothing was lost") {
		t.Errorf("%s %q %+v", d.State, d.Detail, d.Log)
	}
	if got := w.ids(usb); !slices.Equal(got, before) {
		t.Errorf("%d of %d backups left", len(got), len(before))
	}
}

// gone has the first n backups of Docs at the USB disk with nothing left to
// read, and checked.
func gone(t *testing.T, n int) (w *world, usb string) {
	t.Helper()
	w = newWorld(t)
	usb = w.disk("USB disk", "usb")
	id := w.backup("Docs", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.start()
	w.backUp(id)
	w.backUp(id)
	snaps, _ := w.r.Listed(usb)
	for _, s := range snaps[:n] {
		w.rs.Repairs = append(w.rs.Repairs, restic.Repaired{Old: s, Dirs: []string{"/"}, Gone: true})
	}
	_, _ = w.r.Check(usb)
	w.r.settle()
	return w, usb
}

func TestRepairStopsOverEmpty(t *testing.T) {
	w, usb := gone(t, 1)
	w.clock.add(time.Minute)
	run, _ := w.r.Repair(usb, "", false)
	w.r.settle()
	d := w.details(run.ID)
	if d.State != Failed || !strings.Contains(d.Detail, "nothing can be read of 1 backup") || len(w.ids(usb)) != 2 {
		t.Errorf("%s %q, %d left", d.State, d.Detail, len(w.ids(usb)))
	}
	runs, _ := w.r.Activity(Query{Kind: "upkeep"})
	if c := w.details(runs.Runs[1].ID); c.Kind != KindCheck || c.RepairEmpty != 1 {
		t.Errorf("%s says %d empty", c.Kind, c.RepairEmpty)
	}
	run, err := w.r.Repair(usb, "", true)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	if d := w.details(run.ID); d.State != Done || len(w.ids(usb)) != 1 {
		t.Errorf("%s %q, %d left", d.State, d.Detail, len(w.ids(usb)))
	}
}

func TestRepairLeavesNoSourceEmpty(t *testing.T) {
	w, usb := gone(t, 2)
	for _, drop := range []bool{false, true} {
		w.clock.add(time.Minute)
		run, _ := w.r.Repair(usb, "", drop)
		w.r.settle()
		d := w.details(run.ID)
		if d.State != Failed || !strings.Contains(d.Detail, "nothing can be read of any backup of user › Documents") || len(w.ids(usb)) != 2 {
			t.Errorf("%s %q, %d left", d.State, d.Detail, len(w.ids(usb)))
		}
		if n := w.r.st.Empty[usb]; n != 0 {
			t.Errorf("offers to remove %d", n)
		}
	}
}

// A repair stopped with only some backups rewritten knows afterwards that
// those aren't whole either.
func TestRepairStoppedRewriting(t *testing.T) {
	w, _, b2, _ := damaged(t)
	w.rs.RepairStops = 1
	run, _ := w.r.Repair(b2, "", false)
	w.r.settle()
	if d := w.details(run.ID); d.State != Failed {
		t.Errorf("%s %q", d.State, d.Detail)
	}
	again := w.reopen()
	again.Start()
	t.Cleanup(func() { _ = again.Close(context.Background(), Shutdown) })
	run, err := again.Repair(b2, "", false)
	if err != nil {
		t.Fatal(err)
	}
	again.settle()
	d, _ := again.Details(run.ID)
	if d.State != Done || len(d.Steps) != 4 {
		t.Errorf("%s %q, %d backups mended", d.State, d.Detail, len(d.Steps))
	}
	snaps, _ := w.rs.Snapshots(context.Background(), w.repo(b2), nil)
	for _, s := range snaps {
		if !again.st.Partial[s.ID] {
			t.Errorf("%s is taken to be whole", s.ID)
		}
	}
}

// Damage a check found stays until it is repaired or that piece is read again,
// though the next check reads others.
func TestDamageKept(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Docs", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.start()
	w.backUp(id)
	w.rs.Packs = map[string][]string{"p1": {filepath.Join(w.user, "Documents", "tax.pdf")}}
	find := func(c restic.CheckResult) Details {
		t.Helper()
		w.rs.mu.Lock()
		w.rs.found = c
		w.rs.mu.Unlock()
		run, err := w.r.Check(usb)
		if err != nil {
			t.Fatal(err)
		}
		w.r.settle()
		return w.details(run.ID)
	}
	find(restic.CheckResult{Errors: 1, BrokenPacks: []string{"p1"}})
	d := find(restic.CheckResult{})
	if d.State != Failed || d.Detail != "The damage found before isn't repaired yet: 1 piece doesn't match what was written." || len(d.DamagedFiles) != 1 {
		t.Errorf("%s %q %+v", d.State, d.Detail, d.DamagedFiles)
	}
	if ds, _ := w.ds.Get(usb); ds.LastCheck.Outcome != "damage" || ds.LastCheck.Damaged != 1 {
		t.Errorf("%+v", ds.LastCheck)
	}
	all := w.ss.Get()
	all.CheckPercent = 100
	if err := w.ss.Put(all); err != nil {
		t.Fatal(err)
	}
	if d := find(restic.CheckResult{}); d.State != Done {
		t.Errorf("all read back: %s %q", d.State, d.Detail)
	}
	if _, has := w.r.Damage(usb); has {
		t.Error("damage kept after all was read back")
	}
}
