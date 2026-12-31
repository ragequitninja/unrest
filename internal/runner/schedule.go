package runner

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/settings"
)

// slack is how late a job may start and still be on time; later, it was
// missed, and runs only when missed runs do.
const slack = 10 * time.Minute

// look is the longest the schedule sleeps. A job made or moved wakes it;
// this is for the clock being set, so a job still starts within slack.
const look = slack

// checkAt is when checks are due on the server's clock, after the night's
// backups.
const checkAt = "05:00"

// timed is something the schedule runs: a backup, a copy with a schedule
// of its own, the tidy-ups or the checks.
type timed struct {
	key  string
	of   string
	next func(after time.Time) time.Time
	due  func(trigger string)
}

func (r *Runner) timed() []timed {
	set := r.Settings.Get()
	loc := r.loc()
	var out []timed
	for _, b := range r.Jobs.Backups() {
		if !b.Runs() {
			continue
		}
		out = append(out, timed{
			key: "backup:" + b.ID, of: fmt.Sprint(b.Schedule),
			next: func(t time.Time) time.Time { return b.Schedule.Next(t, loc) },
			due:  func(trigger string) { r.backups([]string{b.ID}, true, trigger) },
		})
	}
	for _, c := range r.Jobs.Copies() {
		if c.When.Mode != jobs.ModeSchedule {
			continue
		}
		out = append(out, timed{
			key: "copy:" + c.ID, of: fmt.Sprint(c.When.Schedule),
			next: func(t time.Time) time.Time { return c.When.Schedule.Next(t, loc) },
			due:  func(trigger string) { r.enqueue(r.copySpec(c.ID, trigger), false) },
		})
	}
	if set.Tidy != "never" {
		tidy := tidySchedule(set)
		out = append(out, timed{
			key: "tidy", of: fmt.Sprint(tidy),
			next: func(t time.Time) time.Time { return tidy.Next(t, loc) },
			due:  func(trigger string) { r.tidyAll(trigger) },
		})
	}
	if set.Check != "never" {
		out = append(out, timed{
			key: "check", of: set.Check,
			next: func(t time.Time) time.Time { return checkNext(set.Check, t, loc) },
			due:  func(trigger string) { r.checkAll(trigger) },
		})
	}
	return out
}

// tick queues what is due, and returns when to look again. A job counts
// from when it was first seen, or its schedule last changed, so one made
// today doesn't run for this morning. While paused nothing is queued and
// nothing counts as done, so what fell due runs on resuming, as missed.
func (r *Runner) tick() time.Time {
	// One tick at a time, so one woken early waits for what another queues.
	r.ticking.Lock()
	defer r.ticking.Unlock()
	now := r.now()
	_, paused := r.Settings.Paused()
	catchUp := r.Settings.Get().CatchUp
	ts := r.timed()
	kept := map[string]bool{}
	for _, b := range r.Jobs.Backups() {
		kept[b.ID] = true
	}
	next := now.Add(look)
	var due []func()
	r.mu.Lock()
	seen := map[string]bool{}
	for _, t := range ts {
		seen[t.key] = true
		s, ok := r.st.Since[t.key]
		// Counted from a time to come once a clock set wrong is put right.
		if !ok || s.Of != t.of || s.At.After(now.Add(slack)) {
			s = since{At: now.UTC(), Of: t.of}
			r.st.Since[t.key] = s
		}
		at := t.next(s.At)
		if at.IsZero() {
			continue
		}
		if at.After(now) {
			if at.Before(next) {
				next = at
			}
			continue
		}
		if paused {
			continue
		}
		r.st.Since[t.key] = since{At: now.UTC(), Of: t.of}
		trigger := TriggerSchedule
		if now.Sub(at) > slack {
			if !catchUp {
				continue
			}
			trigger = TriggerMissed
			if !r.Down.IsZero() && at.After(r.Down) {
				trigger = TriggerArray
			}
		}
		due = append(due, func() { t.due(trigger) })
	}
	for k := range r.st.Since {
		if !seen[k] {
			delete(r.st.Since, k)
		}
	}
	maps.DeleteFunc(r.st.Pools, func(id string, _ map[string][]string) bool { return !kept[id] })
	maps.DeleteFunc(r.st.Without, func(id string, _ []string) bool { return !kept[id] })
	for id := range r.st.Read {
		if !seen["backup:"+id] {
			delete(r.st.Read, id)
		}
	}
	r.saveUpkeep()
	r.mu.Unlock()
	for _, f := range due {
		f()
	}
	return next
}

func (r *Runner) loop(ctx context.Context, next time.Time) {
	for {
		t := time.NewTimer(max(next.Sub(r.now()), 0))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-r.wake:
			t.Stop()
		}
		next = r.tick()
	}
}

func tidySchedule(s settings.Settings) jobs.Schedule {
	return jobs.Schedule{Frequency: s.Tidy, Day: s.TidyDay, Time: s.TidyTime}
}

// checkNext is when checks are next due after the instant after: weekly on
// Sundays; monthly on the first Sunday; quarterly on the first Sunday of
// January, April, July and October.
func checkNext(freq string, after time.Time, loc *time.Location) time.Time {
	sunday := jobs.Schedule{Frequency: jobs.Weekly, Day: "sunday", Time: checkAt}
	t := sunday.Next(after, loc)
	for freq != "weekly" {
		l := t.In(loc)
		if l.Day() <= 7 && (freq != "quarterly" || l.Month()%3 == 1) {
			break
		}
		t = sunday.Next(t, loc)
	}
	return t
}

// NextTidy is when the destinations are next tidied up; ok is false when
// they never are.
func (r *Runner) NextTidy() (at time.Time, ok bool) {
	set := r.Settings.Get()
	if set.Tidy == "never" {
		return time.Time{}, false
	}
	s := tidySchedule(set)
	return r.nextOf("tidy", fmt.Sprint(s), s.Next), true
}

// NextCheck is when the destinations are next checked; ok is false when
// they never are.
func (r *Runner) NextCheck() (at time.Time, ok bool) {
	set := r.Settings.Get()
	if set.Check == "never" {
		return time.Time{}, false
	}
	return r.nextOf("check", set.Check, func(t time.Time, loc *time.Location) time.Time {
		return checkNext(set.Check, t, loc)
	}), true
}

func (r *Runner) nextOf(key, of string, next func(time.Time, *time.Location) time.Time) time.Time {
	r.mu.Lock()
	s, ok := r.st.Since[key]
	r.mu.Unlock()
	from := r.now()
	if ok && s.Of == of {
		from = s.At
	}
	return next(from, r.loc()).UTC()
}

// RunBackups queues the backups in the order given, each followed, with
// copies, by the copies that run after it.
func (r *Runner) RunBackups(ids []string, copies bool) ([]Run, error) {
	if len(ids) == 0 {
		return nil, refuse.Invalid("Choose the backups to run.")
	}
	if err := r.off(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		b, ok := r.Jobs.Backup(id)
		switch {
		case !ok:
			return nil, refuse.Missing("There is no backup " + id + ".")
		case b.DestinationID == "":
			return nil, refuse.Conflict(b.Name + " goes nowhere yet, so it can't run.")
		case !b.Runs():
			return nil, refuse.Conflict(b.Name + " includes nothing yet.")
		}
	}
	return r.backups(ids, copies, TriggerUser), nil
}

func (r *Runner) backups(ids []string, copies bool, trigger string) []Run {
	var out []Run
	add := func(x Run) {
		if !slices.ContainsFunc(out, func(o Run) bool { return o.ID == x.ID }) {
			out = append(out, x)
		}
	}
	for _, id := range ids {
		add(r.enqueue(r.backupSpec(id, trigger), false))
		b, ok := r.Jobs.Backup(id)
		if !copies || !ok {
			continue
		}
		r.mu.Lock()
		cs := r.copiesAfter(b)
		r.mu.Unlock()
		for _, c := range cs {
			add(c)
		}
	}
	return out
}

// RunCopy queues a copy.
func (r *Runner) RunCopy(id string) (Run, error) {
	if err := r.off(); err != nil {
		return Run{}, err
	}
	c, ok := r.Jobs.Copy(id)
	if !ok {
		return Run{}, refuse.Missing("There is no copy " + id + ".")
	}
	if err := r.Dest.CanCopy(c.FromID, c.ToID); err != nil {
		return Run{}, err
	}
	return r.enqueue(r.copySpec(id, TriggerUser), false), nil
}

// Tidy queues a tidy-up of each destination.
func (r *Runner) Tidy() ([]Run, error) {
	if err := r.off(); err != nil {
		return nil, err
	}
	return r.tidyAll(TriggerUser), nil
}

// Check queues a check of a destination.
func (r *Runner) Check(destID string) (Run, error) {
	if err := r.off(); err != nil {
		return Run{}, err
	}
	if _, err := r.Dest.Repo(destID); err != nil {
		return Run{}, err
	}
	return r.enqueue(r.checkSpec(destID, TriggerUser), false), nil
}

// confirmed are the destinations runs may use.
func (r *Runner) confirmed() []string {
	var out []string
	for _, d := range r.Dest.List() {
		if d.KeySaved != nil {
			out = append(out, d.ID)
		}
	}
	return out
}

func (r *Runner) tidyAll(trigger string) []Run {
	out := []Run{}
	for _, id := range r.confirmed() {
		out = append(out, r.enqueue(r.tidySpec(id, trigger), false))
	}
	return out
}

func (r *Runner) checkAll(trigger string) {
	for _, id := range r.confirmed() {
		r.enqueue(r.checkSpec(id, trigger), false)
	}
}

// respec rebuilds the spec of one of the runner's own runs from its key.
func (r *Runner) respec(kind, key, trigger string) (Spec, bool) {
	k, id, _ := strings.Cut(key, ":")
	if k != kind || id == "" {
		return Spec{}, false
	}
	switch kind {
	case KindBackup:
		return r.backupSpec(id, trigger), true
	case KindCopy:
		return r.copySpec(id, trigger), true
	case KindTidy:
		return r.tidySpec(id, trigger), true
	case KindCheck:
		return r.checkSpec(id, trigger), true
	case KindRepair:
		to, from, _ := strings.Cut(id, ":")
		from, drop := strings.CutSuffix(from, ":empty")
		return r.repairSpec(to, from, drop), true
	}
	return Spec{}, false
}
