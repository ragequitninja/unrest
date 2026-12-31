package runner

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
)

func jobsOf(runs []Run) []string {
	var out []string
	for _, r := range runs {
		out = append(out, r.Kind+":"+r.JobID)
	}
	return out
}

func TestQueueOrder(t *testing.T) {
	w := newWorld(t)
	usb, nas := w.disk("USB disk", "usb"), w.disk("NAS", "nas")
	a := w.backup("A", usb, w.folders(filepath.Join(w.user, "Documents")))
	b := w.backup("B", usb, w.folders(filepath.Join(w.user, "Photos")))
	c := w.copy(usb, nas, jobs.ModeAfter)

	first, err := w.r.RunBackups([]string{a}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := jobsOf(first); !slices.Equal(got, []string{"backup:" + a, "copy:" + c}) || first[1].Trigger != TriggerAfter {
		t.Fatalf("%v %+v", got, first)
	}
	again, _ := w.r.RunBackups([]string{b, a}, true)
	if again[2].ID != first[0].ID {
		t.Error("A queued twice")
	}
	// The copy moves behind B, which it carries too.
	if got := jobsOf(w.r.ListRuns()); !slices.Equal(got, []string{"backup:" + a, "backup:" + b, "copy:" + c}) {
		t.Errorf("queue %v", got)
	}
	if _, err := w.r.RunBackups([]string{"nope"}, true); refuse.Problem(err).Status != 404 {
		t.Errorf("%v", err)
	}
	empty := w.backup("Nothing", usb, jobs.BackupInput{})
	if _, err := w.r.RunBackups([]string{empty}, true); refuse.Words(err) != "Nothing includes nothing yet." {
		t.Errorf("%v", err)
	}
}

func TestStopAndDequeue(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	a := w.backup("Notes", usb, w.app())
	b := w.backup("B", usb, w.folders(filepath.Join(w.user, "Documents")))
	c := w.backup("C", usb, w.folders(filepath.Join(w.user, "Photos")))
	w.rs.block[w.notes] = true
	w.start()
	ra, _ := w.r.RunBackups([]string{a}, true)
	<-w.rs.started
	rb, _ := w.r.RunBackups([]string{b}, true)
	rc, _ := w.r.RunBackups([]string{c}, true)

	if err := w.r.StopRun(rb[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := jobsOf(w.r.ListRuns()); !slices.Equal(got, []string{"backup:" + a, "backup:" + c}) {
		t.Errorf("after taking B out %v", got)
	}
	if err := w.r.StopRun(ra[0].ID); err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	d := w.details(ra[0].ID)
	if d.State != Stopped || d.Detail != "Stopped manually. The next run carries on from here." || d.Steps[0].State != Skipped {
		t.Errorf("%s %q %v", d.State, d.Detail, states(d.Steps))
	}
	if !slices.Contains(w.docker.Calls(), "start "+notesID) {
		t.Errorf("Notes not started again: %q", w.docker.Calls())
	}
	if len(w.r.ListRuns()) != 0 {
		t.Errorf("C still queued %+v", w.r.ListRuns())
	}
	if _, err := w.r.Details(rc[0].ID); refuse.Problem(err).Status != 404 {
		t.Errorf("C kept: %v", err)
	}
	if err := w.r.StopRun(ra[0].ID); refuse.Problem(err).Status != 409 {
		t.Errorf("stopping a finished one: %v", err)
	}
}

// A run whose disk goes is stopped, and runs again once it is back.
func TestDiskGoes(t *testing.T) {
	w := newWorld(t)
	tank, usb := w.disk("Tank", "mnt/tank"), w.disk("USB disk", "usb")
	photos := filepath.Join(w.user, "Photos")
	a, b := w.backup("Photos", tank, w.folders(photos)), w.backup("Docs", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.rs.block[photos] = true
	w.start()
	runs, _ := w.r.RunBackups([]string{a, b}, true)
	<-w.rs.started
	w.rs.mu.Lock()
	w.rs.block = map[string]bool{}
	w.rs.mu.Unlock()
	mnt := filepath.Join(w.tmp, "mnt", "tank")
	w.places.set(mnt, false)
	w.event(folders.Unmounted, mnt)
	w.r.settle()
	if d := w.details(runs[0].ID); d.State != Stopped || d.Detail != "Stopped: the disk it used was unmounted." {
		t.Errorf("%s %q", d.State, d.Detail)
	}
	if d := w.details(runs[1].ID); d.State != Done {
		t.Errorf("the other disk's: %s %q", d.State, d.Detail)
	}
	q := w.r.ListRuns()
	if len(q) != 1 || q[0].State != Waiting || q[0].Detail != "Waits for its disk to be mounted again." || q[0].Trigger != TriggerUser {
		t.Fatalf("queue %+v", q)
	}
	w.places.set(mnt, true)
	w.event(folders.Mounted, mnt)
	w.r.settle()
	if d := w.details(q[0].ID); d.State != Done {
		t.Errorf("%s %q", d.State, d.Detail)
	}
}

// The array stopping stops the run at once, leaves its app stopped, and has it
// run again when the array is back; and nothing runs in between.
func TestArrayStops(t *testing.T) {
	for _, c := range []struct {
		trigger string
		catchUp bool
		again   string
	}{
		{TriggerUser, false, TriggerUser}, {TriggerSchedule, true, TriggerArray}, {TriggerSchedule, false, ""},
	} {
		w := newWorld(t)
		v := w.ss.Get()
		v.CatchUp = c.catchUp
		if err := w.ss.Put(v); err != nil {
			t.Fatal(err)
		}
		id := w.backup("Notes", w.disk("USB disk", "usb"), w.app())
		w.rs.block[w.notes] = true
		w.r.Start()
		runs := w.r.backups([]string{id}, true, c.trigger)
		<-w.rs.started
		w.docker.stays = true
		if err := w.r.Close(context.Background(), ArrayStopping); err != nil {
			t.Fatal(err)
		}
		d := w.details(runs[0].ID)
		if d.State != Stopped || d.Detail != "Stopped: the array was stopped." || !w.logged(d, "Notes: it stays stopped until the array is started again") {
			t.Errorf("%s %q %+v", d.State, d.Detail, d.Log)
		}
		if slices.Contains(w.docker.Calls(), "start "+notesID) {
			t.Errorf("Notes started while the array stops: %q", w.docker.Calls())
		}
		w.rs.block, w.docker.stays = map[string]bool{}, false
		w.clock.add(time.Minute)
		r2 := w.reopen()
		r2.Start()
		r2.settle()
		p, _ := r2.Activity(Query{Job: id})
		if err := r2.Close(context.Background(), Shutdown); err != nil {
			t.Fatal(err)
		}
		switch {
		case c.again == "" && len(p.Runs) != 1:
			t.Errorf("run again though missed runs aren't: %+v", p.Runs)
		case c.again != "" && (len(p.Runs) != 2 || p.Runs[0].State != Done || p.Runs[0].Trigger != c.again):
			t.Errorf("%s: %+v", c.trigger, p.Runs)
		}
	}
}

func TestOff(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Docs", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.r.Off = "The array is stopped."
	for name, err := range map[string]error{
		"backup":  func() error { _, err := w.r.RunBackups([]string{id}, true); return err }(),
		"tidy":    func() error { _, err := w.r.Tidy(); return err }(),
		"check":   func() error { _, err := w.r.Check(usb); return err }(),
		"delete":  w.r.DeleteStored(context.Background(), usb),
		"discard": w.r.Discard(id),
		"restore": func() error {
			_, err := w.r.Submit(Spec{Kind: KindRestore, Trigger: TriggerUser, Work: func(context.Context, *Handle) error { return nil }})
			return err
		}(),
	} {
		if refuse.Problem(err).Status != 409 || refuse.Words(err) != "The array is stopped." {
			t.Errorf("%s: %v", name, err)
		}
	}
	if q := w.r.ListRuns(); len(q) != 0 {
		t.Errorf("queued %+v", q)
	}
}

// A scheduled run waits for the mover, to a limit or without one, and for a
// parity check when the settings say so; Back Up Now goes at once.
func TestWaitsForMoverAndParity(t *testing.T) {
	defer func(d time.Duration) { followEvery = d }(followEvery)
	followEvery = time.Millisecond
	for _, c := range []struct {
		name          string
		st            array.Status
		mover, parity bool
		hours         int
		trigger       string
		detail        string
		early, later  time.Duration
	}{
		{name: "the mover", st: array.Status{Mover: true}, mover: true, trigger: TriggerSchedule, detail: "Waits for the mover to finish."},
		{name: "the mover, too long", st: array.Status{Mover: true}, mover: true, trigger: TriggerSchedule, detail: "Waits for the mover to finish.", hours: 3, later: 3 * time.Hour},
		{name: "the mover, within the limit", st: array.Status{Mover: true}, mover: true, hours: 3, trigger: TriggerSchedule, detail: "Waits for the mover to finish.", early: 3*time.Hour - time.Minute},
		{name: "the mover, however long", st: array.Status{Mover: true}, mover: true, trigger: TriggerSchedule, detail: "Waits for the mover to finish.", early: 1000 * time.Hour},
		{name: "the mover, not waited for", st: array.Status{Mover: true}, trigger: TriggerSchedule},
		{name: "the mover, by hand", st: array.Status{Mover: true}, mover: true, trigger: TriggerUser},
		{name: "parity", st: array.Status{ParityCheck: true}, parity: true, trigger: TriggerMissed, detail: "Waits for the parity check to finish."},
		{name: "rebuild", st: array.Status{ParityCheck: true, Sync: array.Rebuild}, parity: true, trigger: TriggerSchedule, detail: "Waits for the disk's rebuild to finish."},
		{name: "rebuild, paused", st: array.Status{Sync: array.Rebuild, Paused: true}, parity: true, trigger: TriggerSchedule},
		{name: "parity, not waited for", st: array.Status{ParityCheck: true}, mover: true, trigger: TriggerSchedule},
	} {
		w := newWorld(t)
		v := w.ss.Get()
		v.WaitMover, v.WaitParity, v.MoverLimit = c.mover, c.parity, c.hours > 0
		v.MoverHours = max(1, c.hours)
		if err := w.ss.Put(v); err != nil {
			t.Fatal(err)
		}
		id := w.backup("Docs", w.disk("USB disk", "usb"), w.folders(filepath.Join(w.user, "Documents")))
		w.array.set(c.st)
		w.start()
		runs := w.r.backups([]string{id}, true, c.trigger)
		w.r.settle()
		time.Sleep(10 * time.Millisecond)
		d := w.details(runs[0].ID)
		if (d.State == Waiting) != (c.detail != "") || d.Detail != c.detail {
			t.Errorf("%s: %s %q", c.name, d.State, d.Detail)
		}
		if c.early > 0 {
			w.clock.add(c.early)
			time.Sleep(10 * time.Millisecond)
			if d := w.details(runs[0].ID); d.State != Waiting {
				t.Errorf("%s, %v on: %s", c.name, c.early, d.State)
			}
		}
		if c.later > 0 {
			w.clock.add(c.later)
		} else {
			w.array.set(array.Status{})
		}
		w.finished(runs[0].ID)
		if d := w.details(runs[0].ID); d.State != Done || d.Trigger != c.trigger {
			t.Errorf("%s, then: %s %q", c.name, d.State, d.Detail)
		}
	}
}

func TestSubmit(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	w.start()
	var ready atomic.Bool
	tries := 0
	run, err := w.r.Submit(Spec{
		Kind: KindRestore, Trigger: TriggerUser, DestinationID: usb,
		Restore: &RestoreInfo{Items: []string{"tax.pdf"}, Existing: "skip"},
		Steps:   []Step{{Kind: StepFolder, Name: "/x", Label: "x", State: Waiting}},
		Work: func(ctx context.Context, h *Handle) error {
			if tries++; tries == 1 {
				return Wait("Waits for the disk.", ready.Load)
			}
			h.Step(0, func(s *Step) { s.State = Running })
			h.Progress(Progress{Permille: 500})
			h.Log("Put back tax.pdf")
			h.Unreadable(UnreadableFile{Path: "/x/y", Label: "x › y", Reason: "No room."})
			h.Step(0, func(s *Step) { s.State = Warnings })
			h.Update(func(r *Run) { r.Restore.Files = 1 })
			return nil
		},
	})
	if err != nil || run.DestinationName != "USB disk" {
		t.Fatalf("%+v %v", run, err)
	}
	w.r.settle()
	if q := w.r.ListRuns(); len(q) != 1 || q[0].State != Waiting || q[0].Detail != "Waits for the disk." {
		t.Fatalf("%+v", q)
	}
	w.r.Reached(usb)
	if q := w.r.ListRuns(); len(q) != 1 || q[0].State != Waiting {
		t.Fatalf("not ready, yet queued: %+v", q)
	}
	ready.Store(true)
	w.r.Reached(usb)
	w.r.settle()
	d := w.details(run.ID)
	if d.State != Warnings || d.Restore.Files != 1 || len(d.UnreadableFiles) != 1 || !w.logged(d, "Put back tax.pdf") {
		t.Errorf("%+v", d)
	}

	failed, _ := w.r.Submit(Spec{Kind: KindRepair, Trigger: TriggerUser, Work: func(context.Context, *Handle) error {
		return errors.New("boom")
	}})
	w.r.settle()
	if d := w.details(failed.ID); d.State != Failed || d.Detail != "It stopped with an error; the log says what." || !w.logged(d, "boom") {
		t.Errorf("%+v", d)
	}
	if _, err := w.r.Submit(Spec{Kind: KindRepair}); err == nil {
		t.Error("a run without work")
	}
}

func TestActivity(t *testing.T) {
	w := newWorld(t)
	// Past the time backups are due.
	w.clock.add(90 * time.Minute)
	usb := w.disk("USB disk", "usb")
	a := w.backup("A", usb, w.folders(filepath.Join(w.user, "Documents")))
	w.start()
	for range 3 {
		w.clock.add(time.Hour)
		_, _ = w.r.RunBackups([]string{a}, true)
		w.r.settle()
	}
	w.clock.add(time.Minute)
	_, _ = w.r.Tidy()
	w.r.settle()
	if err := w.ss.Pause(); err != nil {
		t.Fatal(err)
	}
	all, _ := w.r.Activity(Query{})
	if len(all.Runs) != 5 || all.Runs[0].Kind != KindPause || all.Next != "" {
		t.Fatalf("%v", jobsOf(all.Runs))
	}
	p1, _ := w.r.Activity(Query{Kind: "backups", Limit: 2})
	p2, _ := w.r.Activity(Query{Kind: "backups", Limit: 2, Before: p1.Next})
	if len(p1.Runs) != 2 || p1.Next == "" || len(p2.Runs) != 1 || p2.Next != "" || p2.Runs[0].ID != all.Runs[4].ID {
		t.Errorf("pages %v %q %v", jobsOf(p1.Runs), p1.Next, jobsOf(p2.Runs))
	}
	if up, _ := w.r.Activity(Query{Kind: "upkeep"}); len(up.Runs) != 1 || up.Runs[0].Kind != KindTidy {
		t.Errorf("upkeep %v", jobsOf(up.Runs))
	}
	if j, _ := w.r.Activity(Query{Job: a, Limit: 1}); len(j.Runs) != 1 || j.Runs[0].JobID != a {
		t.Errorf("job %v", jobsOf(j.Runs))
	}
	for _, q := range []Query{{Kind: "films"}, {Limit: 101}, {Before: "yesterday"}} {
		if _, err := w.r.Activity(q); refuse.Problem(err).Status != 400 {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if last, ok := w.r.LastRun(jobs.KindBackup, a).(Run); !ok || last.ID != all.Runs[2].ID {
		t.Errorf("last run %+v", last)
	}
	if w.r.LastRun(jobs.KindCopy, "none") != nil {
		t.Error("a last run for nothing")
	}
}

// A run says while it goes on that another server keeps it waiting, and once
// stopped what it left undone, also after the daemon died.
func TestRunSays(t *testing.T) {
	w := newWorld(t)
	id := w.backup("Docs", w.disk("USB disk", "usb"), w.folders(w.notes))
	w.rs.block[w.notes] = true
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	<-w.rs.started
	w.r.behind(w.r.cur, true)
	if x := w.r.ListRuns()[0]; x.Detail != "Waits for another server that is using USB disk." || x.State != Running {
		t.Errorf("%s %q", x.State, x.Detail)
	}
	w.r.behind(w.r.cur, false)
	if x := w.r.ListRuns()[0]; x.Detail != "" {
		t.Errorf("%q", x.Detail)
	}
	h := &Handle{r: w.r, x: w.r.cur}
	h.Unfinished("Half of it is missing.")
	if err := w.r.StopRun(runs[0].ID); err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	if d := w.details(runs[0].ID); d.Detail != "Stopped manually. The next run carries on from here. Half of it is missing." {
		t.Errorf("%q", d.Detail)
	}

	w.r.mu.Lock()
	x := &run{Run: Run{ID: "died", Kind: KindRestore, State: Running, Trigger: TriggerUser, Queued: w.clock.Now()}, unfinished: "Half of it is missing."}
	w.r.cur = x
	w.r.saveQueue()
	w.r.cur = nil
	w.r.mu.Unlock()
	r2 := w.reopen()
	r2.restore()
	if d, err := r2.Details("died"); err != nil || d.Detail != "Stopped: the server or the plugin stopped while it ran. Half of it is missing." {
		t.Errorf("%q %v", d.Detail, err)
	}
}
