package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
)

// latest keeps only the newest backup.
func latest() *jobs.Keep { return &jobs.Keep{Preset: jobs.Custom} }

func (w *world) unread(path, why string) {
	w.rs.mu.Lock()
	defer w.rs.mu.Unlock()
	if w.rs.unread[path] = why; why == "" {
		delete(w.rs.unread, path)
	}
}

// backUp runs a backup a day later, and returns the run.
func (w *world) backUp(id string) Details {
	w.t.Helper()
	w.skip(24 * time.Hour)
	xs, err := w.r.RunBackups([]string{id}, true)
	if err != nil {
		w.t.Fatal(err)
	}
	w.r.settle()
	return w.details(xs[0].ID)
}

func (w *world) ids(destID string) []string {
	w.t.Helper()
	snaps, err := w.rs.Snapshots(context.Background(), w.repo(destID), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, s := range snaps {
		out = append(out, s.Root())
	}
	return out
}

// The newest backup that has everything outlives any number that don't,
// where it was made, where it is copied and through a tidy-up.
func TestExpiryKeepsTheLastWhole(t *testing.T) {
	w := newWorld(t)
	usb, b2 := w.disk("USB", "usb"), w.cloud("B2")
	docs := filepath.Join(w.user, "Documents")
	in := w.folders(docs)
	in.Keep = latest()
	id := w.backup("Nightly", usb, in)
	w.copy(usb, b2, jobs.ModeAfter)
	w.start()
	w.backUp(id)
	w.backUp(id)
	whole := w.ids(usb)
	if len(whole) != 1 {
		t.Fatalf("%d kept of two whole ones", len(whole))
	}
	w.unread(docs, "input/output error")
	for range 3 {
		w.backUp(id)
	}
	for _, d := range []string{usb, b2} {
		if _, err := w.r.Tidy(); err != nil {
			t.Fatal(err)
		}
		w.r.settle()
		if got := w.ids(d); len(got) != 2 || got[0] != whole[0] {
			t.Errorf("%s keeps %q, want %q and the newest", d, got, whole[0])
		}
	}
	w.unread(docs, "")
	w.backUp(id)
	for _, d := range []string{usb, b2} {
		if got := w.ids(d); len(got) != 1 || got[0] == whole[0] {
			t.Errorf("%s keeps %q after a whole one", d, got)
		}
	}
}

// Another server can have a backup of the same id, whose dates are its own to
// remove.
func TestExpiryLeavesOtherServers(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB", "usb")
	docs := filepath.Join(w.user, "Documents")
	in := w.folders(docs)
	in.Keep = latest()
	id := w.backup("Nightly", usb, in)
	w.start()
	for _, tag := range []string{"folder:" + jobs.FolderKey(docs), "folder:elsewhere"} {
		for day := range 3 {
			_, err := w.rs.Fake.Backup(context.Background(), w.repo(usb), []string{docs},
				restic.BackupOptions{Tags: []string{jobs.BackupTag(id), tag}, Host: "attic", Time: monday.AddDate(0, 0, day-5)}, nil)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	w.backUp(id)
	w.backUp(id)
	_, _ = w.r.Tidy()
	w.r.settle()
	if got := w.ids(usb); len(got) != 7 {
		t.Errorf("%d left, want the 6 of another server and 1 of ours", len(got))
	}
}

// A clock set years ahead, for one backup or from then on, costs no backup.
func TestExpiryClockAhead(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB", "usb")
	id := w.backup("Nightly", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.start()
	for range 40 {
		w.backUp(id)
	}
	before := w.ids(usb)
	right := w.clock.Now()
	w.clock.set(right.AddDate(9, 0, 0))
	d := w.backUp(id)
	if d.State != Warnings || !strings.Contains(d.Detail, "clock may be wrong") {
		t.Errorf("%s %q", d.State, d.Detail)
	}
	if got := w.ids(usb); len(got) != len(before)+1 {
		t.Errorf("%d of %d backups left", len(got)-1, len(before))
	}
	w.clock.set(right)
	d = w.backUp(id)
	if d.State != Done {
		t.Errorf("clock right again: %s %q", d.State, d.Detail)
	}
	if got := w.ids(usb); len(got) < len(before) || !slices.Contains(got, before[len(before)-1]) {
		t.Errorf("%d left of %d, clock right again", len(got), len(before))
	}
}

// A clock gone back years makes backups older than all there are.
func TestExpiryClockBehind(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB", "usb")
	id := w.backup("Nightly", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.start()
	for range 5 {
		w.backUp(id)
	}
	w.clock.set(time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC))
	d := w.backUp(id)
	if got := w.ids(usb); len(got) != 6 || d.State != Warnings || !strings.Contains(d.Detail, "dated later than now") {
		t.Errorf("%d left, %s %q", len(got), d.State, d.Detail)
	}
}

// Backups made after months without any don't have the old ones judged by
// their date, until they are a history of their own.
func TestApart(t *testing.T) {
	at := func(days ...int) []restic.Snapshot {
		var out []restic.Snapshot
		for _, d := range days {
			out = append(out, restic.Snapshot{Time: monday.AddDate(0, 0, d)})
		}
		return out
	}
	for _, tc := range []struct {
		snaps []restic.Snapshot
		want  int
	}{
		{nil, 0},
		{at(0), 0},
		{at(0, 1, 40), 0},
		{at(0, 1, 100), 2},
		{at(0, 1, 100, 150), 2},
		{at(0, 1, 100, 150, 190), 0},
	} {
		if before, since := apart(tc.snaps); len(before) != tc.want || len(before)+len(since) != len(tc.snaps) {
			t.Errorf("%d split at %d, want %d", len(tc.snaps), len(before), tc.want)
		}
	}
}

// A share is there without a disk Unraid couldn't mount, and seems to have lost
// what is on it. The run says so, and nothing expires until the disk is back.
func TestShareWithoutItsDisk(t *testing.T) {
	w := newWorld(t)
	usb, b2 := w.disk("USB", "usb"), w.cloud("B2")
	photos := filepath.Join(w.user, "Photos")
	in := w.folders(photos)
	in.Keep = latest()
	id := w.backup("Nightly", usb, in)
	w.copy(usb, b2, jobs.ModeAfter)
	w.start()
	w.backUp(id)
	good := w.ids(usb)[0]
	cat := filepath.Join(photos, "cat.jpg")
	delete(w.rs.Files, cat)
	w.st.without = []string{"Array disk 2"}
	for range 3 {
		d := w.backUp(id)
		if d.State != Warnings || !strings.HasPrefix(d.Detail, "Array disk 2 couldn't be mounted") || d.Steps[0].State != Warnings || !strings.Contains(d.Steps[0].Detail, "Array disk 2") {
			t.Errorf("%s %q %+v", d.State, d.Detail, d.Steps[0])
		}
	}
	_, _ = w.r.Tidy()
	w.r.settle()
	for _, d := range []string{usb, b2} {
		if got := w.ids(d); len(got) != 4 || got[0] != good {
			t.Errorf("%s holds %d", d, len(got))
		}
	}
	w.st.without, w.rs.Files[cat] = nil, "a cat"
	if d := w.backUp(id); d.State != Done || len(w.ids(usb)) != 1 {
		t.Errorf("disk back: %s %q, %d kept", d.State, d.Detail, len(w.ids(usb)))
	}
}

// A pool that isn't there at all counts once it was seen to keep some of the
// share.
func TestShareWithoutItsPool(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB", "usb")
	id := w.backup("Nightly", usb, w.folders(filepath.Join(w.user, "Photos")))
	w.start()
	w.st.without = []string{"cache pool"}
	if d := w.backUp(id); d.State != Done {
		t.Errorf("never on it: %s %q", d.State, d.Detail)
	}
	w.st.without, w.st.pools = nil, []string{"cache"}
	w.backUp(id)
	w.st.without, w.st.pools = []string{"cache pool"}, nil
	for range 2 {
		if d := w.backUp(id); d.State != Warnings {
			t.Errorf("%s %q", d.State, d.Detail)
		}
	}
}

func TestShareShrinks(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB", "usb")
	photos := filepath.Join(w.user, "Photos")
	fill := func(n int) {
		clear(w.rs.Files)
		for i := range n {
			w.rs.Files[filepath.Join(photos, fmt.Sprint(i))] = "x"
		}
	}
	id := w.backup("Nightly", usb, w.folders(photos))
	w.start()
	for i, tc := range []struct {
		files int
		warns bool
	}{{300, false}, {160, false}, {40, true}, {40, false}, {10, false}, {0, true}, {0, false}, {5, false}} {
		fill(tc.files)
		if d := w.backUp(id); (d.State == Warnings) != tc.warns || tc.warns && !strings.Contains(d.Detail, "where the backup before had") {
			t.Errorf("%d: %d files: %s %q", i, tc.files, d.State, d.Detail)
		}
	}
}

// A disk that was away when the daemon started comes back to a share that was
// emptied meanwhile.
func TestShareShrinksWhileAway(t *testing.T) {
	w := newWorld(t)
	usb, tank := w.disk("USB", "usb"), w.disk("Tank", "tank")
	photos := filepath.Join(w.user, "Photos")
	for i := range 300 {
		w.rs.Files[filepath.Join(photos, fmt.Sprint(i))] = "x"
	}
	in := w.folders(photos)
	in.Keep = latest()
	id := w.backup("Nightly", usb, in)
	w.start()
	w.backUp(id)
	good := w.ids(usb)[0]
	_ = w.r.Close(context.Background(), Shutdown)

	place := filepath.Join(w.tmp, "usb")
	w.places.set(place, false)
	w.r = w.reopen()
	w.start()
	// Tank is listed after USB is passed over.
	for at := (time.Time{}); at.IsZero(); time.Sleep(time.Millisecond) {
		_, at = w.r.Listed(tank)
	}
	w.places.set(place, true)
	clear(w.rs.Files)
	if d := w.backUp(id); d.State != Warnings || !strings.Contains(d.Detail, "where the backup before had 301 files") {
		t.Errorf("%s %q", d.State, d.Detail)
	}
	if !slices.Contains(w.ids(usb), good) {
		t.Error("the last whole backup was removed")
	}
}

// Storage of another server mounted inside a share is named.
func TestOtherStorageNamed(t *testing.T) {
	w := newWorld(t)
	photos := filepath.Join(w.user, "Photos")
	w.st.others = []string{filepath.Join(photos, "nas"), filepath.Join(w.user, "Documents", "old")}
	id := w.backup("Nightly", w.disk("USB", "usb"), w.folders(photos))
	w.start()
	d := w.backUp(id)
	if d.State != Done || !strings.HasPrefix(d.Steps[0].Detail, "user › Photos › nas is other storage mounted inside it and isn't backed up") || strings.Contains(d.Steps[0].Detail, "Documents") {
		t.Errorf("%s %q", d.State, d.Steps[0].Detail)
	}
}

// A time zone changed while the daemon runs moves the schedule at once.
func TestZoneChanges(t *testing.T) {
	w := newWorld(t)
	zone := time.UTC
	w.r.Zone = func() *time.Location { return zone }
	id := w.backup("Nightly", w.disk("USB", "usb"), w.folders(filepath.Join(w.user, "Photos")))
	w.start()
	// 03:00 there is 02:30 UTC.
	zone = time.FixedZone("east", 30*60)
	w.clock.add(45 * time.Minute)
	w.r.tick()
	w.r.settle()
	if p, _ := w.r.Activity(Query{Kind: "backups", Job: id}); len(p.Runs) != 1 {
		t.Errorf("%d runs", len(p.Runs))
	}
}
