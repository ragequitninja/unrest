package health

import (
	"slices"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/settings"
)

// look is everything the Status is worked out from, read once.
type look struct {
	clock
	host    string
	runs    Runs
	rest    Restores
	dests   []dest.Destination
	backups []jobs.BackupView
	copies  []jobs.CopyView
	live    []runner.Run
	set     settings.Settings
	// paused is since when, if it is.
	paused time.Time
	array  array.Status
	docker apps.Docker
	data   DataFolder
	lost   string
	apps   Apps
	// uploaded is Options.Uploaded as last asked.
	uploaded bool
	// jobRuns are each backup's newest runs, as Activity first gives them.
	jobRuns map[string][]runner.Run
}

func (h *Health) look() *look {
	l := &look{
		clock: clock{now: h.o.Now(), loc: h.o.Zone()},
		host:  h.o.Host, runs: h.o.Runs, rest: h.o.Restores, dests: h.o.Destinations.List(), backups: h.o.Jobs.ShowBackups(), copies: h.o.Jobs.ShowCopies(),
		live: h.o.Runs.ListRuns(), set: h.o.Settings.Get(), array: h.o.Array.Status(), docker: h.o.Apps.Docker(),
		data: h.o.DataFolder(), lost: h.o.Lost, apps: h.o.Apps, jobRuns: map[string][]runner.Run{},
	}
	if at, ok := h.o.Settings.Paused(); ok {
		l.paused = at
	}
	if l.data.State == DataStopped && l.array.State == array.Started {
		// It says so for a while after the event.
		l.array.State = array.Stopping
	}
	h.mu.Lock()
	l.uploaded = h.uploaded
	h.mu.Unlock()
	return l
}

// page is the most runs one Activity call gives.
const page = 100

// history calls f with the runs q picks, newest first, until f returns
// false.
func (l *look) history(q runner.Query, f func(runner.Run) bool) {
	q.Limit = page
	for {
		p, err := l.runs.Activity(q)
		if err != nil {
			return
		}
		for _, r := range p.Runs {
			if !f(r) {
				return
			}
		}
		if p.Next == "" {
			return
		}
		q.Before = p.Next
	}
}

// find is the newest run of a backup that ok picks.
func (l *look) find(backupID string, ok func(runner.Run) bool) (runner.Run, bool) {
	first, cached := l.jobRuns[backupID]
	if !cached {
		p, _ := l.runs.Activity(runner.Query{Kind: "backups", Job: backupID, Limit: page})
		first = p.Runs
		l.jobRuns[backupID] = first
	}
	if i := slices.IndexFunc(first, ok); i >= 0 {
		return first[i], true
	}
	if len(first) < page {
		return runner.Run{}, false
	}
	var found runner.Run
	var got bool
	l.history(runner.Query{Kind: "backups", Job: backupID}, func(r runner.Run) bool {
		found, got = r, ok(r)
		return !got
	})
	return found, got
}

func (l *look) lastFinished(backupID string) (runner.Run, bool) {
	return l.find(backupID, func(r runner.Run) bool { return r.Finished != nil })
}

func good(r runner.Run) bool { return r.State == runner.Done || r.State == runner.Warnings }

func (l *look) lastGood(backupID string) (runner.Run, bool) {
	return l.find(backupID, good)
}

// keptBefore reports whether a destination holds, as last listed, a backup made
// before run r of the folder or app that p is in.
func (l *look) keptBefore(r runner.Run, p string) bool {
	snaps, _ := l.runs.Listed(r.DestinationID)
	return slices.ContainsFunc(snaps, func(s restic.Snapshot) bool {
		return s.Host == l.host && slices.Contains(s.Tags, jobs.BackupTag(r.JobID)) && s.Time.Before(when(r).Truncate(time.Second)) &&
			slices.ContainsFunc(s.Paths, func(root string) bool { return within(p, root) })
	})
}

// troubleSince is when the runs to or from a destination started failing
// or waiting, since the last that worked; zero when none did.
func (l *look) troubleSince(destID string) time.Time {
	var since time.Time
	l.history(runner.Query{}, func(r runner.Run) bool {
		if r.DestinationID != destID && r.FromID != destID {
			return true
		}
		switch r.State {
		case runner.Done, runner.Warnings:
			return false
		case runner.Failed, runner.Waiting:
			since = when(r)
		}
		return true
	})
	return since
}

// lastCheckRun is the newest check of a destination.
func (l *look) lastCheckRun(destID string) (runner.Run, bool) {
	var found runner.Run
	var got bool
	l.history(runner.Query{Kind: "upkeep"}, func(r runner.Run) bool {
		got = r.Kind == runner.KindCheck && r.DestinationID == destID
		found = r
		return !got
	})
	return found, got
}

// confirmed are the destinations in use: their recovery key is saved.
func (l *look) confirmed() []dest.Destination {
	var out []dest.Destination
	for _, d := range l.dests {
		if d.State != dest.NotConfirmed {
			out = append(out, d)
		}
	}
	return out
}

func (l *look) dest(id string) (dest.Destination, bool) {
	i := slices.IndexFunc(l.dests, func(d dest.Destination) bool { return d.ID == id })
	if i < 0 {
		return dest.Destination{}, false
	}
	return l.dests[i], true
}

func (l *look) destName(id string) string {
	if d, ok := l.dest(id); ok {
		return d.Name
	}
	return id
}

func (l *look) backup(id string) (jobs.BackupView, bool) {
	i := slices.IndexFunc(l.backups, func(b jobs.BackupView) bool { return b.ID == id })
	if i < 0 {
		return jobs.BackupView{}, false
	}
	return l.backups[i], true
}

func (l *look) backupNames(ids []string) []string {
	var out []string
	for _, id := range ids {
		if b, ok := l.backup(id); ok {
			out = append(out, b.Name)
		}
	}
	return out
}

func names(bs []jobs.BackupView) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Name)
	}
	return out
}

// runnable are the backups that run: they include something and go
// somewhere.
func (l *look) runnable() []jobs.BackupView {
	var out []jobs.BackupView
	for _, b := range l.backups {
		if b.NotRunning == "" {
			out = append(out, b)
		}
	}
	return out
}

func (l *look) backupsTo(destID string) []jobs.BackupView {
	var out []jobs.BackupView
	for _, b := range l.runnable() {
		if b.DestinationID == destID {
			out = append(out, b)
		}
	}
	return out
}

// fine are the names of the other backups whose last run worked.
func (l *look) fine(backupID string) []string {
	var out []string
	for _, b := range l.runnable() {
		if b.ID == backupID {
			continue
		}
		if r, ok := l.lastFinished(b.ID); ok && good(r) {
			out = append(out, b.Name)
		}
	}
	return out
}

func (l *look) running() *runner.Run {
	for i, r := range l.live {
		if r.State == runner.Running {
			return &l.live[i]
		}
	}
	return nil
}

// waiting is a backup's run that waits to start.
func (l *look) waiting(backupID string) (runner.Run, bool) {
	i := slices.IndexFunc(l.live, func(r runner.Run) bool {
		return r.State == runner.Waiting && r.Kind == runner.KindBackup && r.JobID == backupID
	})
	if i < 0 {
		return runner.Run{}, false
	}
	return l.live[i], true
}

// lastBackup is the newest backup or copy any destination received.
func (l *look) lastBackup() time.Time {
	var t time.Time
	for _, d := range l.confirmed() {
		if d.LastBackup != nil && d.LastBackup.After(t) {
			t = *d.LastBackup
		}
	}
	return t
}

// copyName is a copy's name, or its two ends.
func (l *look) copyName(c jobs.CopyView) string {
	if c.Name != "" {
		return c.Name
	}
	return l.destName(c.FromID) + " to " + l.destName(c.ToID)
}
