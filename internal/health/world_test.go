package health

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/restore"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/settings"
)

// world is the example server: a USB disk and Backblaze B2, three
// backups and a copy, as it stands at 06:40 on Wednesday 25 November
// 2026. It is every interface Health reads.
type world struct {
	dests   []dest.Destination
	backups []jobs.BackupView
	copies  []jobs.CopyView
	// live is the run going, then the queue; hist the finished runs,
	// newest first.
	live    []runner.Run
	hist    []runner.Run
	details map[string]runner.Details
	set     settings.Settings
	paused  time.Time
	array   array.State
	data    DataFolder
	left    []string
	docker  apps.Docker
	half    []restore.Unfinished
	// Backups up to expired are gone. forgotten are the apps the runner has.
	expired   time.Time
	forgotten []string
	stuck     map[string]string
}

func (w *world) List() []dest.Destination       { return w.dests }
func (w *world) ShowBackups() []jobs.BackupView { return w.backups }
func (w *world) ShowCopies() []jobs.CopyView    { return w.copies }
func (w *world) ListRuns() []runner.Run         { return w.live }
func (w *world) NextTidy() (time.Time, bool)    { return at(29, "05:00"), w.set.Tidy != "never" }
func (w *world) NextCheck() (time.Time, bool) {
	return time.Date(2026, 12, 6, 3, 10, 0, 0, time.UTC), true
}
func (w *world) Get() settings.Settings { return w.set }
func (w *world) Status() array.Status   { return array.Status{State: w.array} }
func (w *world) Why(string) string {
	return "Notes couldn't be started again: its port is taken. Start it on the Docker page."
}
func (w *world) Left() []string                            { return w.left }
func (w *world) Stuck() map[string]string                  { return w.stuck }
func (w *world) Title(id string) string                    { return strings.TrimPrefix(id, "container:") }
func (w *world) Half() []restore.Unfinished                { return w.half }
func (w *world) Advice(restore.Unfinished) string          { return "Restore it again." }
func (w *world) Docker() apps.Docker                       { return w.docker }
func (w *world) Details(id string) (runner.Details, error) { return w.details[id], nil }

func (w *world) RepairFrom(id string) string {
	for _, c := range w.copies {
		switch id {
		case c.ToID:
			return c.FromID
		case c.FromID:
			return c.ToID
		}
	}
	return ""
}

// Listed has the backups in the history, less those expired.
func (w *world) Listed(id string) ([]restic.Snapshot, time.Time) {
	var out []restic.Snapshot
	for _, r := range w.hist {
		if r.Kind == runner.KindBackup && r.DestinationID == id && good(r) && when(r).After(w.expired) {
			s := restic.Snapshot{Host: "tower-m3xe", Time: when(r), Tags: []string{jobs.BackupTag(r.JobID)}}
			for _, st := range r.Steps {
				s.Paths = append(s.Paths, st.Name)
			}
			out = append(out, s)
		}
	}
	return out, now
}
func (w *world) Forgotten() []string { return w.forgotten }

func (w *world) Paused() (time.Time, bool) { return w.paused, !w.paused.IsZero() }

var kinds = map[string][]string{
	"backups": {runner.KindBackup},
	"upkeep":  {runner.KindTidy, runner.KindCheck, runner.KindRepair},
}

// Activity is the runner's: the run going and those waiting, then the
// finished, newest first.
func (w *world) Activity(q runner.Query) (runner.Page, error) {
	var all []runner.Run
	for _, r := range w.live {
		if r.State == runner.Running || r.State == runner.Waiting {
			all = append(all, r)
		}
	}
	all = append(all, w.hist...)
	slices.SortStableFunc(all, func(a, b runner.Run) int { return cmp.Compare(when(b).UnixNano(), when(a).UnixNano()) })
	p := runner.Page{Runs: []runner.Run{}}
	for _, r := range all {
		if ks := kinds[q.Kind]; ks != nil && !slices.Contains(ks, r.Kind) || q.Job != "" && r.JobID != q.Job {
			continue
		}
		p.Runs = append(p.Runs, r)
	}
	return p, nil
}

// at is a time in November 2026, UTC, which is London's then.
func at(day int, hhmm string) time.Time {
	t, _ := time.Parse("15:04", hhmm)
	return time.Date(2026, 11, day, t.Hour(), t.Minute(), 0, 0, time.UTC)
}

var now = at(25, "06:40")

func ptr[T any](v T) *T { return &v }

func backupView(id, name, destID string, s jobs.Schedule, next time.Time, settings bool, appNames []string, fs ...jobs.Folder) jobs.BackupView {
	b := jobs.BackupView{
		Backup:  jobs.Backup{ID: id, Name: name, Settings: settings, DestinationID: destID, Schedule: s, Apps: []jobs.App{}, Since: at(24, "12:00")},
		Folders: fs, NextRun: ptr(next),
	}
	for _, a := range appNames {
		b.Apps = append(b.Apps, jobs.App{ID: a, Mode: jobs.ModeStop})
	}
	for _, f := range fs {
		b.Backup.Folders = append(b.Backup.Folders, f.Path)
	}
	return b
}

func share(name string) jobs.Folder {
	return jobs.Folder{Path: "/mnt/user/" + name, Kind: "share", Label: name}
}

func home(login string) jobs.Folder {
	return jobs.Folder{Path: "/mnt/user/homes/" + login, Kind: "folder", Label: "homes › " + login}
}

var appNames = []string{"jellyfin", "immich", "homeassistant", "paperless", "vaultwarden"}

var destNames = map[string]string{"usb": "USB disk", "b2": "Backblaze B2"}

// steps are a backup's sources, each in state.
func steps(b jobs.BackupView, state string) []runner.Step {
	var out []runner.Step
	if b.Settings {
		out = append(out, runner.Step{Kind: runner.StepSettings, Name: "system", State: state})
	}
	for _, a := range b.Apps {
		out = append(out, runner.Step{Kind: runner.StepApp, Name: a.ID, Mode: a.Mode, State: state})
	}
	for _, f := range b.Folders {
		out = append(out, runner.Step{Kind: runner.StepFolder, Name: f.Path, Label: f.Label, State: state})
	}
	return out
}

func finished(id, kind string, start time.Time, minutes int) runner.Run {
	end := start.Add(time.Duration(minutes) * time.Minute)
	return runner.Run{ID: id, Kind: kind, State: runner.Done, Trigger: runner.TriggerSchedule, Queued: start, Started: ptr(start), Finished: &end}
}

func (w *world) backupRun(id, backupID string, start time.Time, minutes int) runner.Run {
	b, _ := (&look{backups: w.backups}).backup(backupID)
	r := finished(id, runner.KindBackup, start, minutes)
	r.JobID, r.JobName, r.DestinationID, r.DestinationName, r.Steps = b.ID, b.Name, b.DestinationID, destNames[b.DestinationID], steps(b, runner.Done)
	return r
}

func copyRun(id string, start time.Time, minutes int) runner.Run {
	r := finished(id, runner.KindCopy, start, minutes)
	r.Trigger, r.JobID, r.FromID, r.FromName, r.DestinationID, r.DestinationName = runner.TriggerAfter, "usb-b2", "usb", "USB disk", "b2", "Backblaze B2"
	return r
}

func upkeepRun(id, kind, destID string, start time.Time, minutes int) runner.Run {
	r := finished(id, kind, start, minutes)
	r.DestinationID, r.DestinationName = destID, destNames[destID]
	return r
}

// waiting is r queued at t and waiting to start, as the runner keeps it.
func waiting(r runner.Run, t time.Time, detail string) runner.Run {
	r.State, r.Queued, r.Started, r.Finished, r.Detail, r.Steps = runner.Waiting, t, nil, nil, detail, nil
	return r
}

func newWorld() *world {
	w := &world{
		dests: []dest.Destination{
			{
				ID: "usb", Name: "USB disk", Kind: dest.Disk, State: dest.Ready,
				Disk: &dest.DiskDetails{Place: "/mnt/disks/wd-elements", Folder: "backups", USB: true},
				Figures: dest.Figures{
					Stored: ptr(int64(14_050_000_000_000)), Held: 17, LastBackup: ptr(at(25, "03:04")),
					LastCheck: &dest.Check{At: at(22, "04:23"), Outcome: "ok", Percent: 5, Read: 700e9},
				},
			},
			{
				ID: "b2", Name: "Backblaze B2", Kind: dest.S3, State: dest.Ready, S3: &dest.S3Details{Provider: "b2"},
				Figures: dest.Figures{
					Stored: ptr(int64(1_360_000_000_000)), Held: 26, LastBackup: ptr(at(25, "03:44")), TidyDownload: ptr(int64(3e9)),
					LastCheck: &dest.Check{At: at(22, "05:00"), Outcome: "ok", Percent: 5, Read: 68e9},
				},
			},
		},
		backups: []jobs.BackupView{
			backupView("this-server", "This server", "usb", jobs.Schedule{Frequency: jobs.Daily, Time: "03:00"}, at(26, "03:00"), true, appNames),
			backupView("documents-and-photos", "Documents and photos", "b2", jobs.Schedule{Frequency: jobs.Daily, Time: "03:30"}, at(26, "03:30"), false, nil,
				share("Documents"), share("Photos"), home("kim"), home("sam"), home("anna")),
			backupView("films-and-music", "Films and music", "usb", jobs.Schedule{Frequency: jobs.Weekly, Day: "sunday", Time: "05:00"}, at(29, "05:00"), false, nil,
				share("Films"), share("Music")),
		},
		copies: []jobs.CopyView{{
			Copy:    jobs.Copy{ID: "usb-b2", FromID: "usb", ToID: "b2", BackupIDs: []string{"this-server"}, When: jobs.When{Mode: jobs.ModeAfter}},
			Carries: []string{"this-server"}, State: "up_to_date", UpTo: ptr(at(25, "03:04")),
		}},
		details: map[string]runner.Details{},
		set:     settings.Defaults(),
		array:   array.Started,
		data:    DataFolder{Path: "/mnt/cache/system/unrest", State: DataReady, Pool: "cache"},
		docker:  apps.Docker{State: apps.On},
	}
	w.hist = []runner.Run{
		w.backupRun("t-d", "documents-and-photos", at(25, "03:30"), 14),
		copyRun("t-c", at(25, "03:04"), 2),
		w.backupRun("t-s", "this-server", at(25, "03:00"), 4),
		w.backupRun("y-d", "documents-and-photos", at(24, "03:30"), 11),
		copyRun("y-c", at(24, "03:04"), 1),
		w.backupRun("y-s", "this-server", at(24, "03:00"), 4),
		w.backupRun("m-d", "documents-and-photos", at(23, "03:30"), 18),
		copyRun("m-c", at(23, "03:05"), 2),
		w.backupRun("m-s", "this-server", at(23, "03:00"), 5),
		upkeepRun("s-t1", runner.KindTidy, "usb", at(22, "05:30"), 3),
		w.backupRun("s-f", "films-and-music", at(22, "05:00"), 22),
		upkeepRun("s-t2", runner.KindTidy, "b2", at(22, "05:00"), 4),
		upkeepRun("s-k2", runner.KindCheck, "b2", at(22, "03:45"), 75),
		w.backupRun("s-d", "documents-and-photos", at(22, "03:30"), 9),
		upkeepRun("s-k1", runner.KindCheck, "usb", at(22, "03:10"), 73),
		copyRun("s-c", at(22, "03:04"), 1),
		w.backupRun("s-s", "this-server", at(22, "03:00"), 4),
	}
	return w
}

func (w *world) dest(id string) *dest.Destination {
	return &w.dests[slices.IndexFunc(w.dests, func(d dest.Destination) bool { return d.ID == id })]
}

func (w *world) run(id string) *runner.Run {
	return &w.hist[slices.IndexFunc(w.hist, func(r runner.Run) bool { return r.ID == id })]
}

// take moves the finished runs with ids out of the history.
func (w *world) take(ids ...string) []runner.Run {
	var out []runner.Run
	w.hist = slices.DeleteFunc(w.hist, func(r runner.Run) bool {
		if slices.Contains(ids, r.ID) {
			out = append(out, r)
			return true
		}
		return false
	})
	return out
}

// fail has run id fail with detail a second after it started.
func (w *world) fail(id, detail string) {
	r := w.run(id)
	end := r.Started.Add(time.Second)
	r.State, r.Detail, r.Finished = runner.Failed, detail, &end
}
