package restore

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
)

// server is this server's id, and notesID the one app's.
const (
	server        = "tower-k7qd"
	notesID       = "container:notes"
	notesDef      = "/var/lib/unrest/apps/notes"
	notesTemplate = "/boot/config/plugins/dockerMan/templates-user/my-notes.xml"
)

// noon is the tests' now.
var noon = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

// world is a server with a disk destination, local, and a cloud one, the
// Documents share and the Notes app on it, and restic in memory writing
// what it restores to the temp dir.
type world struct {
	t     *testing.T
	tmp   string
	docs  string
	notes string
	e     *disk
	ds    *dests
	js    *jobsFake
	rs    *runs
	fs    *foldersFake
	as    *appsFake
	boot  *bootFake
	r     *Restorer
}

func newWorld(t *testing.T) *world {
	tmp := t.TempDir()
	w := &world{t: t, tmp: tmp, docs: filepath.Join(tmp, "Documents"), notes: filepath.Join(tmp, "appdata", "notes")}
	w.e = &disk{Fake: &restic.Fake{Files: map[string]string{
		filepath.Join(w.docs, "letter.txt"):         "dear owner",
		filepath.Join(w.docs, "Taxes", "2025.pdf"):  "receipts",
		filepath.Join(w.docs, "Taxes", "notes.txt"): "keep these",
		filepath.Join(w.notes, "notes.db"):          "notes",
		notesDef + "/app.json":                      `{"version":1}`,
		notesDef + "/inspect.json":                  "[]",
		notesTemplate:                               "<Container/>",
		"/boot/config/ident.cfg":                    `NAME="Tower"`,
		"/boot/config/super.dat":                    "disks",
		"/boot/config/shares/photos.cfg":            "shareUseCache",
		"/boot/config/plugins/unrest/config.json":   "{}",
		"/boot/bzimage":                             "linux",
	}}}
	w.ds = &dests{list: []dest.Destination{
		{ID: "cloud", Name: "Backblaze B2", Kind: dest.S3, State: dest.Ready},
		{ID: "local", Name: "USB disk", Kind: dest.Disk, State: dest.Ready},
		{ID: "new", Name: "Spare disk", Kind: dest.Disk, State: dest.NotConfirmed},
	}, reached: map[string]error{}}
	for _, d := range w.ds.list[:2] {
		if _, err := w.e.Init(context.Background(), repo(d.ID)); err != nil {
			t.Fatal(err)
		}
	}
	w.js = &jobsFake{backups: []jobs.Backup{
		{ID: "docs", Name: "Documents", Folders: []string{w.docs}, DestinationID: "local",
			Schedule: jobs.Schedule{Frequency: jobs.Daily, Time: "03:00"}, Keep: jobs.Keep{Preset: jobs.Recommended, Days: 7, Weeks: 4, Months: 12}},
		{ID: "apps", Name: "Apps", Settings: true, Apps: []jobs.App{{ID: notesID, Mode: jobs.ModeStop}}, DestinationID: "local"},
	}}
	w.rs = &runs{e: w.e, d: w.ds, unlisted: map[string]bool{}, stored: map[string]bool{}}
	w.fs = &foldersFake{tmp: tmp}
	w.as = &appsFake{docker: apps.On, live: map[string]bool{notesID: true}}
	w.boot = &bootFake{t: t}
	w.r = New(Options{Restic: w.e, Dest: w.ds, Jobs: w.js, Runs: w.rs, Folders: w.fs, Apps: w.as, Boot: w.boot, Server: server, Temp: filepath.Join(tmp, "restoring"), Repo: repotest.New(t, filepath.Join(tmp, "state")), Now: func() time.Time { return noon }})
	return w
}

func repo(id string) restic.Repo { return restic.Repo{Dir: "/repos/" + id, PasswordFile: "key"} }

// backup stores paths at a destination as of when, tagged as backup id's
// source.
func (w *world) backup(destID, id, source string, when time.Time, paths ...string) string {
	return w.backupBy(server, destID, id, source, when, paths...)
}

func (w *world) backupBy(host, destID, id, source string, when time.Time, paths ...string) string {
	s, err := w.e.Backup(context.Background(), repo(destID), paths, restic.BackupOptions{Tags: []string{jobs.BackupTag(id), source}, Host: host, Time: when}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return s.SnapshotID
}

func (w *world) docsTag() string { return "folder:" + jobs.FolderKey(w.docs) }

func (w *world) write(p, text string) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

// disk is restic in memory that writes what it restores, and dumps a
// folder as a tar. hide are the files a snapshot doesn't hold.
type disk struct {
	*restic.Fake
	hide map[string][]string
	// spoilt are the files that the next restore says it couldn't write.
	spoilt []restic.FileError
	// cut, when set, stops the next restore with the first file half written.
	cut func()
}

func (e *disk) Ls(ctx context.Context, r restic.Repo, snap, dir string) ([]restic.Node, error) {
	nodes, err := e.Fake.Ls(ctx, r, snap, dir)
	return slices.DeleteFunc(nodes, func(n restic.Node) bool { return slices.Contains(e.hide[snap], n.Path) }), err
}

func (e *disk) Restore(ctx context.Context, r restic.Repo, snap string, includes []string, target string, o restic.RestoreOptions, progress func(restic.Progress)) (restic.RestoreSummary, error) {
	if fail := e.Fail; fail != nil && o.DryRun {
		e.Fail = nil
		defer func() { e.Fail = fail }()
	}
	sum, err := e.Fake.Restore(ctx, r, snap, includes, target, o, progress)
	if err != nil {
		return sum, err
	}
	for p, text := range e.Files {
		rel, ok := strings.CutPrefix(p, o.Root)
		in := func(i string) bool { return within(rel, i) }
		if !ok || len(includes) > 0 && !slices.ContainsFunc(includes, in) || slices.ContainsFunc(o.Excludes, in) || !e.holds(r, snap, p) {
			continue
		}
		to := filepath.Join(target, rel)
		old, err := os.ReadFile(to)
		switch {
		case err == nil && string(old) == text, err == nil && o.Overwrite == "never":
			continue
		case err == nil && o.Updated != nil:
			o.Updated(rel)
		}
		if o.DryRun {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return sum, err
		}
		if e.cut != nil {
			e.cut()
			e.cut = nil
			return sum, errors.Join(os.WriteFile(to, make([]byte, len(text)), 0o600), ctx.Err())
		}
		if err := os.WriteFile(to, []byte(text), 0o644); err != nil {
			return sum, err
		}
	}
	if len(e.spoilt) > 0 && !o.DryRun {
		sum.Failed, sum.FailedCount, e.spoilt = e.spoilt, len(e.spoilt), nil
		return sum, &restic.Error{Op: "restore", Kind: restic.Incomplete, Code: 1}
	}
	return sum, nil
}

// holds reports whether p is in what a snapshot read.
func (e *disk) holds(r restic.Repo, snap, p string) bool {
	all, _ := e.Snapshots(context.Background(), r, nil)
	i := slices.IndexFunc(all, func(s restic.Snapshot) bool { return s.ID == snap })
	return slices.ContainsFunc(all[i].Paths, func(d string) bool { return within(p, d) })
}

func (e *disk) Dump(ctx context.Context, r restic.Repo, snap, p string, w io.Writer, archive string) error {
	if archive == "" {
		return e.Fake.Dump(ctx, r, snap, p, w, archive)
	}
	if err := e.Fake.Dump(ctx, r, snap, p, io.Discard, archive); err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	var names []string
	for f := range e.Files {
		if strings.HasPrefix(f, p+"/") {
			names = append(names, f)
		}
	}
	slices.Sort(names)
	for _, f := range names {
		text := e.Files[f]
		if err := tw.WriteHeader(&tar.Header{Name: strings.TrimPrefix(f, "/"), Mode: 0o644, Size: int64(len(text)), Typeflag: tar.TypeReg, ModTime: noon}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, text); err != nil {
			return err
		}
	}
	return tw.Close()
}

type dests struct {
	list    []dest.Destination
	repos   map[string]restic.Repo
	reached map[string]error
}

func (d *dests) List() []dest.Destination { return slices.Clone(d.list) }

func (d *dests) Get(id string) (dest.Destination, error) {
	for _, x := range d.list {
		if x.ID == id {
			return x, nil
		}
	}
	return dest.Destination{}, refuse.Missing("No destination " + id + ".")
}

func (d *dests) Repo(id string) (restic.Repo, error) {
	if r, ok := d.repos[id]; ok {
		return r, nil
	}
	return repo(id), nil
}

func (d *dests) Reach(id string, err error) { d.reached[id] = err }

func (d *dests) set(id string, st dest.State, why string) {
	for i := range d.list {
		if d.list[i].ID == id {
			d.list[i].State, d.list[i].Problem = st, why
		}
	}
}

type jobsFake struct {
	backups []jobs.Backup
	copies  []jobs.Copy
}

func (j *jobsFake) Backups() []jobs.Backup { return j.backups }
func (j *jobsFake) Copies() []jobs.Copy    { return j.copies }

// runs lists what restic holds, and records what is submitted.
type runs struct {
	e        restic.Engine
	d        *dests
	unlisted map[string]bool
	stored   map[string]bool
	listed   []string
	amended  []string
	specs    []runner.Spec
	// known, when set, is what Listed knows, as of at.
	known map[string][]restic.Snapshot
	at    time.Time
	now   func() time.Time
}

func (r *runs) Submit(s runner.Spec) (runner.Run, error) {
	r.specs = append(r.specs, s)
	return runner.Run{ID: "r1", Kind: s.Kind, State: runner.Queued, Restore: s.Restore}, nil
}

func (r *runs) Listed(id string) ([]restic.Snapshot, time.Time) {
	if r.known != nil {
		return r.known[id], r.at
	}
	if r.unlisted[id] {
		return nil, time.Time{}
	}
	rp, _ := r.d.Repo(id)
	s, err := r.e.Snapshots(context.Background(), rp, nil)
	if err != nil {
		return nil, time.Time{}
	}
	return s, time.Now()
}

func (r *runs) List(ctx context.Context, id string) ([]restic.Snapshot, error) {
	r.listed = append(r.listed, id)
	rp, _ := r.d.Repo(id)
	s, err := r.e.Snapshots(ctx, rp, nil)
	if err == nil && r.known != nil {
		r.known[id], r.at = s, r.now()
	}
	return s, err
}

func (r *runs) Amend(id, state, detail string) {
	r.amended = append(r.amended, id+" "+state+": "+detail)
}

func (r *runs) Stored(backupID, destID string) bool { return r.stored[backupID+"|"+destID] }

// foldersFake writes out a path below the temp dir: "Documents › Taxes".
type foldersFake struct {
	tmp  string
	gone bool
	// behind are the exclusive shares' folders.
	behind map[string]string
	// never is a folder of the system's.
	never string
}

func (f *foldersFake) Label(p string) string {
	rel, err := filepath.Rel(f.tmp, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	return strings.ReplaceAll(rel, "/", " › ")
}

func (f *foldersFake) Reading(p string) folders.Reading {
	return folders.Reading{Behind: f.behind[p], Exclusive: f.behind[p] != ""}
}

func (f *foldersFake) Root(p string) (string, bool) {
	for link := range f.behind {
		if p != link && within(p, link) {
			return link, true
		}
	}
	return f.tmp, p != f.tmp && within(p, f.tmp)
}

func (f *foldersFake) Target(p string) error {
	if _, ok := f.Root(p); !ok {
		return refuse.Invalid(p + " isn't in a share.")
	}
	if f.never != "" && within(p, f.never) {
		return refuse.Invalid("Nothing can be restored into " + p + ". This is the system's own data.")
	}
	return nil
}

func (f *foldersFake) Available(string) bool { return !f.gone }

type appsFake struct {
	mu      sync.Mutex
	docker  string
	live    map[string]bool
	keeper  map[string]string
	stopped []string
	made    []apps.Definition
	fail    error
	start   error
	// id is Notes's container, holds what is to be started, and idle whether
	// it stands still.
	id          string
	holds, idle bool
	// asks is whether the template here gives less than a backup's.
	asks bool
	// back is what the last restore said of the files.
	back error
}

func (a *appsFake) Docker() apps.Docker { return apps.Docker{State: a.docker} }
func (a *appsFake) VMs() apps.Docker    { return apps.Docker{State: a.docker} }
func (a *appsFake) Live(id string) bool { return a.live[id] }
func (a *appsFake) Asks(_ string, d apps.Definition) ([]string, error) {
	if a.asks {
		return apps.Asks(d)
	}
	return nil, nil
}

func (a *appsFake) Holds(string) bool { return a.holds }
func (a *appsFake) Idle(string) bool  { return a.idle }

func (a *appsFake) Container(string) (string, error) { return a.id, nil }
func (a *appsFake) Title(id string) string {
	if id == notesID {
		return "Notes"
	}
	return id
}

func (a *appsFake) Keepers(p string) []string {
	var out []string
	for dir, id := range a.keeper {
		if within(p, dir) || within(dir, p) {
			out = append(out, id)
		}
	}
	return out
}

func (a *appsFake) WhileStopped(ctx context.Context, id string, back func(context.Context) error) (error, error) {
	a.mu.Lock()
	a.stopped = append(a.stopped, id)
	a.mu.Unlock()
	if a.fail != nil {
		return a.fail, nil
	}
	a.back = back(ctx)
	return a.back, a.start
}

func (a *appsFake) Restore(ctx context.Context, id string, def apps.Definition, out io.Writer, back func(context.Context) error) (error, error) {
	a.made = append(a.made, def)
	_, _ = io.WriteString(out, "making it again\n")
	return a.WhileStopped(ctx, id, back)
}

// bootFake is a boot device in a folder of its own.
type bootFake struct {
	t    *testing.T
	put  map[string]string
	fail error
}

func (b *bootFake) Put(_ context.Context, from string, paths []string, log func(string)) error {
	if b.put == nil {
		b.put = map[string]string{}
	}
	for _, p := range paths {
		err := filepath.WalkDir(filepath.Join(from, p), func(name string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			text, err := os.ReadFile(name)
			b.put[strings.TrimPrefix(name, from)] = string(text)
			log(strings.TrimPrefix(name, from))
			return err
		})
		if err != nil {
			b.t.Error(err)
		}
	}
	return b.fail
}

// recorder records what a run's work reports.
type recorder struct {
	run     runner.Run
	log     []string
	reading []string
	held    []string
	// unfinished is what a stop now would add to the run's detail.
	unfinished string
}

func record(s runner.Spec) *recorder {
	info := *s.Restore
	return &recorder{run: runner.Run{ID: "r1", Kind: s.Kind, Restore: &info}}
}

func (h *recorder) Reading(paths ...string)      { h.reading = paths }
func (h *recorder) Unfinished(text string)       { h.unfinished = text }
func (h *recorder) Log(text string)              { h.log = append(h.log, text) }
func (h *recorder) Holding(app string)           { h.held = append(h.held, app) }
func (h *recorder) Progress(runner.Progress)     {}
func (h *recorder) Update(f func(x *runner.Run)) { f(&h.run) }

// snaps is the snapshot of source at local.
func (w *world) snaps(source string) string {
	all, _ := w.rs.Listed("local")
	return all[slices.IndexFunc(all, func(s restic.Snapshot) bool { return slices.Contains(s.Tags, source) })].ID
}
