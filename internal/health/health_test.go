package health

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/restore"
	"github.com/ragequitninja/unrest/internal/runner"
)

type notes struct {
	mu   sync.Mutex
	open map[string]string
	log  []string
}

func (n *notes) Raise(_ context.Context, key, severity, title, body string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.open[key] = severity + " " + title + ": " + body
	n.log = append(n.log, "raise "+key)
	return nil
}

func (n *notes) Resolve(_ context.Context, key string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.open, key)
	n.log = append(n.log, "resolve "+key)
	return nil
}

func newHealth(t *testing.T, w *world, dir string) (*Health, *notes, *repotest.Store) {
	t.Helper()
	n := &notes{open: map[string]string{}}
	db := repotest.Open(t, dir)
	h, err := New(Options{
		Destinations: w, Jobs: w, Runs: w, Settings: w, Array: w, Apps: w, Restores: w,
		DataFolder: func() DataFolder { return w.data }, Uploaded: func(context.Context) bool { return false },
		Server: "Tower", Host: "tower-m3xe", TimeZone: func() string { return "Europe/London" }, Version: "2026.12.29",
		Notifier: n, Feed: db.Feed, Repo: db.Repo,
		ResticVersion: "0.20.0", Cores: 8,
		Now: func() time.Time { return now }, Zone: func() *time.Location { return time.UTC },
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, n, db
}

// The scenarios are those the page was drawn for, each with the answer it
// draws, word for word.
var scenarios = []struct {
	name   string
	change func(w *world)
	state  string
	title  string
	text   string
	next   []string
	items  []Attention
}{
	{name: "well", state: OK, next: []string{"this-server", "documents-and-photos"}},
	{
		name: "setup", state: NotSetUp,
		change: func(w *world) { w.dests, w.backups, w.copies, w.hist = nil, nil, nil, nil },
	},
	{
		name: "running", state: Running, next: []string{"this-server", "documents-and-photos"},
		change: func(w *world) {
			r := w.backupRun("now", "this-server", at(25, "06:31"), 0)
			r.State, r.Trigger, r.Finished = runner.Running, runner.TriggerUser, nil
			w.live = []runner.Run{r}
		},
	},
	{
		name: "copying", state: Running, next: []string{"this-server", "documents-and-photos"},
		change: func(w *world) {
			r := copyRun("now", at(25, "06:31"), 0)
			r.State, r.Finished = runner.Running, nil
			w.live = []runner.Run{r}
		},
	},
	{
		name: "restoring", state: Running, next: []string{"this-server", "documents-and-photos"},
		change: func(w *world) {
			r := upkeepRun("now", runner.KindRestore, "b2", at(25, "06:36"), 0)
			r.State, r.Finished = runner.Running, nil
			w.live = []runner.Run{r}
		},
	},
	{
		name: "failed", state: "failed", next: []string{"this-server", "documents-and-photos"},
		title: "Documents and photos failed last night",
		text:  "It couldn't reach Backblaze B2 at 03:30: this server had no internet connection then. This server and Films and music are fine.",
		change: func(w *world) {
			w.fail("t-d", "Couldn't connect to Backblaze B2: this server had no internet connection.")
			w.dest("b2").State, w.dest("b2").Problem = dest.Unreachable, "this server had no internet connection"
		},
		items: []Attention{{
			ID: "backup.failed:documents-and-photos", Kind: "run_failed", Tone: "failed", Title: "Documents and photos couldn't reach Backblaze B2",
			Text:  "At 03:30 this server had no internet connection. It is tried again tonight at 03:30, or you can try now.",
			Since: at(25, "03:30"), Subject: Subject{Kind: "backup", ID: "documents-and-photos"}, Actions: []string{"retry", "show_run"}, RunID: "t-d",
		}},
	},
	{
		name: "behind", state: "failed", next: []string{"this-server", "documents-and-photos"},
		title: "Backblaze B2 is 3 backups behind USB disk",
		text:  "Backblaze B2 has refused the access key since Monday. This server is backed up to the USB disk every night as usual; its copies wait. Documents and photos hasn't backed up since Sunday.",
		change: func(w *world) {
			b2 := w.dest("b2")
			b2.State, b2.Problem, b2.LastBackup = dest.Unreachable, "the access key was refused", ptr(at(22, "03:39"))
			const why = "Couldn't connect to Backblaze B2: the access key was refused."
			for _, id := range []string{"t-d", "y-d", "m-d"} {
				w.fail(id, why)
			}
			c := w.take("t-c", "y-c", "m-c")
			w.live = []runner.Run{waiting(c[2], at(23, "03:04"), why+" The backups on USB disk stay as they are; it tries again on its next run.")}
			w.copies[0].State, w.copies[0].Waiting, w.copies[0].Problem = "behind", 3, w.live[0].Detail
		},
		items: []Attention{{
			ID: "backup.unreachable:b2", Kind: "destination_unreachable", Tone: "failed", Title: "Backblaze B2 refused the access key",
			Text:  "The key may have been deleted or changed in your Backblaze account. 3 backups of This server wait on the USB disk to be copied there, and Documents and photos can't back up. Nothing on the USB disk is affected.",
			Since: at(23, "03:04"), Subject: Subject{Kind: "destination", ID: "b2"}, Actions: []string{"update_key", "show_copy"}, CopyID: "usb-b2",
		}},
	},
	{
		name: "warnings", state: "attention", next: []string{"this-server", "documents-and-photos"},
		title: "Documents and photos left out 3 files last night",
		text:  "They couldn't be read. Everything else is backed up, and the other backups ran as usual.",
		change: func(w *world) {
			r := w.run("t-d")
			r.State, r.Unreadable, r.Detail = runner.Warnings, 3, "3 files couldn't be read."
			w.details["t-d"] = runner.Details{Run: *r}
			d := w.details["t-d"]
			d.UnreadableFiles = []runner.UnreadableFile{
				{Path: "/mnt/user/homes/kim/.local/share/keyrings/login.keyring"},
				{Path: "/mnt/user/homes/kim/Projects/garden-plan/plan.kra~"},
				{Path: "/mnt/user/Documents/Scans/scan-0412.pdf"},
			}
			w.details["t-d"] = d
		},
		items: []Attention{{
			ID: "backup.unreadable:documents-and-photos", Kind: "files_unreadable", Tone: "attention", Title: "3 files couldn't be read",
			Text:  "In Documents and photos: two in homes › kim, one in Documents. They're left out of last night's backup; the backups before it are still kept.",
			Since: at(25, "03:44"), Subject: Subject{Kind: "backup", ID: "documents-and-photos"}, Actions: []string{"show_files"}, RunID: "t-d",
		}},
	},
	{
		name: "never", state: "failed", next: []string{"this-server", "documents-and-photos"},
		title: "Documents and photos has never backed up",
		text:  "It was set up on Friday 20 November, and warnings start after 3 days.",
		change: func(w *world) {
			w.take("t-d", "y-d", "m-d", "s-d")
			w.backups[1].Since = at(20, "12:00")
		},
		items: []Attention{{
			ID: "backup.nothing:documents-and-photos", Kind: "nothing_backed_up", Tone: "failed", Title: "Documents and photos has never backed up",
			Text:  "It was set up on Friday 20 November, and warnings start after 3 days.",
			Since: at(24, "03:30"), Subject: Subject{Kind: "backup", ID: "documents-and-photos"}, Actions: []string{"retry"},
		}},
	},
	{
		name: "half restored", state: "failed", next: []string{"this-server", "documents-and-photos"},
		title: "Immich is half restored",
		text:  "Its restore was cut short yesterday at 18:20. Restore it again.",
		change: func(w *world) {
			w.half = []restore.Unfinished{{RunID: "r1", App: "immich", Title: "Immich", At: at(24, "18:20")}}
		},
		items: []Attention{{
			ID: "backup.restore:immich", Kind: "run_failed", Tone: "failed", Title: "Immich is half restored",
			Text:  "Its restore was cut short yesterday at 18:20. Restore it again.",
			Since: at(24, "18:20"), Subject: Subject{Kind: "app", ID: "immich"}, Actions: []string{}, RunID: "r1",
		}},
	},
	{
		name: "container not made again", state: "failed", next: []string{"this-server", "documents-and-photos"},
		title: "Immich's container wasn't made again",
		text:  "Restore it again.",
		change: func(w *world) {
			w.half = []restore.Unfinished{{RunID: "r1", App: "immich", Title: "Immich", At: at(24, "18:20"), Back: true, Left: true}}
		},
		items: []Attention{{
			ID: "backup.restore:immich", Kind: "run_failed", Tone: "failed", Title: "Immich's container wasn't made again",
			Text: "Restore it again.", Since: at(24, "18:20"), Subject: Subject{Kind: "app", ID: "immich"}, Actions: []string{"open_docker"}, RunID: "r1",
		}},
	},
	{
		name: "gone", state: "attention", next: []string{"this-server", "documents-and-photos"},
		title: "Documents and photos finished with warnings last night",
		text:  "Photos was left out: it isn't there any more.",
		change: func(w *world) {
			r := w.run("t-d")
			r.State, r.Detail = runner.Warnings, "Photos was left out: it isn't there any more."
		},
		items: []Attention{{
			ID: "backup.warnings:documents-and-photos", Kind: "run_failed", Tone: "attention", Title: "Documents and photos finished with warnings",
			Text:  "Photos was left out: it isn't there any more.",
			Since: at(25, "03:30"), Subject: Subject{Kind: "backup", ID: "documents-and-photos"}, Actions: []string{"show_run", "retry"}, RunID: "t-d",
		}},
	},
	{
		name: "array stopped", state: "attention",
		title: "The array is stopped", text: "Backups and copies run once it is started.",
		change: func(w *world) { arrayDown(w) },
		items: []Attention{{
			ID: "backup.array", Kind: "array_stopped", Tone: "attention", Title: "The array is stopped",
			Text:  "Backups and copies run once it is started.",
			Since: now, Subject: Subject{Kind: "array"}, Actions: []string{"open_main"},
		}},
	},
	{
		name: "data folder missing", state: "failed",
		title: "The history of runs isn't there",
		text:  "Nothing is backed up until it is. Its folder is /mnt/cache/system/unrest, on a pool or in a share that is gone. Bring that back, or choose another data folder in Settings.",
		change: func(w *world) {
			arrayDown(w)
			w.array, w.data.State = array.Started, DataMissing
		},
		items: []Attention{{
			ID: "backup.data", Kind: "data_folder", Tone: "failed", Title: "The history of runs isn't there",
			Text:  "Nothing is backed up until it is. Its folder is /mnt/cache/system/unrest, on a pool or in a share that is gone. Bring that back, or choose another data folder in Settings.",
			Since: now, Subject: Subject{Kind: "settings"}, Actions: []string{"open_settings", "open_main"},
		}},
	},
	{
		name: "stale", state: "failed",
		title: "Nothing backed up for 9 days",
		text:  "All backups and copies were paused on Monday 16 November, in Settings. The last ones are from that night.",
		change: func(w *world) {
			w.paused = time.Date(2026, 11, 16, 9, 12, 0, 0, time.UTC)
			for i := range w.dests {
				w.dests[i].LastBackup = ptr(at(16, "03:44"))
			}
		},
		items: []Attention{{
			ID: "backup.nothing", Kind: "nothing_backed_up", Tone: "failed", Title: "Backups are paused",
			Text:  "Paused on Monday 16 November. Nothing has been backed up or copied since, and warnings start after 3 days.",
			Since: time.Date(2026, 11, 19, 9, 12, 0, 0, time.UTC), Subject: Subject{Kind: "settings"}, Actions: []string{"resume", "backup_now"},
		}},
	},
	{
		name: "damage", state: "failed", next: []string{"this-server", "documents-and-photos"},
		title: "A check found damage on Backblaze B2",
		text:  "It affects 6 files in older copies of This server. Last night's backups are fine, and the USB disk has the originals.",
		change: func(w *world) {
			w.dest("b2").LastCheck = &dest.Check{At: at(22, "05:00"), Outcome: "damage", Percent: 5, Read: 68e9, Damaged: 2}
			r := w.run("s-k2")
			r.State, r.Damaged = runner.Failed, 2
			d := runner.Details{Run: *r}
			for _, n := range []int{9, 4, 3, 2, 1, 1} {
				d.DamagedFiles = append(d.DamagedFiles, runner.DamagedFile{BackupName: "This server", Count: n, Last: ptr(at(22, "03:00"))})
			}
			w.details["s-k2"] = d
		},
		items: []Attention{{
			ID: "backup.damage:b2", Kind: "damage_found", Tone: "failed", Title: "Damage found on Backblaze B2",
			Text:  "Sunday's check read back 5% of it, and 2 pieces didn't match what was written. 6 files in 9 older copies of This server use them; last night's doesn't. The USB disk has the originals, so Backblaze B2 can be repaired from it.",
			Since: at(22, "05:00"), Subject: Subject{Kind: "destination", ID: "b2"}, Actions: []string{"repair", "show_files"}, RunID: "s-k2", RepairFrom: "usb",
		}},
	},
	{
		name: "unplugged", state: "attention", next: []string{"this-server", "documents-and-photos"},
		title: "This server wasn't backed up last night: the USB disk isn't mounted",
		text:  "Its copy to Backblaze B2 waits too, so its last backup is Tuesday's, in both places. Documents and photos went to Backblaze B2 as usual.",
		change: func(w *world) {
			usb := w.dest("usb")
			usb.State, usb.Problem, usb.LastSeen, usb.LastBackup, usb.Stored = dest.Away, dest.NotMounted, ptr(at(24, "18:20")), ptr(at(24, "03:05")), nil
			r := w.take("t-c", "t-s")
			w.live = []runner.Run{
				waiting(r[1], at(25, "03:00"), "USB disk isn't mounted. It runs once it's back."),
				waiting(r[0], at(25, "03:00"), "Waits for USB disk, which it copies from."),
			}
			w.copies[0].State, w.copies[0].WaitingFor = "waiting", "usb"
		},
		items: []Attention{{
			ID: "backup.away:usb", Kind: "destination_away", Tone: "attention", Title: "The USB disk isn't mounted",
			Text:  "Last seen yesterday at 18:20. This server backs up to it, so last night's backup waits, and so does its copy to Backblaze B2. Plug it in and mount it, and both run. Films and music waits for it too.",
			Since: at(25, "03:00"), Subject: Subject{Kind: "destination", ID: "usb"}, Actions: []string{"look_again", "open_main"},
		}},
	},
	{
		name: "nodocker", state: OK, next: []string{"this-server", "documents-and-photos"},
		change: func(w *world) {
			w.docker = apps.Docker{State: apps.Off}
			w.backups[0].Apps = nil
		},
	},
	{
		name: "dockerstopped", state: OK, next: []string{"this-server", "documents-and-photos"},
		change: func(w *world) { w.docker = apps.Docker{State: apps.Down} },
	},
	{
		name: "dockergone", state: OK, next: []string{"this-server", "documents-and-photos"},
		change: func(w *world) { w.docker = apps.Docker{State: apps.Off} },
	},
	{
		name: "one", state: OK, next: []string{"this-server"},
		change: func(w *world) {
			w.dests, w.copies = w.dests[:1], nil
			w.backups = []jobs.BackupView{backupView("this-server", "This server", "usb", jobs.Schedule{Frequency: jobs.Daily, Time: "03:00"}, at(26, "03:00"), true, appNames,
				share("Documents"), share("Photos"), share("Music"), home("kim"), home("sam"), home("anna"))}
			w.hist = slices.DeleteFunc(w.hist, func(r runner.Run) bool { return r.JobID != "this-server" })
		},
	},
	{
		name: "dozen", state: OK, next: []string{"passwords", "home-assistant-hourly"},
		change: func(w *world) {
			hourly := func(n int) jobs.Schedule { return jobs.Schedule{Frequency: jobs.Hourly, Every: n, Time: "00:00"} }
			weekly := func(day, t string) jobs.Schedule { return jobs.Schedule{Frequency: jobs.Weekly, Day: day, Time: t} }
			w.backups = append(w.backups,
				backupView("passwords", "Passwords", "b2", hourly(1), at(25, "07:00"), false, []string{"vaultwarden"}),
				backupView("annas-school-work", "Anna's school work", "b2", hourly(2), at(25, "08:00"), false, nil, home("anna")),
				backupView("virtual-machines", "Virtual machines", "usb", weekly("saturday", "02:00"), at(28, "02:00"), false, nil),
				backupView("downloads", "Downloads", "usb", weekly("sunday", "06:00"), at(29, "06:00"), false, nil, share("Downloads")),
				backupView("scratch-folder", "Scratch folder", "usb", jobs.Schedule{Frequency: jobs.Daily, Time: "22:00"}, at(25, "22:00"), false, nil),
				backupView("install-disks", "Install disks", "usb", weekly("saturday", "02:30"), at(28, "02:30"), false, nil),
				backupView("music-offsite", "Music, offsite", "b2", weekly("wednesday", "04:00"), time.Date(2026, 12, 2, 4, 0, 0, 0, time.UTC), false, nil, share("Music")),
				backupView("photos-second-copy", "Photos, second copy", "usb", jobs.Schedule{Frequency: jobs.Daily, Time: "23:00"}, at(25, "23:00"), false, nil, share("Photos")),
				backupView("home-assistant-hourly", "Home Assistant, hourly", "usb", hourly(1), at(25, "07:00"), false, []string{"homeassistant"}),
			)
			w.copies = append(w.copies, jobs.CopyView{
				Copy:  jobs.Copy{ID: "b2-usb", FromID: "b2", ToID: "usb", When: jobs.When{Mode: jobs.ModeSchedule, Schedule: weekly("sunday", "06:00")}},
				State: "up_to_date", NextRun: ptr(at(29, "06:00")),
			})
		},
	},
}

// arrayDown is what is known with the array stopped: no history, and every
// disk away.
func arrayDown(w *world) {
	w.array, w.data.State, w.docker = array.Stopped, DataStopped, apps.Docker{State: apps.Off}
	w.hist = nil
	for i := range w.dests {
		w.dests[i].Figures = dest.Figures{}
	}
	w.dest("usb").State, w.dest("usb").Problem = dest.Away, dest.ArrayStopped
}

func TestScenarios(t *testing.T) {
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			w := newWorld()
			if sc.change != nil {
				sc.change(w)
			}
			h, _, _ := newHealth(t, w, t.TempDir())
			st := h.Status()
			if st.State != sc.state || st.Title != sc.title || st.Text != sc.text {
				t.Errorf("headline\n got %s %q\n     %q\nwant %s %q\n     %q", st.State, st.Title, st.Text, sc.state, sc.title, sc.text)
			}
			var next []string
			for _, j := range st.Next {
				next = append(next, j.ID)
			}
			if !slices.Equal(next, sc.next) {
				t.Errorf("next %q, want %q", next, sc.next)
			}
			b, _ := json.Marshal(st)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			for _, k := range []string{"set_up", "paused", "state", "next", "attention", "server", "host", "version", "array", "docker", "data_folder", "backups", "destinations", "copies", "space", "cores", "upload_limit", "restic_version"} {
				if m[k] == nil {
					t.Errorf("no %s, which the contract requires", k)
				}
			}
			if sc.items == nil {
				sc.items = []Attention{}
			}
			if !reflect.DeepEqual(st.Attention, sc.items) {
				got, _ := json.MarshalIndent(st.Attention, "", "  ")
				want, _ := json.MarshalIndent(sc.items, "", "  ")
				t.Errorf("attention\n got %s\nwant %s", got, want)
			}
		})
	}
}

func TestStatusFigures(t *testing.T) {
	w := newWorld()
	w.dests = append(w.dests, dest.Destination{ID: "new", Name: "Offsite", Kind: dest.SSH, State: dest.NotConfirmed})
	h, _, _ := newHealth(t, w, t.TempDir())
	st := h.Status()
	if !st.SetUp || st.Destinations != 2 || len(st.Space) != 2 || st.Backups != 3 || st.Copies != 1 || st.Cores != 8 {
		t.Errorf("counts %+v", st)
	}
	if st.UploadLimit != 0 || st.NextTidy == nil || st.NextCheck == nil || st.ResticVersion != "0.20.0" {
		t.Errorf("figures %+v", st)
	}
	h.o.Now = func() time.Time { return at(25, "09:00") }
	if st := h.Status(); st.UploadLimit != 50 {
		t.Errorf("upload limit at 09:00: %d", st.UploadLimit)
	}
	w.hist = nil
	for i := range w.dests {
		w.dests[i].Held = 0
	}
	if st := h.Status(); st.State != NotBackedUp {
		t.Errorf("nothing held: %s", st.State)
	}
}

// A copy named after its two ends is named so among the next jobs.
func TestNextCopy(t *testing.T) {
	w := newWorld()
	w.copies[0].When = jobs.When{Mode: jobs.ModeSchedule}
	w.copies[0].NextRun = ptr(at(25, "07:00"))
	h, _, _ := newHealth(t, w, t.TempDir())
	if next := h.Status().Next; len(next) != 2 || next[0].Name != "USB disk to Backblaze B2" || next[0].Kind != jobs.KindCopy {
		t.Errorf("%+v", next)
	}
	w.paused = now
	if next := h.Status().Next; len(next) != 0 {
		t.Errorf("paused: %+v", next)
	}
}

func TestNotify(t *testing.T) {
	dir := t.TempDir()
	w := newWorld()
	w.fail("t-d", "Couldn't connect to Backblaze B2: this server had no internet connection.")
	h, n, db := newHealth(t, w, dir)
	ctx := context.Background()
	h.update(ctx)
	h.update(ctx)
	sent := db.Events()
	if len(sent) != 1 || sent[0].Type != stateEvent {
		t.Errorf("the state sent %d times: %+v", len(sent), sent)
	}
	key := "backup.failed:documents-and-photos"
	if n.open[key] != "critical Backups: Documents and photos couldn't reach Backblaze B2: At 03:30 this server had no internet connection." || len(n.log) != 1 {
		t.Errorf("raised %q %q", n.open, n.log)
	}

	// Kept across a restart, so it is resolved once it goes.
	w.run("t-d").State = runner.Done
	again, n2, _ := newHealth(t, w, dir)
	again.update(ctx)
	if !slices.Equal(n2.log, []string{"resolve " + key}) {
		t.Errorf("after a restart %q", n2.log)
	}

	// Stopping the array is the owner's doing: shown, not raised.
	arrayDown(w)
	again.update(ctx)
	if st := again.Status(); len(st.Attention) != 1 || len(n2.open) != 0 {
		t.Errorf("array stopped: %+v %q", st.Attention, n2.open)
	}
}

// A change wakes Health; a run's live numbers don't.
func TestWatch(t *testing.T) {
	h, _, db := newHealth(t, newWorld(), t.TempDir())
	db.Feed.Publish("run.progress", "r1", map[string]any{"id": "r1", "progress": runner.Progress{}})
	db.Feed.Publish(stateEvent, "", h.Status())
	select {
	case <-h.wake:
		t.Error("woken by progress or its own event")
	default:
	}
	db.Feed.Publish("job.changed", "server", map[string]string{"kind": "backup", "id": "server"})
	select {
	case <-h.wake:
	default:
		t.Error("not woken by a job")
	}
}

func TestOverdue(t *testing.T) {
	w := newWorld()
	w.hist = slices.DeleteFunc(w.hist, func(r runner.Run) bool { return r.JobID == "documents-and-photos" && r.ID != "s-d" })
	h, _, _ := newHealth(t, w, t.TempDir())
	if st := h.Status(); len(st.Attention) != 0 {
		t.Errorf("late by two days: %+v", st.Attention)
	}
	h.o.Now = func() time.Time { return at(26, "06:40") }
	st := h.Status()
	want := Attention{
		ID: "backup.nothing:documents-and-photos", Kind: "nothing_backed_up", Tone: "failed", Title: "Documents and photos hasn't backed up for 4 days",
		Text:  "Its last backup was on Sunday, and warnings start after 3 days.",
		Since: at(26, "03:30"), Subject: Subject{Kind: "backup", ID: "documents-and-photos"}, Actions: []string{"retry"},
	}
	if len(st.Attention) != 1 || !reflect.DeepEqual(st.Attention[0], want) {
		t.Errorf("%+v", st.Attention)
	}
}

// An item with no time of its own keeps the time it was first seen.
func TestSince(t *testing.T) {
	w := newWorld()
	w.array = array.Stopped
	h, _, _ := newHealth(t, w, t.TempDir())
	first := h.Status().Attention
	h.o.Now = func() time.Time { return now.Add(time.Hour) }
	if again := h.Status().Attention; len(first) != 1 || !first[0].Since.Equal(now) || !again[0].Since.Equal(now) {
		t.Errorf("first %+v, again %+v", first, again)
	}
}

// An app that a run left stopped is told of once starting it had its chance,
// and not while a run holds it.
func TestNotStarted(t *testing.T) {
	w := newWorld()
	w.left = []string{"container:immich"}
	h, _, _ := newHealth(t, w, t.TempDir())
	if st := h.Status(); len(st.Attention) != 0 {
		t.Errorf("at once: %+v", st.Attention)
	}
	h.o.Now = func() time.Time { return now.Add(2 * time.Minute) }
	st := h.Status()
	if len(st.Attention) != 1 || st.Attention[0].Title != "immich wasn't started again" || !st.Attention[0].Since.Equal(now) || st.State != toneFailed {
		t.Errorf("%+v", st.Attention)
	}
	w.left = nil
	if st := h.Status(); len(st.Attention) != 0 {
		t.Errorf("running again: %+v", st.Attention)
	}
}

func TestKeysUploaded(t *testing.T) {
	h, _, _ := newHealth(t, newWorld(), t.TempDir())
	h.uploaded = true
	if st := h.Status(); len(st.Attention) != 1 || st.Attention[0].Kind != "keys_uploaded" || st.State != toneAttention {
		t.Errorf("%+v", st)
	}
}

// attention is what needs it in w at now, by id.
func attention(t *testing.T, w *world) map[string]Attention {
	t.Helper()
	h, _, _ := newHealth(t, w, t.TempDir())
	out := map[string]Attention{}
	for _, a := range h.Status().Attention {
		out[a.ID] = a
	}
	return out
}

// A backup whose own disk isn't mounted is told of, whether it all waits for it
// or left that part out.
func TestSourceAway(t *testing.T) {
	const detail = "Waits: its disk isn't mounted."
	wait := func(w *world, when time.Time, parts ...string) {
		r := waiting(w.backupRun("x", "documents-and-photos", when, 0), when, detail)
		r.WaitsFor = parts
		w.live = []runner.Run{r}
	}

	w := newWorld()
	w.take("t-d")
	wait(w, at(25, "03:30"), "Photos", "Documents")
	got := attention(t, w)
	want := Attention{
		ID: "backup.source:documents-and-photos", Kind: "source_away", Tone: "attention", Title: "The disk of Photos and Documents isn't mounted",
		Text:  "Documents and photos waits for it. Its last backup was yesterday. Mount it, and it is backed up then.",
		Since: at(25, "03:30"), Subject: Subject{Kind: "backup", ID: "documents-and-photos"}, Actions: []string{"open_main", "retry"},
	}
	if a := got[want.ID]; len(got) != 1 || !reflect.DeepEqual(a, want) {
		t.Errorf("%+v", got)
	}

	// Long enough, it is a backup that is late.
	w = newWorld()
	w.take("t-d", "y-d", "m-d", "s-d")
	w.hist = append(w.hist, w.backupRun("old", "documents-and-photos", at(2, "03:30"), 9))
	wait(w, at(3, "03:30"), "Photos")
	got = attention(t, w)
	if a := got["backup.nothing:documents-and-photos"]; len(got) != 1 || a.Tone != toneFailed || !strings.HasSuffix(a.Text, "It waits: the disk of Photos isn't mounted.") {
		t.Errorf("late: %+v", got)
	}

	// The rest was backed up, and a warning of something else isn't hidden.
	w = newWorld()
	r := w.run("t-d")
	r.State, r.Detail = runner.Warnings, runner.WaitWords([]string{"Photos"}, detail)
	wait(w, at(25, "03:44"), "Photos")
	got = attention(t, w)
	if a := got["backup.source:documents-and-photos"]; len(got) != 1 || !strings.HasPrefix(a.Text, "Documents and photos backed up the rest last night.") {
		t.Errorf("partly: %+v", got)
	}
	r.Detail = "Old was left out: it isn't there any more. " + r.Detail
	if got = attention(t, w); len(got) != 2 || got["backup.warnings:documents-and-photos"].Text != "Old was left out: it isn't there any more." {
		t.Errorf("with another warning: %+v", got)
	}
}

func TestUpkeepFails(t *testing.T) {
	w := newWorld()
	w.fail("s-k1", "Checking USB disk didn't finish; the log says why.")
	w.fail("s-t2", "Couldn't connect to Backblaze B2: no answer.")
	got := attention(t, w)
	if a := got["backup.check:usb"]; len(got) != 1 || a.Kind != "run_failed" || a.Title != "Checking USB disk failed" || a.RunID != "s-k1" || !strings.HasPrefix(a.Text, "Checking USB disk didn't finish; the log says why. Until") {
		t.Errorf("%+v", got)
	}
	again := upkeepRun("t2", runner.KindTidy, "b2", at(15, "05:00"), 4)
	again.State, again.Detail = runner.Failed, "Couldn't connect to Backblaze B2: no answer."
	w.hist = append(w.hist, again)
	if got = attention(t, w); len(got) != 2 || got["backup.tidy:b2"].RunID != "s-t2" {
		t.Errorf("twice: %+v", got)
	}
	w.hist = append([]runner.Run{upkeepRun("ok", runner.KindCheck, "usb", at(24, "05:00"), 4)}, w.hist...)
	if got = attention(t, w); len(got) != 1 {
		t.Errorf("one went well since: %+v", got)
	}
}

// Earlier backups are said to be kept only when the destination has them.
func TestUnreadableKept(t *testing.T) {
	w := newWorld()
	r := w.run("t-d")
	r.State, r.Unreadable, r.Detail = runner.Warnings, 1, "1 file couldn't be read."
	d := runner.Details{Run: *r}
	d.UnreadableFiles = []runner.UnreadableFile{{Path: "/mnt/user/Documents/a.pdf"}}
	w.details["t-d"] = d
	text := func() string { return attention(t, w)["backup.unreadable:documents-and-photos"].Text }
	if got := text(); !strings.HasSuffix(got, "backup; the backups before it are still kept.") {
		t.Errorf("%q", got)
	}
	w.expired = at(25, "00:00")
	if got := text(); !strings.HasSuffix(got, "It's left out of last night's backup.") {
		t.Errorf("only that one kept: %q", got)
	}
}

func TestForgotten(t *testing.T) {
	w := newWorld()
	w.forgotten = []string{"compose:paperless"}
	h, _, _ := newHealth(t, w, t.TempDir())
	h.Status()
	h.o.Now = func() time.Time { return now.Add(2 * time.Minute) }
	st := h.Status()
	if len(st.Attention) != 1 || st.Attention[0].Kind != "app_not_started" || !strings.Contains(st.Attention[0].Text, "the server was restarted before it was started again") {
		t.Errorf("%+v", st.Attention)
	}
}

func TestStuck(t *testing.T) {
	w := newWorld()
	w.stuck = map[string]string{"vm:Home": "Home's snapshot couldn't be merged: no space. It runs on."}
	h, _, _ := newHealth(t, w, t.TempDir())
	h.Status()
	h.o.Now = func() time.Time { return now.Add(2 * time.Minute) }
	st := h.Status()
	if len(st.Attention) != 1 || st.Attention[0].Kind != "snapshot_left" || !slices.Equal(st.Attention[0].Actions, []string{"open_vms"}) {
		t.Errorf("%+v", st.Attention)
	}
}

// Damage that an earlier check found isn't put down to the last one, and a
// repair that stopped says why.
func TestDamageLeft(t *testing.T) {
	w := newWorld()
	w.dest("usb").LastCheck = &dest.Check{At: at(22, "04:23"), Outcome: "damage", Percent: 5, Damaged: 2}
	r := w.run("s-k1")
	r.State, r.Damaged, r.Detail = runner.Failed, 2, runner.BeforeWords+": 2 pieces don't match what was written."
	d := runner.Details{Run: *r}
	d.RepairEmpty = 3
	w.details["s-k1"] = d
	got := attention(t, w)
	if a := got["backup.damage:usb"]; len(got) != 1 || !strings.HasPrefix(a.Text, "2 pieces that didn't match what was written aren't repaired yet.") ||
		!strings.Contains(a.Text, "Its last repair stopped, as it would remove 3 backups nothing can be read of.") {
		t.Errorf("%+v", got)
	}
}

func TestSettingsLostWords(t *testing.T) {
	for lost, want := range map[string]string{
		"config.json is damaged":                                "delete only config.json, config.json.damaged and secrets",
		"config.json was made by a newer release of the plugin": "Update the plugin",
	} {
		if it := (&look{lost: lost}).settingsLost(); !strings.Contains(it.Text, want) || strings.Contains(it.Text, "move that folder") {
			t.Errorf("%s: %q", lost, it.Text)
		}
	}
}
