package runner

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/jobs"
)

func at(day, clock string) time.Time {
	t, _ := time.Parse("2006-01-02 15:04", day+" "+clock)
	return t
}

func (w *world) scheduled(name, freq string, every int) string {
	in := w.folders(filepath.Join(w.user, "Photos"))
	in.Schedule = &jobs.Schedule{Frequency: freq, Every: every, Time: "03:00"}
	return w.backup(name, w.disk("USB disk", "usb"), in)
}

// triggers are the triggers of the runs of a job so far, newest first.
func (w *world) triggers(job string) []string {
	w.r.settle()
	p, _ := w.r.Activity(Query{Job: job})
	var out []string
	for _, x := range p.Runs {
		out = append(out, x.Trigger)
	}
	return out
}

func TestSchedule(t *testing.T) {
	w := newWorld(t)
	id := w.scheduled("Files", jobs.Daily, 0)
	w.start()
	w.clock.set(at("2026-11-23", "02:59"))
	if next := w.r.tick(); !next.Equal(at("2026-11-23", "03:00")) {
		t.Errorf("next %v", next)
	}
	w.clock.set(at("2026-11-23", "03:00"))
	w.r.tick()
	w.r.tick()
	if got := w.triggers(id); len(got) != 1 || got[0] != TriggerSchedule {
		t.Errorf("at 03:00 %v", got)
	}
	// Off all night: run once, as missed.
	w.clock.set(at("2026-11-25", "09:00"))
	w.r.tick()
	if got := w.triggers(id); len(got) != 2 || got[0] != TriggerMissed {
		t.Errorf("missed %v", got)
	}
	if c, ok := w.r.NextTidy(); !ok || !c.Equal(at("2026-11-29", "05:00")) {
		t.Errorf("tidy %v", c)
	}
	if c, ok := w.r.NextCheck(); !ok || !c.Equal(at("2026-12-06", "05:00")) {
		t.Errorf("check %v", c)
	}
}

func TestTidySchedule(t *testing.T) {
	w := newWorld(t)
	w.disk("USB disk", "usb")
	w.start()
	w.clock.set(at("2026-11-23", "12:00"))
	set := func(freq, day, clock string) {
		t.Helper()
		v := w.ss.Get()
		v.Tidy, v.TidyDay, v.TidyTime = freq, day, clock
		if err := w.ss.Put(v); err != nil {
			t.Fatal(err)
		}
		w.r.tick()
	}
	tidied := func() (n int) {
		w.r.settle()
		p, _ := w.r.Activity(Query{})
		for _, x := range p.Runs {
			if x.Kind == KindTidy && x.Trigger == TriggerSchedule {
				n++
			}
		}
		return n
	}
	set("weekly", "wednesday", "22:30")
	if got, ok := w.r.NextTidy(); !ok || !got.Equal(at("2026-11-25", "22:30")) {
		t.Errorf("weekly: %v", got)
	}
	set("daily", "wednesday", "13:15")
	if got, ok := w.r.NextTidy(); !ok || !got.Equal(at("2026-11-23", "13:15")) {
		t.Errorf("daily: %v", got)
	}
	w.clock.set(at("2026-11-23", "13:14"))
	w.r.tick()
	if n := tidied(); n != 0 {
		t.Errorf("%d before its time", n)
	}
	w.clock.set(at("2026-11-23", "13:15"))
	w.r.tick()
	if n := tidied(); n != 1 {
		t.Errorf("%d at its time", n)
	}
	set("never", "wednesday", "13:15")
	if got, ok := w.r.NextTidy(); ok {
		t.Errorf("never: %v", got)
	}
	w.clock.set(at("2026-12-23", "13:15"))
	w.r.tick()
	if n := tidied(); n != 1 {
		t.Errorf("%d once disabled", n)
	}
	if runs, err := w.r.Tidy(); err != nil || len(runs) != 1 {
		t.Errorf("by hand: %v %v", runs, err)
	}
	w.r.settle()
	// What fell due meanwhile isn't made up for.
	set("daily", "wednesday", "13:00")
	if n := tidied(); n != 1 {
		t.Errorf("%d once enabled again", n)
	}
	if got, ok := w.r.NextTidy(); !ok || !got.Equal(at("2026-12-24", "13:00")) {
		t.Errorf("enabled again: %v", got)
	}
}

func TestScheduleHourly(t *testing.T) {
	w := newWorld(t)
	id := w.scheduled("Often", jobs.Hourly, 1)
	w.start()
	w.clock.add(5 * time.Hour)
	w.r.tick()
	w.r.tick()
	if got := w.triggers(id); len(got) != 1 {
		t.Errorf("piled up: %v", got)
	}
}

func TestScheduleNoCatchUp(t *testing.T) {
	w := newWorld(t)
	id := w.scheduled("Files", jobs.Daily, 0)
	v := w.ss.Get()
	v.CatchUp = false
	if err := w.ss.Put(v); err != nil {
		t.Fatal(err)
	}
	w.start()
	w.clock.set(at("2026-11-25", "09:00"))
	w.r.tick()
	if got := w.triggers(id); len(got) != 0 {
		t.Errorf("ran %v", got)
	}
	w.clock.set(at("2026-11-26", "03:00"))
	w.r.tick()
	if got := w.triggers(id); len(got) != 1 || got[0] != TriggerSchedule {
		t.Errorf("on time %v", got)
	}
}

func TestPause(t *testing.T) {
	w := newWorld(t)
	id := w.scheduled("Files", jobs.Daily, 0)
	w.start()
	if err := w.ss.Pause(); err != nil {
		t.Fatal(err)
	}
	w.clock.set(at("2026-11-23", "03:00"))
	w.r.tick()
	if got := w.triggers(id); len(got) != 0 {
		t.Errorf("ran while paused: %v", got)
	}
	if _, err := w.r.RunBackups([]string{id}, true); err != nil {
		t.Fatal(err)
	}
	if got := w.triggers(id); len(got) != 1 || got[0] != TriggerUser {
		t.Errorf("by hand %v", got)
	}
	w.clock.set(at("2026-11-23", "10:00"))
	if err := w.ss.Resume(); err != nil {
		t.Fatal(err)
	}
	w.r.tick()
	if got := w.triggers(id); len(got) != 2 || got[0] != TriggerMissed {
		t.Errorf("after resuming %v", got)
	}
	p, _ := w.r.Activity(Query{})
	kinds := map[string]bool{}
	for _, x := range p.Runs {
		kinds[x.Kind] = true
	}
	if !kinds[KindPause] || !kinds[KindResume] {
		t.Errorf("%v", jobsOf(p.Runs))
	}
}

func TestMissedAcrossRestart(t *testing.T) {
	w := newWorld(t)
	id := w.scheduled("Files", jobs.Daily, 0)
	w.start()
	if err := w.r.Close(context.Background(), Shutdown); err != nil {
		t.Fatal(err)
	}
	r2 := w.reopen()
	w.clock.set(at("2026-11-24", "08:00"))
	r2.Start()
	defer func() { _ = r2.Close(context.Background(), Shutdown) }()
	r2.settle()
	if p, _ := r2.Activity(Query{Job: id}); len(p.Runs) != 1 || p.Runs[0].Trigger != TriggerMissed || p.Runs[0].State != Done {
		t.Errorf("%+v", p.Runs)
	}
}

func TestCheckNext(t *testing.T) {
	for _, c := range []struct {
		freq, after, want string
	}{
		{"weekly", "2026-11-23 06:00", "2026-11-29 05:00"},
		{"monthly", "2026-11-23 06:00", "2026-12-06 05:00"},
		{"quarterly", "2026-11-23 06:00", "2027-01-03 05:00"},
		{"quarterly", "2027-01-03 05:00", "2027-04-04 05:00"},
	} {
		a, _ := time.Parse("2006-01-02 15:04", c.after)
		if got := checkNext(c.freq, a, time.UTC).Format("2006-01-02 15:04"); got != c.want {
			t.Errorf("%s after %s: %s, want %s", c.freq, c.after, got, c.want)
		}
	}
}

func TestTune(t *testing.T) {
	w := newWorld(t)
	w.start()
	if s := w.tuner.last(); s.UploadLimit != 0 || s.Priority != "normal" || s.Bin != "restic" {
		t.Errorf("at night %+v", s)
	}
	w.clock.set(at("2026-11-23", "12:00"))
	v := w.ss.Get()
	v.Cores = 2
	if err := w.ss.Put(v); err != nil {
		t.Fatal(err)
	}
	if s := w.tuner.last(); s.UploadLimit != 50*1_000_000/8/1024 || s.Cores != 2 {
		t.Errorf("by day %+v", s)
	}
}

// A clock that was ahead once doesn't keep the schedule waiting for it.
func TestScheduleClockPutBack(t *testing.T) {
	w := newWorld(t)
	id := w.scheduled("Files", jobs.Daily, 0)
	w.start()
	w.clock.set(at("2030-01-01", "12:00"))
	w.r.tick()
	n := len(w.triggers(id))
	w.clock.set(at("2026-11-23", "02:00"))
	w.r.tick()
	w.clock.set(at("2026-11-23", "03:00"))
	w.r.tick()
	if got := w.triggers(id); len(got) != n+1 {
		t.Errorf("%d runs before, then %v", n, got)
	}
}
