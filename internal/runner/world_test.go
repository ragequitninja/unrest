package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/settings"
)

// engine is restic's Fake with backups that can block until stopped,
// files that can't be read, and what a check finds.
type engine struct {
	*restic.Fake
	mu      sync.Mutex
	block   map[string]bool
	started chan string
	unread  map[string]string
	broken  map[string]bool
	found   restic.CheckResult
	pruned  []restic.PruneOptions
}

func (e *engine) Backup(ctx context.Context, r restic.Repo, paths []string, o restic.BackupOptions, progress func(restic.Progress)) (restic.BackupSummary, error) {
	e.mu.Lock()
	block, broken, msg := e.block[paths[0]], e.broken[paths[0]], e.unread[paths[0]]
	e.mu.Unlock()
	if block {
		e.started <- paths[0]
		<-ctx.Done()
		return restic.BackupSummary{}, fmt.Errorf("restic backup: %w", ctx.Err())
	}
	if broken {
		return restic.BackupSummary{}, &restic.Error{Op: "backup", Message: "unable to save snapshot", Stderr: "Fatal: unable to save snapshot"}
	}
	sum, err := e.Fake.Backup(ctx, r, paths, o, progress)
	if msg != "" && err == nil {
		sum.Unreadable = []restic.FileError{{Path: paths[0] + "/secret.txt", Message: msg}}
		sum.UnreadableCount = 1
		err = &restic.Error{Op: "backup", Kind: restic.Incomplete, Code: 3}
	}
	return sum, err
}

func (e *engine) Prune(ctx context.Context, r restic.Repo, o restic.PruneOptions) (restic.PruneSummary, error) {
	e.mu.Lock()
	e.pruned = append(e.pruned, o)
	e.mu.Unlock()
	if _, err := e.Fake.Prune(ctx, r, o); err != nil {
		return restic.PruneSummary{}, err
	}
	return restic.PruneSummary{FreedBytes: 4000, RemainingBytes: 9000, RemainingUnused: 300, RepackBytes: 2000}, nil
}

func (e *engine) Check(ctx context.Context, r restic.Repo, pct float64) (restic.CheckResult, error) {
	c, err := e.Fake.Check(ctx, r, pct)
	if err != nil {
		return restic.CheckResult{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.found.Damaged() {
		return e.found, nil
	}
	return c, nil
}

// storage is this server's storage as a test sets it; a folder in away isn't
// there.
type storage struct {
	user  string
	mu    sync.Mutex
	away  map[string]bool
	kept  map[string]int64
	reads map[string]folders.Reading
	never []string
	// refuse has why a folder isn't allowed.
	refuse map[string]string
	// others are mounted inside, pools keep part of every folder, and without
	// aren't there.
	others, pools, without []string
}

func (s *storage) There(paths []string) bool {
	return !slices.ContainsFunc(paths, func(p string) bool { return !s.Available(p) })
}

func (s *storage) Available(p string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for a := range s.away {
		if within(p, a) {
			return false
		}
	}
	return true
}

func (s *storage) Resolve(p string) (string, bool)  { return p, false }
func (s *storage) Reading(p string) folders.Reading { return s.reads[p] }
func (s *storage) Allowed(p string) error {
	if why := s.refuse[p]; why != "" {
		return refuse.Invalid(s.Label(p) + " can't be backed up. " + why)
	}
	return nil
}
func (s *storage) AllowedPart(p string) error { return s.Allowed(p) }

func (s *storage) Never() []string       { return append(slices.Clone(s.never), s.others...) }
func (s *storage) Others() []string      { return s.others }
func (s *storage) Pools(string) []string { return s.pools }
func (s *storage) Without(_ string, had []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.without), func(d string) bool {
		pool, isPool := strings.CutSuffix(d, " pool")
		return isPool && !slices.Contains(had, pool)
	})
}
func (s *storage) Label(p string) string {
	rel, _ := filepath.Rel(filepath.Dir(s.user), p)
	return strings.ReplaceAll(rel, "/", " › ")
}
func (s *storage) Size(string) (int64, int64, time.Time, bool) { return 0, 0, time.Time{}, false }
func (s *storage) Record(p string, bytes, _ int64, _ time.Time) {
	s.mu.Lock()
	s.kept[p] = bytes
	s.mu.Unlock()
}

// event is a disk that comes or goes.
func (w *world) event(kind folders.EventKind, paths ...string) {
	w.st.mu.Lock()
	for _, p := range paths {
		if kind == folders.Unmounted {
			w.st.away[p] = true
		} else {
			delete(w.st.away, p)
		}
	}
	w.st.mu.Unlock()
	w.r.OnStorage(folders.Event{Kind: kind, Paths: paths})
}

type fakeArray struct {
	mu sync.Mutex
	st array.Status
}

func (a *fakeArray) Status() array.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st
}

func (a *fakeArray) set(st array.Status) {
	a.mu.Lock()
	a.st = st
	a.mu.Unlock()
}

// notesID is the one app of the tests.
const (
	notesID   = "container:notes"
	machineID = "vm:Home"
)

// docker is Docker with one app, Notes, which keeps its state in a folder and
// a volume, and another in a volume that isn't on this server.
type docker struct {
	mu    sync.Mutex
	state apps.Docker
	paths []string
	calls []string
	stays bool
	// silent has Docker not answer, and unread is why what it is asked to hold
	// can't be read.
	silent bool
	unread error
	// idle is whether Notes doesn't run.
	idle bool
	// ready fails getting Notes ready, start starting it again.
	ready, start error
}

func (d *docker) set(st apps.Docker) {
	d.mu.Lock()
	d.state = st
	d.mu.Unlock()
}

func (d *docker) Docker() apps.Docker {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

func (d *docker) VMs() apps.Docker { return apps.Docker{State: apps.On} }

func (d *docker) Title(id string) string {
	return map[string]string{notesID: "Notes", machineID: "Home"}[id]
}

func (d *docker) Source(id string, skip []string) (apps.Source, error) {
	if id == machineID {
		return apps.Source{Title: "Home", Live: true, Paths: d.paths[:1]}, nil
	}
	if id != notesID {
		return apps.Source{}, refuse.Missing("There is no app called " + id + ".")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return apps.Source{Title: "Notes", Live: d.state.State == apps.On,
		Paths:      slices.DeleteFunc(slices.Clone(d.paths), func(p string) bool { return slices.Contains(skip, p) }),
		Unreadable: []apps.Part{{Kind: apps.PartUnsupported, Label: "nfs", Reason: "Its files aren't kept on this server."}}}, nil
}

func (d *docker) Live(string) bool  { return d.Docker().State == apps.On }
func (d *docker) Holds(string) bool { return d.stays }
func (d *docker) Idle(string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.idle
}

func (d *docker) called(c string) {
	d.mu.Lock()
	d.calls = append(d.calls, c)
	d.mu.Unlock()
}

func (d *docker) Calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.calls)
}

func (d *docker) Hold(ctx context.Context, id string, how apps.How, out io.Writer, back func(context.Context) error) (error, error) {
	if d.silent {
		return fmt.Errorf("%w: timeout", apps.ErrNoAnswer), nil
	}
	if d.unread != nil {
		return d.unread, nil
	}
	for _, in := range slices.Sorted(maps.Keys(how.Commands)) {
		d.called("exec " + in + " " + how.Commands[in])
		_, _ = io.WriteString(out, "dumped\n")
	}
	stops := how.Mode == apps.Stop && d.Docker().State == apps.On
	if stops {
		d.called("stop " + id)
	}
	err := errors.Join(d.ready, back(ctx))
	switch {
	case !stops:
		return err, nil
	case d.stays:
		return err, apps.ErrStays
	}
	d.called("start " + id)
	return err, d.start
}

type system struct{ err error }

func (s system) Source() (boot.Source, error) {
	return boot.Source{Paths: []string{"/boot", "/etc/libvirt/qemu"}, Exclude: []string{"/boot/previous"}}, s.err
}

type places struct {
	mu sync.Mutex
	m  map[string]dest.Place
}

func (p *places) Makes(string) error { return nil }

func (p *places) Place(path string) (dest.Place, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pl, ok := p.m[path]
	return pl, ok
}

func (p *places) set(path string, there bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if there {
		p.m[path] = dest.Place{Label: "WD Elements", USB: true}
	} else {
		delete(p.m, path)
	}
}

type tuner struct {
	mu  sync.Mutex
	got []restic.Settings
}

func (t *tuner) Set(s restic.Settings) {
	t.mu.Lock()
	t.got = append(t.got, s)
	t.mu.Unlock()
}

func (t *tuner) last() restic.Settings {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.got[len(t.got)-1]
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func (c *clock) add(d time.Duration) { c.set(c.Now().Add(d)) }

// world is a server for the runner: a disk destination on a USB disk, shares
// under user, and Docker with Notes.
type world struct {
	t      *testing.T
	tmp    string
	dir    string
	store  *repotest.Store
	db     *repository.Repository
	r      *Runner
	rs     *engine
	ds     *dest.Store
	js     *jobs.Store
	ss     *settings.Store
	st     *storage
	array  *fakeArray
	places *places
	docker *docker
	tuner  *tuner
	clock  *clock
	user   string
	notes  string
}

// server is this server's id.
const server = "tower-k7qd"

var monday = time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)

func newWorld(t *testing.T) *world {
	t.Helper()
	tmp := t.TempDir()
	w := &world{t: t, tmp: tmp, dir: filepath.Join(tmp, "state"), clock: &clock{t: monday}}
	w.user = filepath.Join(tmp, "mnt", "user")
	w.notes = filepath.Join(w.user, "appdata", "notes")
	for _, d := range []string{filepath.Join(tmp, "usb"), filepath.Join(w.user, "Documents"), filepath.Join(w.user, "Photos"), w.notes} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.rs = &engine{Fake: &restic.Fake{Files: map[string]string{
		filepath.Join(w.user, "Documents", "tax.pdf"): "receipts",
		filepath.Join(w.user, "Photos", "cat.jpg"):    "a cat",
		filepath.Join(w.notes, "notes.db"):            "notes",
	}}, block: map[string]bool{}, started: make(chan string, 1), unread: map[string]string{}, broken: map[string]bool{}}
	w.st = &storage{user: w.user, away: map[string]bool{}, kept: map[string]int64{}, reads: map[string]folders.Reading{}}
	w.array = &fakeArray{st: array.Status{State: array.Started}}
	w.places = &places{m: map[string]dest.Place{}}
	w.places.set(filepath.Join(tmp, "usb"), true)
	w.tuner = &tuner{}
	w.docker = &docker{state: apps.Docker{State: apps.On}, paths: []string{w.notes, w.volume()}}
	w.store = repotest.Open(t, w.dir)
	w.db = w.store.Repo
	r, err := New(w.db)
	if err != nil {
		t.Fatal(err)
	}
	if w.js, err = jobs.Open(w.store.Config, w.store.Feed); err != nil {
		t.Fatal(err)
	}
	w.js.Suffix = func() string { return "" }
	w.js.Runs = r
	o := w.destOptions()
	o.Restic, o.Places, o.Runner = w.rs, w.places, r
	if w.ds, err = dest.New(o); err != nil {
		t.Fatal(err)
	}
	if w.ss, err = settings.Open(w.store.Config, w.store.Feed); err != nil {
		t.Fatal(err)
	}
	w.ss.Activity = r
	r.Restic, r.Tuner, r.Dest, r.Jobs, r.Settings = w.rs, w.tuner, w.ds, w.js, w.ss
	r.Storage, r.Array, r.Apps, r.System, r.Feed, r.Server = w.st, w.array, w.docker, system{}, w.store.Feed, server
	r.Now, r.Zone = w.clock.Now, func() *time.Location { return time.UTC }
	r.Base = restic.Settings{Bin: "restic"}
	w.r = r
	return w
}

func (w *world) destOptions() dest.Options {
	return dest.Options{Config: w.store.Config, Repo: w.db, Secrets: filepath.Join(w.dir, "secrets"), Temp: filepath.Join(w.dir, "tmp"),
		Feed: w.store.Feed, Now: w.clock.Now, Host: server}
}

func (w *world) volume() string { return filepath.Join(w.tmp, "volumes", "notes_data") }

// start starts the runner, stopping it when the test ends.
func (w *world) start() {
	w.r.Start()
	w.t.Cleanup(func() { _ = w.r.Close(context.Background(), Shutdown) })
}

// skip moves the clock on without the runs that would have fallen due.
func (w *world) skip(d time.Duration) {
	w.t.Helper()
	if err := w.ss.Pause(); err != nil {
		w.t.Fatal(err)
	}
	w.clock.add(d)
}

// disk adds a confirmed destination on a disk of this server.
func (w *world) disk(name, place string) string {
	w.t.Helper()
	ctx := context.Background()
	p := filepath.Join(w.tmp, place)
	if err := os.MkdirAll(p, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.places.set(p, true)
	c, err := w.ds.Create(ctx, dest.NewInput{Input: dest.Input{Name: name, Kind: dest.Disk, Disk: &dest.DiskDetails{Place: p, Folder: "backups"}}})
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.ds.ConfirmKey(ctx, c.Destination.ID, ""); err != nil {
		w.t.Fatal(err)
	}
	return c.Destination.ID
}

// cloud adds a confirmed destination on S3-compatible storage.
func (w *world) cloud(name string) string {
	w.t.Helper()
	ctx := context.Background()
	c, err := w.ds.Create(ctx, dest.NewInput{Input: dest.Input{Name: name, Kind: dest.S3, S3: &dest.S3Details{
		Provider: "other", Address: "s3.example.org", Bucket: "b", Folder: "f", AccessKeyID: "AK", SecretAccessKey: "secret",
	}}})
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.ds.ConfirmKey(ctx, c.Destination.ID, ""); err != nil {
		w.t.Fatal(err)
	}
	return c.Destination.ID
}

func (w *world) backup(name, destID string, in jobs.BackupInput) string {
	w.t.Helper()
	in.Name, in.DestinationID = &name, &destID
	b, err := w.js.CreateBackup(in)
	if err != nil {
		w.t.Fatal(err)
	}
	return b.ID
}

func (w *world) copy(from, to, mode string) string {
	w.t.Helper()
	c, err := w.js.CreateCopy(jobs.CopyInput{FromID: &from, ToID: &to, When: &jobs.When{Mode: mode}})
	if err != nil {
		w.t.Fatal(err)
	}
	return c.ID
}

func (w *world) folders(paths ...string) jobs.BackupInput {
	return jobs.BackupInput{Folders: &paths}
}

// settle waits until nothing runs and nothing is queued to.
func (r *Runner) settle() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for r.cur != nil || slices.ContainsFunc(r.queue, func(x *run) bool { return x.State == Queued }) {
		r.idle.Wait()
	}
}

// details is a run's details, failing the test when there is none.
func (w *world) details(id string) Details {
	w.t.Helper()
	d, err := w.r.Details(id)
	if err != nil {
		w.t.Fatal(err)
	}
	return d
}

func (w *world) logged(d Details, text string) bool {
	return slices.ContainsFunc(d.Log, func(l LogLine) bool { return strings.Contains(l.Text, text) })
}

func states(steps []Step) []string {
	var out []string
	for _, s := range steps {
		out = append(out, s.State)
	}
	return out
}

func calls(f *restic.Fake, op string) int {
	n := 0
	for _, c := range f.Calls() {
		if strings.HasPrefix(c, op+" ") {
			n++
		}
	}
	return n
}

// reopen is a second runner on w's state folder, as after a restart.
func (w *world) reopen() *Runner {
	w.t.Helper()
	db := repotest.Open(w.t, w.dir)
	r, err := New(db.Repo)
	if err != nil {
		w.t.Fatal(err)
	}
	o := w.r
	r.Restic, r.Tuner, r.Dest, r.Jobs, r.Settings = o.Restic, o.Tuner, o.Dest, o.Jobs, o.Settings
	r.Storage, r.Array, r.Apps, r.System, r.Feed, r.Server = o.Storage, o.Array, o.Apps, o.System, o.Feed, o.Server
	r.Now, r.Zone, r.Base = o.Now, o.Zone, o.Base
	w.js.Runs = r
	return r
}

// app is a backup of Notes, stopped while it is read.
func (w *world) app() jobs.BackupInput {
	return jobs.BackupInput{Apps: &[]jobs.App{{ID: notesID, Mode: jobs.ModeStop}}}
}

// finished waits for a run that waits to have finished.
func (w *world) finished(id string) {
	w.t.Helper()
	for end := time.Now().Add(20 * time.Second); w.details(id).Finished == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("%s hasn't finished: %+v", id, w.details(id).Run)
		}
	}
}
