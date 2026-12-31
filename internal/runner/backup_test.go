package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
)

func TestBackup(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	docs, old, broken := filepath.Join(w.user, "Documents"), filepath.Join(w.user, "Old"), filepath.Join(w.user, "Broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	w.rs.unread[docs] = "open secret.txt: permission denied"
	w.rs.broken[broken] = true
	yes := true
	in := w.folders(docs, old, broken, filepath.Join(w.notes, "config"))
	in.Settings, in.Apps = &yes, &[]jobs.App{{ID: notesID, Mode: jobs.ModeStop}}
	id := w.backup("This server", usb, in)
	w.start()

	runs, err := w.r.RunBackups([]string{id}, true)
	if err != nil || len(runs) != 1 || runs[0].State != Queued || runs[0].DestinationName != "USB disk" {
		t.Fatalf("%+v %v", runs, err)
	}
	w.r.settle()
	d := w.details(runs[0].ID)
	if want := []string{Done, Done, Warnings, Skipped, Failed, Done}; !reflect.DeepEqual(states(d.Steps), want) {
		t.Errorf("steps %v, want %v", states(d.Steps), want)
	}
	if d.State != Failed || !d.First || d.Unreadable != 1 {
		t.Errorf("%s first %v unreadable %d", d.State, d.First, d.Unreadable)
	}
	for _, s := range []string{"user › Old was left out: it isn't there any more.", "user › Broken couldn't be backed up; the log says why.", "1 file couldn't be read."} {
		if !strings.Contains(d.Detail, s) {
			t.Errorf("detail %q lacks %q", d.Detail, s)
		}
	}
	if s := d.Steps[1]; s.Label != "Notes" || s.Detail != "nfs isn't backed up: its files aren't kept on this server." {
		t.Errorf("app step %+v", s)
	}
	if s := d.Steps[3]; s.Detail != "It isn't there any more." {
		t.Errorf("gone %+v", s)
	}
	if s := d.Steps[5]; s.Detail != "Backed up with Notes." {
		t.Errorf("inside an app %+v", s)
	}
	if len(d.UnreadableFiles) != 1 || d.UnreadableFiles[0].Reason != "Only its owner may read it. Leave it out, or make it readable." {
		t.Errorf("unreadable %+v", d.UnreadableFiles)
	}
	for _, l := range []string{"Started This server, to USB disk", "Notes: stopped for its backup", "Notes: started again", "Couldn't read", "Fatal: unable to save snapshot"} {
		if !w.logged(d, l) {
			t.Errorf("no %q in the log %+v", l, d.Log)
		}
	}
	if want := []string{"stop " + notesID, "start " + notesID}; !slices.Equal(w.docker.Calls(), want) {
		t.Errorf("docker %q", w.docker.Calls())
	}

	repo, _ := w.ds.Repo(usb)
	snaps, _ := w.rs.Snapshots(context.Background(), repo, nil)
	var tags [][]string
	for _, s := range snaps {
		if s.Host != server || !s.Time.Equal(d.Started.Truncate(time.Second)) || s.Tags[0] != "backup:this-server" {
			t.Errorf("snapshot %+v", s)
		}
		tags = append(tags, s.Tags[1:])
	}
	if want := [][]string{{"folder:" + jobs.FolderKey("/boot"), "unraid:settings"}, {"app:container:notes"}, {"folder:" + jobs.FolderKey(docs)}}; !reflect.DeepEqual(tags, want) {
		t.Errorf("tags %q", tags)
	}
	if calls(w.rs.Fake, "snapshots") != 3 || calls(w.rs.Fake, "forget") != 0 {
		t.Errorf("calls %q", w.rs.Calls())
	}
	if dd, _ := w.ds.Get(usb); dd.Held != 1 || dd.LastBackup == nil || dd.State != "ready" {
		t.Errorf("destination %+v", dd)
	}
	if w.st.kept[docs] != int64(len("receipts")) {
		t.Errorf("sizes %v", w.st.kept)
	}
	if !w.r.Stored(id, usb) {
		t.Error("not stored")
	}
	runs, _ = w.r.RunBackups([]string{id}, true)
	w.r.settle()
	if d := w.details(runs[0].ID); d.First {
		t.Error("second run is first")
	}
}

// A folder an app writes in is read as it is, with the app running.
func TestBackupAppsFolder(t *testing.T) {
	w := newWorld(t)
	id := w.backup("Notes files", w.disk("USB disk", "usb"), w.folders(w.notes))
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	if d := w.details(runs[0].ID); d.State != Done || len(w.docker.Calls()) != 0 {
		t.Errorf("%+v, docker %q", d.Run, w.docker.Calls())
	}
}

func TestBackupDiskAway(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	docs, photos := filepath.Join(w.user, "Documents"), filepath.Join(w.user, "Photos")
	both, files := w.backup("Both", usb, w.folders(docs, photos)), w.backup("Files", usb, w.folders(photos))
	w.st.away[photos] = true
	w.start()
	runs, _ := w.r.RunBackups([]string{both, files}, true)
	w.r.settle()
	d := w.details(runs[0].ID)
	if d.State != Warnings || d.Detail != "user › Photos waits: its disk isn't mounted." || d.Steps[1].Detail != "Its disk isn't mounted." {
		t.Errorf("%s %q %+v", d.State, d.Detail, d.Steps)
	}
	q := w.r.ListRuns()
	if len(q) != 2 || q[0].ID != runs[1].ID || q[0].State != Waiting || q[0].Detail != "Waits: its disk isn't mounted." || q[1].JobID != both || q[1].State != Waiting {
		t.Fatalf("queue %+v", q)
	}
	w.event(folders.Mounted, photos)
	w.r.settle()
	if q := w.r.ListRuns(); len(q) != 0 {
		t.Fatalf("still queued %+v", q)
	}
	for _, id := range []string{runs[1].ID, q[1].ID} {
		if d := w.details(id); d.State != Done {
			t.Errorf("%s: %s %q", d.JobName, d.State, d.Detail)
		}
	}
}

func TestBackupDiskAwayOnSchedule(t *testing.T) {
	w := newWorld(t)
	photos := filepath.Join(w.user, "Photos")
	id := w.backup("Files", w.disk("USB disk", "usb"), w.folders(photos))
	v := w.ss.Get()
	v.CatchUp = false
	if err := w.ss.Put(v); err != nil {
		t.Fatal(err)
	}
	w.st.away[photos] = true
	w.start()
	w.r.backups([]string{id}, true, TriggerSchedule)
	w.r.settle()
	if p, _ := w.r.Activity(Query{}); len(p.Runs) != 1 || p.Runs[0].State != Stopped || p.Runs[0].Detail != "Didn't run: its disk isn't mounted." {
		t.Errorf("%+v", p.Runs)
	}
}

func TestBackupLeavesOut(t *testing.T) {
	w := newWorld(t)
	in := w.folders()
	in.Apps = &[]jobs.App{{ID: notesID, Mode: jobs.ModeKeep, Skip: []string{w.volume()}, Commands: map[string]string{"notes": "pg_dump"}}}
	extra := "--read-concurrency 4"
	in.ExtraOptions = &extra
	id := w.backup("Notes", w.disk("USB disk", "usb"), in)
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	got := w.rs.Backed()
	if len(got) != 1 || !slices.Equal(got[0].Paths, []string{w.notes}) || got[0].Extra != extra {
		t.Errorf("read %+v, want only %s", got, w.notes)
	}
	if !slices.Equal(w.docker.Calls(), []string{"exec notes pg_dump"}) || !w.logged(w.details(runs[0].ID), "Notes: dumped") {
		t.Errorf("docker %q", w.docker.Calls())
	}
}

// What went wrong around an app's backup is told, and the backup is made all
// the same.
func TestBackupAppTrouble(t *testing.T) {
	w := newWorld(t)
	id := w.backup("Notes", w.disk("USB disk", "usb"), w.app())
	w.docker.ready = errors.New("Notes's command before its backup failed: it ended with code 1")
	w.docker.start = errors.New("Notes couldn't be started again: no such image")
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	d := w.details(runs[0].ID)
	want := "Notes couldn't be started again: no such image. Start it on the Docker page. Notes's command before its backup failed."
	if d.State != Warnings || d.Detail != want || len(w.rs.Backed()) != 1 {
		t.Errorf("%s %q", d.State, d.Detail)
	}
}

// How each source is read: its inode numbers left aside through shfs, a link
// shown as its folder, and in full once a month.
func TestBackupReading(t *testing.T) {
	w := newWorld(t)
	photos, docs := filepath.Join(w.user, "Photos"), filepath.Join(w.user, "Documents")
	w.st.reads[photos] = folders.Reading{Fuse: true}
	w.st.reads[docs] = folders.Reading{Behind: "/mnt/tank/Documents"}
	w.st.never = []string{photos + "/backups", "/mnt/cache/docker"}
	in := w.folders(photos, docs)
	yes := true
	in.Settings = &yes
	id := w.backup("Files", w.disk("USB disk", "usb"), in)
	w.start()
	run := func() Details {
		runs, _ := w.r.RunBackups([]string{id}, true)
		w.r.settle()
		return w.details(runs[0].ID)
	}
	if d := run(); d.State != Done || !d.First || d.FullRead {
		t.Errorf("first %+v", d.Run)
	}
	got := w.rs.Backed()
	if o := got[0]; !slices.Equal(o.Paths, []string{"/boot", "/etc/libvirt/qemu"}) || !slices.Equal(o.Excludes, []string{"/boot/previous"}) || o.IgnoreInode {
		t.Errorf("settings %+v", o)
	}
	if o := got[1]; !o.IgnoreInode || o.Force || o.Behind != nil || !slices.Contains(o.Excludes, photos+"/backups") || slices.Contains(o.Excludes, "/mnt/cache/docker") {
		t.Errorf("photos %+v", o)
	}
	if o := got[2]; o.IgnoreInode || o.Force || o.Behind[docs] != "/mnt/tank/Documents" {
		t.Errorf("documents %+v", o)
	}
	w.skip(24 * time.Hour)
	if d := run(); d.FullRead {
		t.Error("read in full the next day")
	}
	w.clock.set(at("2026-12-01", "03:00"))
	if d := run(); !d.FullRead {
		t.Error("not read in full in December")
	}
	forced := func(b restic.Backed) bool { return b.Force }
	if got := w.rs.Backed(); !got[7].Force || slices.ContainsFunc(append(got[:7:7], got[8:]...), forced) {
		t.Errorf("forced %+v", got)
	}
	v := w.ss.Get()
	v.FullRead = "never"
	if err := w.ss.Put(v); err != nil {
		t.Fatal(err)
	}
	w.clock.set(at("2027-02-01", "03:00"))
	if d := run(); d.FullRead {
		t.Error("read in full though it never is")
	}
}

// A full read cut short is still due.
func TestFullReadCutShort(t *testing.T) {
	w := newWorld(t)
	photos := filepath.Join(w.user, "Photos")
	w.st.reads[photos] = folders.Reading{Fuse: true}
	id := w.backup("Files", w.disk("USB disk", "usb"), w.folders(photos))
	w.start()
	_, _ = w.r.RunBackups([]string{id}, true)
	w.r.settle()
	w.clock.set(at("2026-12-01", "03:00"))
	w.rs.mu.Lock()
	w.rs.block[photos] = true
	w.rs.mu.Unlock()
	runs, _ := w.r.RunBackups([]string{id}, true)
	<-w.rs.started
	if err := w.r.StopRun(runs[0].ID); err != nil {
		t.Fatal(err)
	}
	w.rs.mu.Lock()
	w.rs.block = map[string]bool{}
	w.rs.mu.Unlock()
	w.r.settle()
	runs, _ = w.r.RunBackups([]string{id}, true)
	w.r.settle()
	if d := w.details(runs[0].ID); d.State != Done || !d.FullRead {
		t.Errorf("%+v", d.Run)
	}
}

func TestAnchor(t *testing.T) {
	got := anchor([]string{"/mnt/cache/appdata/x", "/mnt/a*"}, []string{"cache", "!keep", "/mnt/cache/appdata/x/tmp", "x/new"})
	want := []string{"/mnt/cache/appdata/x/**/cache", `/mnt/a\*/**/cache`, "!/mnt/cache/appdata/x/**/keep", `!/mnt/a\*/**/keep`, "/mnt/cache/appdata/x/tmp",
		"/mnt/cache/appdata/**/x/new", "/mnt/**/x/new"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestCovers(t *testing.T) {
	share, pool := "/mnt/user/appdata/x", "/mnt/cache/appdata/x"
	for _, c := range []struct {
		name string
		o    read
		p    string
		want bool
	}{
		{"the same", read{path: share, name: share}, share, true},
		{"by its other name", read{path: "/mnt/tank/x", name: share}, share, true},
		{"a pool's part of it", read{path: pool, name: share, part: true}, share, false},
		{"in that part", read{path: pool, name: share, part: true}, pool + "/db", true},
	} {
		if got := c.o.covers(c.p, share+strings.TrimPrefix(strings.TrimPrefix(c.p, share), pool)); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// A folder read with an app that couldn't be read isn't backed up either.
func TestBackupWithFailed(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	w.rs.broken[w.notes] = true
	in := w.folders(filepath.Join(w.notes, "config"))
	in.Apps = &[]jobs.App{{ID: notesID, Mode: jobs.ModeKeep}}
	id := w.backup("Notes", usb, in)
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	if d := w.details(runs[0].ID); !reflect.DeepEqual(states(d.Steps), []string{Failed, Failed}) {
		t.Errorf("%+v", d.Steps)
	}
}

// A backup with apps waits for a Docker that is starting, and one without
// goes on.
func TestBackupWaitsForDocker(t *testing.T) {
	defer func(d time.Duration) { followEvery = d }(followEvery)
	followEvery = time.Millisecond
	starting := apps.Docker{State: apps.Down, Reason: "stopped", Starting: true}
	for _, c := range []struct {
		name  string
		first apps.Docker
		later time.Duration
		waits bool
	}{
		{name: "starting", first: starting, waits: true},
		{name: "never ready", first: starting, later: dockerWait, waits: true},
		{name: "stopped by the owner", first: apps.Docker{State: apps.Down, Reason: "stopped"}},
		{name: "off", first: apps.Docker{State: apps.Off}},
	} {
		w := newWorld(t)
		usb := w.disk("USB disk", "usb")
		notes, photos := w.backup("Notes", usb, w.app()), w.backup("Photos", usb, w.folders(filepath.Join(w.user, "Photos")))
		w.docker.set(c.first)
		w.start()
		runs, _ := w.r.RunBackups([]string{notes, photos}, true)
		w.r.settle()
		if d := w.details(runs[1].ID); d.State != Done {
			t.Errorf("%s: without apps: %s", c.name, d.State)
		}
		if d := w.details(runs[0].ID); (d.State == Waiting) != c.waits || c.waits && d.Detail != "Waits for Docker to start." {
			t.Errorf("%s: %s %q", c.name, d.State, d.Detail)
		}
		if !c.waits {
			continue
		}
		if c.later == 0 {
			w.docker.set(apps.Docker{State: apps.On})
		}
		w.clock.add(c.later)
		w.finished(runs[0].ID)
		if held := slices.Contains(w.docker.Calls(), "stop "+notesID); held != (c.later == 0) {
			t.Errorf("%s: held %v", c.name, held)
		}
	}
}

// An app a run left stopped that can't be started later is told of by that
// run.
func TestSettled(t *testing.T) {
	w := newWorld(t)
	id := w.backup("Notes", w.disk("USB disk", "usb"), w.app())
	w.rs.block[w.notes] = true
	w.docker.stays = true
	w.r.Start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	<-w.rs.started
	if err := w.r.Close(context.Background(), Shutdown); err != nil {
		t.Fatal(err)
	}
	r2 := w.reopen()
	r2.Settled(notesID, nil)
	r2.Settled(notesID, errors.New("Notes couldn't be started again: its port is taken"))
	want := "Stopped: the plugin was stopped or updated while it ran. Notes couldn't be started again: its port is taken. Start it on the Docker page."
	if d, err := r2.Details(runs[0].ID); err != nil || d.State != Stopped || d.Detail != want {
		t.Errorf("%s %q %v", d.State, d.Detail, err)
	}
}

// A tidy-up of another server's that starts once Notes is stopped has it
// started again while the backup waits, and stopped again after.
func TestAppRunsWhileLocked(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Apps", usb, w.app())
	came := false
	w.rs.Fail = func(op string, _ restic.Repo) error {
		if op == "backup" && !came {
			came = true
			return &restic.Error{Op: op, Kind: restic.Locked, Code: 11}
		}
		return nil
	}
	w.start()
	xs, _ := w.r.RunBackups([]string{id}, false)
	w.r.settle()
	d := w.details(xs[0].ID)
	want := []string{"stop " + notesID, "start " + notesID, "stop " + notesID, "start " + notesID}
	if d.State != Done || !slices.Equal(w.docker.Calls(), want) || calls(w.rs.Fake, "free") != 2 {
		t.Errorf("%s %q, docker %q, %d waits", d.State, d.Detail, w.docker.Calls(), calls(w.rs.Fake, "free"))
	}
	if !w.logged(d, "another server began to use USB disk") {
		t.Errorf("log %+v", d.Log)
	}
}

// Notes isn't stopped while another server keeps the destination to itself.
func TestAppNotStoppedForLock(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Apps", usb, w.app())
	w.rs.Fail = func(op string, _ restic.Repo) error {
		if op == "free" {
			return &restic.Error{Op: op, Kind: restic.Locked, Code: 11}
		}
		return nil
	}
	w.start()
	xs, _ := w.r.RunBackups([]string{id}, false)
	w.r.settle()
	d := w.details(xs[0].ID)
	if d.State != Failed || len(w.docker.Calls()) != 0 || !strings.Contains(d.Detail, "Another server kept using USB disk") {
		t.Errorf("%s %q, docker %q", d.State, d.Detail, w.docker.Calls())
	}
}

// A virtual machine's snapshot has a tag of its own, and that of a folder for
// those that don't know it. One that can't be held isn't read.
func TestMachine(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Machines", usb, jobs.BackupInput{Apps: &[]jobs.App{{ID: machineID, Mode: jobs.ModePause}}})
	w.start()
	run := func() Details {
		xs, _ := w.r.RunBackups([]string{id}, false)
		w.r.settle()
		return w.details(xs[0].ID)
	}
	if d := run(); d.State != Done || w.logged(d, "stopped for its backup") {
		t.Errorf("%s %q", d.State, d.Detail)
	}
	snaps, _ := w.r.Listed(usb)
	if want := []string{"backup:" + id, machineID, "folder:" + jobs.FolderKey("/var/lib/unrest/vms/Home")}; len(snaps) != 1 || !slices.Equal(snaps[0].Tags, want) {
		t.Errorf("%+v, want tags %q", snaps, want)
	}
	w.docker.unread = &apps.NotRead{Why: "Home didn't shut down within 10 minutes"}
	d := run()
	if d.State != Failed || d.Steps[0].State != Failed || d.Steps[0].Detail != "Home didn't shut down within 10 minutes. Its older backups are kept." {
		t.Errorf("%s %q %+v", d.State, d.Detail, d.Steps)
	}
	if snaps, _ := w.r.Listed(usb); len(snaps) != 1 {
		t.Errorf("%d snapshots", len(snaps))
	}
}

// Docker that doesn't answer leaves the app out.
func TestDockerDoesNotAnswer(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Apps", usb, w.app())
	w.start()
	w.docker.silent = true
	xs, _ := w.r.RunBackups([]string{id}, false)
	w.r.settle()
	d := w.details(xs[0].ID)
	if d.State == Done || d.Steps[0].State != Skipped || !strings.HasPrefix(d.Detail, "Notes was left out: Docker didn't answer. Its older backups are kept.") {
		t.Errorf("%s %q %+v", d.State, d.Detail, d.Steps)
	}
}

type linked struct{}

func (linked) Source() (boot.Source, error) {
	return boot.Source{Paths: []string{"/boot", "/etc/libvirt/qemu"}}, nil
}

// One of the settings' paths that is a link nothing can follow is left out,
// and told of.
func TestSettingsLinkBroken(t *testing.T) {
	w := newWorld(t)
	root := t.TempDir()
	if err := errors.Join(os.MkdirAll(filepath.Join(root, "boot", "config"), 0o755), os.MkdirAll(filepath.Join(root, "etc", "libvirt"), 0o755),
		os.Symlink("nowhere", filepath.Join(root, "etc", "libvirt", "qemu"))); err != nil {
		t.Fatal(err)
	}
	w.r.Host, w.r.System = &folders.Fake{Root: root}, linked{}
	yes := true
	id := w.backup("Nightly", w.disk("USB", "usb"), jobs.BackupInput{Settings: &yes})
	w.start()
	xs, _ := w.r.RunBackups([]string{id}, false)
	w.r.settle()
	d := w.details(xs[0].ID)
	const want = "/etc/libvirt/qemu wasn't backed up with this server's settings: it is a link that can't be followed."
	if d.State != Warnings || d.Detail != want || d.Steps[0].State != Warnings || d.Steps[0].Detail != want {
		t.Errorf("%s %q %+v", d.State, d.Detail, d.Steps[0])
	}
}

// Notes was stopped when the server went down, and Unraid doesn't start it.
func TestForgotten(t *testing.T) {
	w := newWorld(t)
	id := w.backup("Notes", w.disk("USB disk", "usb"), w.app())
	w.rs.block[w.notes] = true
	w.docker.stays = true
	w.r.Start()
	_, _ = w.r.RunBackups([]string{id}, true)
	<-w.rs.started
	if got := w.r.Forgotten(); len(got) != 0 {
		t.Errorf("while it is held: %q", got)
	}
	if err := w.r.Close(context.Background(), Shutdown); err != nil {
		t.Fatal(err)
	}
	r2 := w.reopen()
	w.docker.stays, w.docker.idle = false, true
	w.docker.set(apps.Docker{State: apps.Down, Starting: true})
	if got := r2.Forgotten(); len(got) != 0 {
		t.Errorf("Docker is starting: %q", got)
	}
	w.docker.set(apps.Docker{State: apps.On})
	for range 2 {
		if got := r2.Forgotten(); !slices.Equal(got, []string{notesID}) {
			t.Errorf("%q", got)
		}
	}
	w.docker.idle = false
	if got := r2.Forgotten(); len(got) != 0 {
		t.Errorf("it runs: %q", got)
	}
	// The owner stops it later.
	w.docker.idle = true
	if got := r2.Forgotten(); len(got) != 0 {
		t.Errorf("stopped by its owner: %q", got)
	}
}

// One that didn't run before its backup isn't missed after.
func TestIdleNotForgotten(t *testing.T) {
	w := newWorld(t)
	id := w.backup("Notes", w.disk("USB disk", "usb"), w.app())
	w.docker.idle = true
	w.start()
	_, _ = w.r.RunBackups([]string{id}, true)
	w.r.settle()
	if got := w.r.Forgotten(); len(got) != 0 {
		t.Errorf("%q", got)
	}
}
