package jobs

import (
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

// dests are the destinations there are, and whether each is confirmed.
type dests map[string]bool

func (d dests) Destination(id string) (string, bool, bool) {
	confirmed, ok := d[id]
	return strings.ToUpper(id), confirmed, ok
}

type folders struct{ wanted []string }

func (f *folders) Size(p string) (int64, int64, time.Time, bool) {
	if p == "/mnt/user/Films" {
		return 0, 0, time.Time{}, false
	}
	return 1000, 10, utc("2026-11-27T01:00:00Z"), true
}
func (f *folders) Want(paths ...string) { f.wanted = append(f.wanted, paths...) }
func (f *folders) Describe(p string) Folder {
	out := Folder{Path: p, Kind: "folder", Label: "Tank pool › " + path.Base(p)}
	if path.Dir(p) == "/mnt/user" {
		out.Kind, out.Label = "share", path.Base(p)
	}
	if p == "/mnt/user/Photos" {
		out.Apps = []string{"immich"}
	}
	return out
}
func (f *folders) Pickable(p string) error {
	if p == "/etc" {
		return refuse.Invalid("Not that.")
	}
	return nil
}

type apps struct{}

func (apps) Size(name string, _ []string) (int64, int64, bool) { return 200, 2, name == "immich" }

func (apps) First(id string) string { return map[string]string{"immich": "immich_db"}[id] }

type system struct{}

func (system) Size() (int64, int64, bool) { return 40, 4, true }

type runs struct {
	stored    map[string]bool
	discarded []string
	copy      CopyState
}

func (r *runs) Stored(b, d string) bool { return r.stored[b+"@"+d] }
func (r *runs) LastRun(kind, id string) any {
	if id == "server" {
		return map[string]string{"id": "r1", "state": "done"}
	}
	return nil
}
func (r *runs) CopyState(string) CopyState { return r.copy }
func (r *runs) LastSize(b, d string) (int64, bool) {
	return 1900, b == "server" && d == "usb"
}
func (r *runs) Discard(id string) error {
	if id == "broken" {
		return errors.New("no room")
	}
	r.discarded = append(r.discarded, id)
	return nil
}

func openIn(t *testing.T) (*Store, error) {
	t.Helper()
	db := repotest.Open(t, t.TempDir())
	s, err := Open(db.Config, db.Feed)
	if err == nil {
		s.Suffix = func() string { return "" }
	}
	return s, err
}

func open(t *testing.T) (*Store, *runs, *folders) {
	t.Helper()
	s, err := openIn(t)
	if err != nil {
		t.Fatal(err)
	}
	r, f := &runs{stored: map[string]bool{}}, &folders{}
	s.Destinations, s.Folders, s.Apps, s.System, s.Runs = dests{"usb": true, "b2": true, "nas": false}, f, apps{}, system{}, r
	s.now = func() time.Time { return utc("2026-11-27T09:00:00Z") }
	s.Zone = func() *time.Location { return time.FixedZone("server", 3600) }
	return s, r, f
}

func str(s string) *string { return &s }

func list[T any](v ...T) *[]T { return &v }

// must panics, failing the test, on a call that should have worked.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func detail(err error) string {
	if err == nil {
		return ""
	}
	return refuse.Words(err)
}

func TestCreateBackup(t *testing.T) {
	s, _, _ := open(t)
	b := must(s.CreateBackup(BackupInput{Name: str("  This server ")}))
	if b.ID != "this-server" || b.Name != "This server" || b.Settings || len(b.Apps) != 0 || b.DestinationID != "" ||
		!slices.Equal(b.Exclude, []string{"*.tmp", ".Trash-*", "Thumbs.db", ".DS_Store"}) ||
		b.Schedule != (Schedule{Daily, 4, "03:00", "sunday"}) || b.Keep != presets[Recommended] ||
		b.NotRunning != "nothing_included" || b.NextRun != nil {
		t.Errorf("defaults %+v", b)
	}
	b = must(s.UpdateBackup(b.ID, BackupInput{Settings: new(true)}, false))
	if b.NotRunning != "no_destination" {
		t.Errorf("no destination: %q", b.NotRunning)
	}
	b = must(s.UpdateBackup(b.ID, BackupInput{DestinationID: str("usb"), Name: str("Server")}, false))
	if b.ID != "this-server" || b.Name != "Server" || b.NotRunning != "" || b.NextRun == nil || !b.NextRun.Equal(utc("2026-11-28T02:00:00Z")) {
		t.Errorf("running %+v", b)
	}
	if _, err := s.CreateBackup(BackupInput{}); detail(err) != "Give the backup a name." {
		t.Errorf("no name: %v", err)
	}
}

func TestIDs(t *testing.T) {
	s, _, _ := open(t)
	s.Suffix = suffix
	for _, tc := range []struct{ name, id string }{
		{"Anna's school work", "anna-s-school-work"},
		{"Films & Music 2", "films-music-2"},
		{"日本", "backup"},
	} {
		b := must(s.CreateBackup(BackupInput{Name: str(tc.name)}))
		if ok := regexp.MustCompile("^" + tc.id + "-[a-z2-7]{4}$").MatchString(b.ID); !ok {
			t.Errorf("%s: %s", tc.name, b.ID)
		}
	}
	ends := []string{"aaaa", "bbbb", "cccc", "dddd"}
	s.Suffix = func() string { e := ends[0]; ends = ends[1:]; return e }
	if err := s.Used([]string{"nightly-bbbb"}); err != nil {
		t.Fatal(err)
	}
	if b := must(s.CreateBackup(BackupInput{Name: str("Nightly")})); b.ID != "nightly-aaaa" {
		t.Error(b.ID)
	}
	if err := s.RemoveBackup("nightly-aaaa", false); err != nil {
		t.Fatal(err)
	}
	again, err := Open(s.conf, s.feed)
	if err != nil {
		t.Fatal(err)
	}
	ends = append([]string{"aaaa"}, ends...)
	again.Suffix = s.Suffix
	if b := must(again.CreateBackup(BackupInput{Name: str("Nightly")})); b.ID != "nightly-cccc" || len(again.Backups()) != 4 {
		t.Errorf("a removed backup's id and another server's: %s, %d backups", b.ID, len(again.Backups()))
	}
}

func TestServerID(t *testing.T) {
	for name, want := range map[string]string{"Tower": "tower", "My Server_2": "my-server-2", "": "server"} {
		if id := ServerID(name); !regexp.MustCompile("^" + want + "-[a-z2-7]{4}$").MatchString(id) {
			t.Errorf("%q: %s", name, id)
		}
	}
}

func TestBackupRefused(t *testing.T) {
	s, _, _ := open(t)
	must(s.CreateBackup(BackupInput{Name: str("Documents"), Folders: list("/mnt/user/Documents")}))
	for _, tc := range []struct {
		in   BackupInput
		want string
	}{
		{BackupInput{Name: str(" ")}, "Give the backup a name."},
		{BackupInput{Name: str(strings.Repeat("é", 61))}, "A backup's name is at most 60 characters."},
		{BackupInput{Name: str("documents")}, "There is already a backup called documents."},
		{BackupInput{Apps: list(App{ID: "immich", Mode: ModeStop}, App{ID: "immich", Mode: ModeKeep})}, "immich is in this backup twice."},
		{BackupInput{Apps: list(App{ID: "immich", Mode: "pause"})}, "immich is either stopped while it is backed up or kept running."},
		{BackupInput{Apps: list(App{ID: "vm:Home", Mode: "keep"})}, "Home is shut down, paused or read from a snapshot while it is backed up."},
		{BackupInput{Apps: list(App{ID: "vm:Home", Mode: "stop", Commands: map[string]string{"": "ls"}})}, "No command can be run in Home, as it is a virtual machine."},
		{BackupInput{Apps: list(App{ID: "vm:a,b", Mode: "stop"})}, "a,b has a character in its name that a backup can't be found by. Rename the virtual machine without it."},
		{BackupInput{Apps: list(App{ID: "vm:Home", Mode: "stop"}, App{ID: "vm:Home", Mode: "pause"})}, "vm:Home is in this backup twice."},
		{BackupInput{Apps: list(App{ID: "immich", Mode: ModeStop, Skip: []string{"cache"}})}, "What immich leaves out is named by its folder on this server."},
		{BackupInput{Folders: list("mnt/user/Films")}, "mnt/user/Films isn't a full path, from /."},
		{BackupInput{Folders: list("/mnt/user/Films", "/mnt/user/Films/")}, "Films is in this backup twice."},
		{BackupInput{Folders: list("/mnt/tank", "/mnt/tank/vms")}, "Tank pool › tank is already in this backup, with everything in it."},
		{BackupInput{Folders: list("/mnt/tank/vms", "/mnt/tank")}, "Tank pool › vms is inside Tank pool › tank, which is backed up with everything in it."},
		{BackupInput{Folders: list("/etc")}, "Not that."},
		{BackupInput{Apps: list(App{ID: "immich", Mode: ModeKeep, Commands: map[string]string{"immich_db": "dump", "immich": strings.Repeat("x", 2001)}})}, "The command before immich's backup is at most 2,000 characters."},
		{BackupInput{Exclude: list("*.iso", "")}, "An exclusion can't be empty."},
		{BackupInput{Exclude: list("a\nb")}, "An exclusion is one line of text."},
		{BackupInput{Exclude: list("*.iso", "*.iso")}, "*.iso is excluded twice."},
		{BackupInput{DestinationID: str("gone")}, "There is no destination gone."},
		{BackupInput{DestinationID: str("nas")}, "NAS can't be used until you confirm its recovery key is saved."},
		{BackupInput{Schedule: &Schedule{Frequency: Hourly, Every: 5}}, "Hourly runs every 1, 2, 3, 4, 6 or 12 hours."},
		{BackupInput{Keep: &Keep{Preset: Same}}, "Only a copy keeps backups the same as where they come from."},
		{BackupInput{ExtraOptions: str("--host=other")}, "--host is set by this server itself, so it can't be an extra option."},
		{BackupInput{ExtraOptions: str("--files-from /x")}, "--files-from isn't an option a backup can have."},
		{BackupInput{ExtraOptions: str(strings.Repeat("-v ", 400))}, "The extra options are too long: 1,000 characters at most."},
	} {
		in := tc.in
		if in.Name == nil {
			in.Name = str("Films")
		}
		if _, err := s.CreateBackup(in); detail(err) != tc.want {
			t.Errorf("%q, want %q", detail(err), tc.want)
		}
	}
	if _, err := s.UpdateBackup("nope", BackupInput{}, false); refuse.Problem(err).Status != http.StatusNotFound {
		t.Errorf("unknown: %v", err)
	}
	if n := len(s.Backups()); n != 1 {
		t.Errorf("%d backups after refusals", n)
	}
}

func TestUpdateBackup(t *testing.T) {
	s, _, _ := open(t)
	b := must(s.CreateBackup(BackupInput{Name: str("Films"), Folders: list("/mnt/user/Films/"), DestinationID: str("usb")}))
	b = must(s.UpdateBackup(b.ID, BackupInput{Schedule: &Schedule{Frequency: Weekly, Day: "saturday"}}, false))
	if b.Schedule != (Schedule{Weekly, 4, "03:00", "saturday"}) || !slices.Equal(b.Backup.Folders, []string{"/mnt/user/Films"}) {
		t.Errorf("weekly %+v", b.Backup)
	}
	b = must(s.UpdateBackup(b.ID, BackupInput{Schedule: &Schedule{Frequency: Hourly}, Keep: &Keep{Preset: More}}, false))
	if b.Schedule != (Schedule{Hourly, 4, "03:00", "saturday"}) || b.Keep != presets[More] || !b.NextRun.Equal(utc("2026-11-27T11:00:00Z")) {
		t.Errorf("hourly %+v %s", b.Backup, b.NextRun)
	}
	b = must(s.UpdateBackup(b.ID, BackupInput{ExtraOptions: str(" --read-concurrency 4 ")}, false))
	if b.ExtraOptions != "--read-concurrency 4" {
		t.Errorf("extra options %q", b.ExtraOptions)
	}
}

func TestChangeDestination(t *testing.T) {
	s, r, _ := open(t)
	b := must(s.CreateBackup(BackupInput{Name: str("Server"), Settings: new(true), DestinationID: str("usb")}))
	other := must(s.CreateBackup(BackupInput{Name: str("Other"), Settings: new(true), DestinationID: str("usb")}))
	c := must(s.CreateCopy(CopyInput{FromID: str("usb"), ToID: str("b2"), All: new(false), BackupIDs: list(b.ID, other.ID)}))
	must(s.UpdateBackup(other.ID, BackupInput{DestinationID: str("b2")}, false))
	r.stored["server@usb"] = true
	_, err := s.UpdateBackup(b.ID, BackupInput{DestinationID: str("b2")}, false)
	if refuse.Problem(err).Status != http.StatusConflict ||
		detail(err) != "Server's backups so far stay on USB, and it starts again on B2. Confirm the change first." {
		t.Errorf("unasked: %v", err)
	}
	must(s.UpdateBackup(b.ID, BackupInput{DestinationID: str("")}, false))
	must(s.UpdateBackup(b.ID, BackupInput{DestinationID: str("usb")}, false))
	must(s.UpdateBackup(b.ID, BackupInput{DestinationID: str("b2")}, true))
	if got := must(s.ShowCopy(c.ID)); len(got.BackupIDs) != 0 || got.State != "nothing_to_copy" {
		t.Errorf("the copy still has %q, %s", got.BackupIDs, got.State)
	}
}

func TestShowBackup(t *testing.T) {
	s, _, f := open(t)
	b := must(s.CreateBackup(BackupInput{Name: str("Server"), Settings: new(true), DestinationID: str("usb"),
		Apps:    list(App{ID: "immich", Mode: ModeStop, Skip: []string{"/mnt/user/thumbs", "/mnt/user/cache", "/mnt/user/thumbs"}}, App{ID: "paperless", Mode: ModeKeep}),
		Folders: list("/mnt/user/Photos", "/mnt/user/Films", "/mnt/tank/vms")}))
	b = must(s.ShowBackup(b.ID))
	if !slices.Equal(b.Apps[0].Skip, []string{"/mnt/user/cache", "/mnt/user/thumbs"}) || b.Apps[1].Skip != nil {
		t.Errorf("left out: %+v", b.Apps)
	}
	again, err := Open(s.conf, s.feed)
	if err != nil {
		t.Fatal(err)
	}
	if kept, _ := again.Backup(b.ID); !slices.Equal(kept.Apps[0].Skip, b.Apps[0].Skip) || kept.Apps[1].Skip != nil {
		t.Errorf("left out after a restart: %+v", kept.Apps)
	}
	want := []Folder{
		{Path: "/mnt/user/Photos", Kind: "share", Label: "Photos", Apps: []string{"immich"}},
		{Path: "/mnt/user/Films", Kind: "share", Label: "Films"},
		{Path: "/mnt/tank/vms", Kind: "folder", Label: "Tank pool › vms"},
	}
	for i, got := range b.Folders {
		measured := got.Size != nil && *got.Size == 1000 && *got.Files == 10 && got.Measured.Equal(utc("2026-11-27T01:00:00Z"))
		got.Size, got.Files, got.Measured = nil, nil, nil
		if !reflect.DeepEqual(got, want[i]) || measured != (got.Path != "/mnt/user/Films") {
			t.Errorf("folder %d: %+v, measured %v", i, got, measured)
		}
	}
	if b.Size != 2240 || b.Files != 26 || b.LastRun == nil || b.LastSize == nil || *b.LastSize != 1900 || b.ID != "server" || len(f.wanted) != 6 {
		t.Errorf("%d bytes, %d files, last %v, wanted %q", b.Size, b.Files, b.LastRun, f.wanted)
	}
}

// TestCommandsBefore: the one command an app had in an earlier release still
// runs in the container it did, and is saved as one of several.
func TestCommandsBefore(t *testing.T) {
	db := repotest.Open(t, t.TempDir())
	const old = `[{"id":"server","name":"Server","settings":false,"apps":[{"id":"immich","mode":"stop","skip":["/mnt/user/thumbs"],"command":"dump"},` +
		`{"id":"media","mode":"keep","command":"dump all","container":"media-db-1"},{"id":"paperless","mode":"keep","command":"export"},{"id":"container:plex","mode":"stop"}],"folders":[],"exclude":[],` +
		`"schedule":{"frequency":"daily","time":"03:00"},"keep":{"preset":"recommended","days":7,"weeks":4,"months":12,"years":0},"since":"2026-11-27T09:00:00Z"}]`
	if err := db.Config.Write(map[string]any{config.Backups: json.RawMessage(old)}); err != nil {
		t.Fatal(err)
	}
	s := must(Open(db.Config, db.Feed))
	s.Apps = apps{}
	want := []App{
		{ID: "immich", Mode: ModeStop, Skip: []string{"/mnt/user/thumbs"}, Commands: map[string]string{"": "dump"}},
		{ID: "media", Mode: ModeKeep, Commands: map[string]string{"media-db-1": "dump all"}},
		{ID: "paperless", Mode: ModeKeep, Commands: map[string]string{"": "export"}},
		{ID: "container:plex", Mode: ModeStop},
	}
	if b, _ := s.Backup("server"); !reflect.DeepEqual(b.Apps, want) {
		t.Errorf("read as %+v", b.Apps)
	}
	// The first container is known only of immich.
	want[0].Commands = map[string]string{"immich_db": "dump"}
	if v := must(s.ShowBackup("server")); !reflect.DeepEqual(v.Apps, want) {
		t.Errorf("shown as %+v", v.Apps)
	}
	want[1].Commands = map[string]string{"media-db-1": "dump all", "media-web-1": "sync"}
	must(s.UpdateBackup("server", BackupInput{Apps: &want}, false))
	again := must(Open(db.Config, db.Feed))
	if b, _ := again.Backup("server"); !reflect.DeepEqual(b.Apps, want) {
		t.Errorf("saved as %+v", b.Apps)
	}
}

func TestOnChange(t *testing.T) {
	s, _, _ := open(t)
	n := 0
	s.OnChange(func() {
		n++
		s.Backups()
	})
	b := must(s.CreateBackup(BackupInput{Name: str("Server")}))
	must(s.UpdateBackup(b.ID, BackupInput{Settings: new(true)}, false))
	s.Touch(KindBackup, b.ID)
	if n != 2 {
		t.Errorf("told %d times", n)
	}
}

func TestRemoveBackup(t *testing.T) {
	s, r, _ := open(t)
	for _, name := range []string{"Server", "Broken"} {
		must(s.CreateBackup(BackupInput{Name: str(name), Settings: new(true), DestinationID: str("usb")}))
	}
	c := must(s.CreateCopy(CopyInput{FromID: str("usb"), ToID: str("b2"), All: new(false), BackupIDs: list("server")}))
	if err := s.RemoveBackup("server", true); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveBackup("broken", true); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Errorf("a failed delete: %v", err)
	}
	if _, ok := s.Backup("broken"); ok || !slices.Equal(r.discarded, []string{"server"}) || len(must(s.ShowCopy(c.ID)).BackupIDs) != 0 {
		t.Errorf("discarded %q", r.discarded)
	}
	if err := s.RemoveBackup("server", false); refuse.Problem(err).Status != http.StatusNotFound {
		t.Errorf("twice: %v", err)
	}
}

func TestCopies(t *testing.T) {
	s, r, _ := open(t)
	for _, name := range []string{"Server", "Films"} {
		must(s.CreateBackup(BackupInput{Name: str(name), Settings: new(true), DestinationID: str("usb")}))
	}
	must(s.CreateBackup(BackupInput{Name: str("Docs"), Settings: new(true), DestinationID: str("b2")}))
	c := must(s.CreateCopy(CopyInput{FromID: str("usb"), ToID: str("b2")}))
	if !strings.HasPrefix(c.ID, "c-") || c.Name != "" || !c.All || c.When.Mode != ModeAfter || c.When.Schedule.Time != "05:00" ||
		c.Keep.Preset != Same || !slices.Equal(c.Carries, []string{"server", "films"}) || c.State != "not_run" || c.NextRun != nil {
		t.Errorf("defaults %+v", c)
	}
	for _, tc := range []struct {
		in   CopyInput
		want string
	}{
		{CopyInput{ToID: str("b2")}, "Choose the destination the copy takes backups from."},
		{CopyInput{FromID: str("usb")}, "Choose the destination the copy sends backups to."},
		{CopyInput{FromID: str("usb"), ToID: str("usb")}, "From and to have to be two different destinations."},
		{CopyInput{FromID: str("usb"), ToID: str("b2")}, "There is already a copy from USB to B2."},
		{CopyInput{FromID: str("b2"), ToID: str("nas")}, "NAS can't be used until you confirm its recovery key is saved."},
		{CopyInput{FromID: str("b2"), ToID: str("usb"), BackupIDs: list("server")}, "Server doesn't back up to B2."},
		{CopyInput{FromID: str("b2"), ToID: str("usb"), BackupIDs: list("nope")}, "There is no backup nope."},
		{CopyInput{FromID: str("b2"), ToID: str("usb"), BackupIDs: list("docs", "docs")}, "Docs is chosen twice."},
		{CopyInput{FromID: str("b2"), ToID: str("usb"), Name: str(strings.Repeat("x", 61))}, "A copy's name is at most 60 characters."},
		{CopyInput{FromID: str("b2"), ToID: str("usb"), When: &When{Mode: "nightly"}}, "A copy runs after each backup, on its own schedule, or only when you ask."},
		{CopyInput{FromID: str("b2"), ToID: str("usb"), ExtraOptions: str("--read-concurrency 4")}, "--read-concurrency isn't an option a copy can have."},
	} {
		if _, err := s.CreateCopy(tc.in); detail(err) != tc.want {
			t.Errorf("%q, want %q", detail(err), tc.want)
		}
	}
	back := must(s.CreateCopy(CopyInput{FromID: str("b2"), ToID: str("usb"), All: new(false), BackupIDs: list("docs"),
		When: &When{Mode: ModeSchedule, Schedule: Schedule{Frequency: Weekly}}, Keep: &Keep{Custom, 0, 4, 24, 0}}))
	if !slices.Equal(back.Carries, []string{"docs"}) || back.When.Schedule != (Schedule{Weekly, 4, "05:00", "sunday"}) ||
		!back.NextRun.Equal(utc("2026-11-29T04:00:00Z")) || back.Keep != (Keep{Custom, 0, 4, 24, 0}) {
		t.Errorf("the other way %+v", back)
	}
	r.copy = CopyState{State: "behind", Waiting: 3, Problem: "B2 refused the access key.", UpTo: utc("2026-11-23T03:04:00Z")}
	back = must(s.UpdateCopy(back.ID, CopyInput{Name: str("Docs home"), FromID: str("b2")}))
	if back.Name != "Docs home" || len(back.BackupIDs) != 1 || back.State != "behind" || back.Waiting != 3 || !back.UpTo.Equal(utc("2026-11-23T03:04:00Z")) {
		t.Errorf("renamed %+v", back)
	}
	if _, err := s.UpdateCopy(c.ID, CopyInput{Name: str("docs HOME")}); detail(err) != "There is already a copy called docs HOME." {
		t.Errorf("a name twice: %v", err)
	}
	if _, err := s.UpdateCopy(back.ID, CopyInput{ToID: str("b2"), FromID: str("usb")}); detail(err) != "There is already a copy from USB to B2." {
		t.Errorf("turned round onto another: %v", err)
	}
}

func TestFromClearsChosen(t *testing.T) {
	s, r, _ := open(t)
	s.Destinations = dests{"usb": true, "b2": true, "nas": true}
	must(s.CreateBackup(BackupInput{Name: str("Docs"), Settings: new(true), DestinationID: str("b2")}))
	c := must(s.CreateCopy(CopyInput{FromID: str("b2"), ToID: str("usb"), All: new(false), BackupIDs: list("docs")}))
	r.copy = CopyState{State: "queued"}
	c = must(s.UpdateCopy(c.ID, CopyInput{FromID: str("nas")}))
	if len(c.BackupIDs) != 0 || c.State != "queued" {
		t.Errorf("%+v", c)
	}
	r.copy = CopyState{}
	if c = must(s.ShowCopy(c.ID)); c.State != "nothing_to_copy" {
		t.Errorf("%s", c.State)
	}
}

func TestDetach(t *testing.T) {
	s, _, _ := open(t)
	must(s.CreateBackup(BackupInput{Name: str("Server"), Settings: new(true), DestinationID: str("usb")}))
	must(s.CreateBackup(BackupInput{Name: str("Docs"), Settings: new(true), DestinationID: str("b2")}))
	must(s.CreateCopy(CopyInput{FromID: str("b2"), ToID: str("usb")}))
	must(s.CreateCopy(CopyInput{FromID: str("usb"), ToID: str("b2")}))
	if err := s.Detach("usb"); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.Backup("server"); b.DestinationID != "" || len(s.Copies()) != 0 {
		t.Errorf("%+v, %d copies", b, len(s.Copies()))
	}
}

func TestEvents(t *testing.T) {
	db := repotest.Open(t, t.TempDir())
	s, err := Open(db.Config, db.Feed)
	if err != nil {
		t.Fatal(err)
	}
	s.Suffix = func() string { return "" }
	must(s.CreateBackup(BackupInput{Name: str("Server"), DestinationID: str("usb")}))
	c := must(s.CreateCopy(CopyInput{FromID: str("usb"), ToID: str("b2"), All: new(false), BackupIDs: list("server")}))
	if err := s.RemoveBackup("server", false); err != nil {
		t.Fatal(err)
	}
	s.FolderMeasured("/nowhere")
	event := func(typ, kind, id string) repotest.Event {
		return repotest.Event{Type: typ, Subject: id, Payload: `{"id":"` + id + `","kind":"` + kind + `"}`}
	}
	want := []repotest.Event{
		event("job.changed", "backup", "server"), event("job.changed", "copy", c.ID),
		event("job.removed", "backup", "server"), event("job.changed", "copy", c.ID),
	}
	if got := db.Events(); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestFolderKey(t *testing.T) {
	if k := FolderKey("/mnt/user/Documents/"); k != FolderKey("/mnt/user/Documents") || len(k) != 16 || k == FolderKey("/mnt/user/documents") {
		t.Errorf("%s", k)
	}
	if BackupTag("server") != "backup:server" {
		t.Error(BackupTag("server"))
	}
}

func TestSince(t *testing.T) {
	s, _, _ := open(t)
	now := time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	made := must(s.CreateBackup(BackupInput{Name: str("Server"), Settings: new(true)})).Since
	now = now.Add(time.Hour)
	on := must(s.UpdateBackup("server", BackupInput{DestinationID: str("usb")}, false)).Since
	now = now.Add(time.Hour)
	renamed := must(s.UpdateBackup("server", BackupInput{Name: str("This server")}, false)).Since
	if !on.Equal(made.Add(time.Hour)) || !renamed.Equal(on) {
		t.Errorf("made %v, given a destination %v, renamed %v", made, on, renamed)
	}
	if f, err := load(s.conf); err != nil || !f.Backups[0].Since.Equal(on) {
		t.Errorf("kept %+v %v", f.Backups, err)
	}
}
