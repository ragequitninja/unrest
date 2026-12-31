package runner

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
)

func TestCopy(t *testing.T) {
	w := newWorld(t)
	// Past the time backups are due.
	w.clock.add(90 * time.Minute)
	usb, nas := w.disk("USB disk", "usb"), w.disk("NAS", "nas")
	id := w.backup("Files", usb, w.folders(filepath.Join(w.user, "Photos"), filepath.Join(w.user, "Documents")))
	cp := w.copy(usb, nas, jobs.ModeAfter)
	w.start()

	_, _ = w.r.RunBackups([]string{id}, false)
	w.r.settle()
	if st := w.r.CopyState(cp); st.State != "" || st.Waiting != 1 || st.WaitingSize == 0 {
		t.Errorf("before the copy ran: %+v", st)
	}
	w.clock.add(time.Hour)
	runs, _ := w.r.RunBackups([]string{id}, true)
	if st := w.r.CopyState(cp); st.State != "queued" {
		t.Errorf("queued: %+v", st)
	}
	w.r.settle()
	d := w.details(runs[1].ID)
	if d.State != Done || d.Copied != 2 || d.Sent == 0 || !slices.Equal(d.Carried, []string{"Files"}) || d.FromName != "USB disk" || d.DestinationName != "NAS" {
		t.Fatalf("%+v", d.Run)
	}
	if len(d.Steps) != 1 || d.Steps[0].At == nil || !d.Steps[0].At.Equal(w.clock.Now()) {
		t.Errorf("steps %+v", d.Steps)
	}
	if !w.logged(d, "NAS lacks 2 backups of Files") {
		t.Errorf("log %+v", d.Log)
	}
	st := w.r.CopyState(cp)
	if st.State != "up_to_date" || st.Waiting != 0 || !st.UpTo.Equal(w.clock.Now()) {
		t.Errorf("after: %+v", st)
	}
	if n, _ := w.ds.Get(nas); n.Held != 2 || n.LastBackup == nil {
		t.Errorf("NAS %+v", n.Figures)
	}
	repo, _ := w.ds.Repo(nas)
	snaps, _ := w.rs.Snapshots(context.Background(), repo, nil)
	if len(snaps) != 4 || snaps[0].Original == "" {
		t.Errorf("at the NAS %+v", snaps)
	}

	// Nothing more to send.
	again, _ := w.r.RunCopy(cp)
	w.r.settle()
	if d := w.details(again.ID); d.State != Done || d.Copied != 0 || !w.logged(d, "NAS has every backup already") {
		t.Errorf("%+v %+v", d.Run, d.Log)
	}
}

func TestCopyBehind(t *testing.T) {
	w := newWorld(t)
	usb, b2 := w.disk("USB disk", "usb"), w.cloud("B2")
	id := w.backup("Files", usb, w.folders(filepath.Join(w.user, "Photos")))
	cp := w.copy(usb, b2, jobs.ModeAfter)
	refused := &restic.Error{Op: "snapshots", Kind: restic.Unreachable, Reason: restic.Auth, Message: "403 Forbidden"}
	w.rs.Fail = func(_ string, r restic.Repo) error {
		if r.S3 != nil {
			return refused
		}
		return nil
	}
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	want := "Couldn't connect to B2: the access key was refused. The backups on USB disk stay as they are; it tries again on its next run."
	q := w.r.ListRuns()
	if len(q) != 1 || q[0].ID != runs[1].ID || q[0].State != Waiting || q[0].Detail != want {
		t.Fatalf("%+v", q)
	}
	if st := w.r.CopyState(cp); st.State != "behind" || st.Problem != want {
		t.Errorf("%+v", st)
	}
	if d, _ := w.ds.Get(b2); d.State != "unreachable" {
		t.Errorf("B2 %s", d.State)
	}
	w.rs.Fail = nil
	w.ds.Reach(b2, nil)
	w.r.Reached(b2)
	w.r.settle()
	if d := w.details(runs[1].ID); d.State != Done || d.Copied != 1 {
		t.Errorf("%+v", d.Run)
	}
}

func TestBackupUnreachable(t *testing.T) {
	w := newWorld(t)
	b2 := w.cloud("B2")
	id := w.backup("Files", b2, w.folders(filepath.Join(w.user, "Photos"), filepath.Join(w.user, "Documents")))
	w.rs.Fail = func(op string, r restic.Repo) error {
		if op == "backup" {
			return &restic.Error{Op: op, Kind: restic.Unreachable, Reason: restic.Auth, Message: "403 Forbidden", Stderr: "Fatal: 403 Forbidden"}
		}
		return nil
	}
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	d := w.details(runs[0].ID)
	if d.State != Failed || d.Detail != "Couldn't connect to B2: the access key was refused." || !slices.Equal(states(d.Steps), []string{Failed, Skipped}) {
		t.Errorf("%s %q %v", d.State, d.Detail, states(d.Steps))
	}
	w.rs.Fail = nil
	w.ds.Reach(b2, nil)
	w.clock.add(time.Minute)
	w.r.Reached(b2)
	w.r.settle()
	p, _ := w.r.Activity(Query{})
	if len(p.Runs) != 2 || p.Runs[0].State != Done || p.Runs[0].Trigger != TriggerMissed {
		t.Errorf("%+v", p.Runs)
	}
}

func TestDestinationAway(t *testing.T) {
	w := newWorld(t)
	usb, nas := w.disk("USB disk", "usb"), w.disk("NAS", "nas")
	id := w.backup("This server", usb, w.folders(filepath.Join(w.user, "Photos")))
	cp := w.copy(usb, nas, jobs.ModeAfter)
	w.start()
	w.places.set(filepath.Join(w.tmp, "usb"), false)
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	q := w.r.ListRuns()
	if len(q) != 2 || q[0].Detail != "USB disk isn't mounted. It runs once it's back." || q[1].Detail != "Waits for USB disk, which it copies from." {
		t.Fatalf("%+v", q)
	}
	if st := w.r.CopyState(cp); st.State != "waiting" || st.WaitingFor != usb {
		t.Errorf("%+v", st)
	}
	if p, _ := w.r.Activity(Query{}); len(p.Runs) != 2 || p.Runs[0].State != Waiting {
		t.Errorf("activity %+v", p.Runs)
	}

	w.places.set(filepath.Join(w.tmp, "usb"), true)
	w.event(folders.Mounted, filepath.Join(w.tmp, "usb"))
	w.r.settle()
	for _, x := range runs {
		if d := w.details(x.ID); d.State != Done || !strings.Contains(strings.Join(states(d.Steps), ","), Done) {
			t.Errorf("%s: %s %q", d.Kind, d.State, d.Detail)
		}
	}
}

// A copy sends only what its own keep rule would keep, by each backup's own
// when it keeps the same.
func TestCopyKeepsLess(t *testing.T) {
	w := newWorld(t)
	w.clock.set(time.Now().Add(-10 * 24 * time.Hour).Truncate(time.Second))
	usb, nas, b2 := w.disk("USB disk", "usb"), w.disk("NAS", "nas"), w.cloud("B2")
	photos := w.backup("Photos", usb, w.folders(filepath.Join(w.user, "Photos")))
	in := w.folders(filepath.Join(w.user, "Documents"))
	in.Keep = &jobs.Keep{Preset: jobs.Custom, Days: 2}
	docs := w.backup("Documents", usb, in)
	same, latest := w.copy(usb, nas, jobs.ModeManual), w.copy(usb, b2, jobs.ModeManual)
	if _, err := w.js.UpdateCopy(latest, jobs.CopyInput{Keep: &jobs.Keep{Preset: jobs.Custom}}); err != nil {
		t.Fatal(err)
	}
	w.start()
	for range 4 {
		_, _ = w.r.RunBackups([]string{photos}, false)
		w.r.settle()
		w.skip(24 * time.Hour)
	}
	_, _ = w.r.RunBackups([]string{docs}, false)
	w.r.settle()
	for _, c := range []struct {
		id     string
		copied int
	}{{same, 5}, {latest, 2}} {
		if st := w.r.CopyState(c.id); st.Waiting != c.copied {
			t.Errorf("waiting %d, want %d", st.Waiting, c.copied)
		}
		for _, n := range []int{c.copied, 0} {
			run, err := w.r.RunCopy(c.id)
			if err != nil {
				t.Fatal(err)
			}
			w.r.settle()
			if d := w.details(run.ID); d.State != Done || d.Copied != n {
				t.Errorf("%s copied %d, want %d", d.State, d.Copied, n)
			}
			if st := w.r.CopyState(c.id); st.State != "up_to_date" || st.Waiting != 0 || !st.UpTo.Equal(w.clock.Now()) {
				t.Errorf("after: %+v", st)
			}
		}
	}
}
