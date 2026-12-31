// Package engine joins the daemon's parts and opens and closes them around
// the array: with it started they work on the history in the data folder,
// and with it stopped on an empty one in memory, so that settings can be read
// and changed, nothing runs, and nothing under /mnt is held open.
package engine

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/handler"
	"github.com/ragequitninja/unrest/internal/health"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/product"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/restore"
	"github.com/ragequitninja/unrest/internal/run"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/safefile"
	"github.com/ragequitninja/unrest/internal/server"
	"github.com/ragequitninja/unrest/internal/settings"
	"github.com/ragequitninja/unrest/internal/store"
	"github.com/ragequitninja/unrest/internal/vms"
)

// Restic is restic, and takes the settings it runs with.
type Restic interface {
	restic.Engine
	runner.Tuner
}

// Boot is what package boot's Boot gives.
type Boot interface {
	runner.System
	restore.Boot
	Size() (bytes, files int64, err error)
	Uploaded(ctx context.Context) bool
}

// Array is what package array's Array gives.
type Array interface {
	Status() array.Status
	Unmountable() []string
	Zone() *time.Location
	Server() array.Server
}

// Env is what the daemon reads, runs and talks to on this server; a test
// gives it temporary folders and fakes.
type Env struct {
	// Config is the daemon's folder on the boot device, and Run its folder in
	// memory, which outlives the daemon and not the server.
	Config, Run string
	// ResticBin is the program Restic runs.
	ResticBin string
	Restic    Restic
	Files     folders.Host
	Array     Array
	Docker    docker.Engine
	// Virsh runs virsh and qemu-img.
	Virsh run.Runner
	Boot  Boot
	// Remote, when set, stands in for S3 storage and SSH servers.
	Remote   *dest.Remote
	Notifier health.Notifier
	Sink     feed.Sink
	// Version is the plugin's.
	Version string
	// Seed, when set, fills in a new history.
	Seed func(ctx context.Context, conf *config.Store, repo *repository.Repository) error
}

const (
	arrayOff    = "The array is stopped. Backups, copies and restores run once it is started."
	settingsOff = "The settings can't be read, so nothing runs. What needs attention says what to do."
	dataOff     = "The pool or the share with the history of runs isn't there, so nothing can run. Bring it back, or choose another data folder in Settings."
)

// engine is every part, joined on one history.
type engine struct {
	data    health.DataFolder
	repo    *repository.Repository
	ops     *operations.Manager
	runner  *runner.Runner
	folders *folders.Folders
	handler http.Handler
	// lost is whether the owner's settings can't be read.
	lost bool
	// stays has the apps a run stopped stay so.
	stays atomic.Bool

	ctx    context.Context
	cancel context.CancelFunc
	bg     sync.WaitGroup
}

// ready reports whether e works on the data folder.
func (e *engine) ready() bool { return e.data.State == health.DataReady }

// open joins the parts. On a data folder that is ready they use it, and run;
// on any other, a history in memory, and nothing runs.
func (d *Daemon) open(ctx context.Context, data health.DataFolder) (_ *engine, err error) {
	env := d.env
	e := &engine{data: data}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	defer func() {
		if err != nil {
			e.cancel()
			if e.repo != nil {
				_ = e.repo.Close()
			}
		}
	}()
	dir, db := env.Run, store.Memory
	if e.ready() {
		dir = env.Files.Path(data.Path)
		db = filepath.Join(dir, stateFile)
	}
	base := restic.Settings{Bin: env.ResticBin, CacheDir: filepath.Join(dir, "cache"), TempDir: filepath.Join(dir, "tmp"), Hostname: d.id}
	// What a run that died left in it is of no use, and may hold the server's
	// settings.
	if err := os.RemoveAll(base.TempDir); err != nil {
		return nil, err
	}
	for _, p := range []string{base.CacheDir, base.TempDir} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, err
		}
	}
	if e.repo, err = repository.Open(ctx, db); err != nil {
		return nil, err
	}
	if env.Seed != nil && e.ready() {
		if err := env.Seed(ctx, d.conf, e.repo); err != nil {
			return nil, err
		}
	}

	rn, err := runner.New(e.repo)
	if err != nil {
		return nil, err
	}
	fs, err := folders.New(e.repo, env.Files, env.Array)
	if err != nil {
		return nil, err
	}
	sets, err := settings.Open(d.conf, d.feed)
	if err != nil {
		return nil, err
	}
	js, err := jobs.Open(d.conf, d.feed)
	if err != nil {
		return nil, err
	}
	srv := env.Array.Server()
	ds, err := dest.New(dest.Options{
		Config: d.conf, Repo: e.repo, Secrets: filepath.Join(env.Config, secrets), Temp: base.TempDir, Restic: env.Restic, Feed: d.feed,
		Places: destPlaces{fs}, Jobs: destJobs{js}, Runner: rn, Stopped: data.State == health.DataStopped,
		Server: srv.Name, Host: d.id, Remote: env.Remote, Files: env.Files,
	})
	if err != nil {
		return nil, err
	}
	ap := apps.New(apps.Options{
		Engine: env.Docker, Repo: e.repo, Feed: d.feed, Holders: appsHolders{js}, Folders: fs, Host: env.Files,
		Held: filepath.Join(env.Run, "held.json"),
	})
	vm := vms.New(vms.Options{
		Run: env.Virsh, Array: env.Array, Feed: d.feed, Holders: appsHolders{js}, Folders: fs, Host: env.Files,
		Held: filepath.Join(env.Run, "held-vms.json"),
	})
	held := both{ap, vm}
	rs := restore.New(restore.Options{
		Restic: env.Restic, Dest: ds, Jobs: js, Runs: rn, Folders: fs, Apps: held, Boot: env.Boot, Server: d.id,
		Temp: base.TempDir, Repo: e.repo, Host: env.Files, Zone: env.Array.Zone,
	})

	js.Destinations, js.Folders, js.Apps, js.System, js.Runs = jobsDests{ds}, jobsFolders{fs}, held, jobsSystem{env.Boot}, rn
	sets.Activity = rn
	fs.Backups, fs.Destinations, fs.Apps, fs.Measured = foldersBackups{js}, foldersDests{ds}, ap, js.FolderMeasured
	if data.Path != "" {
		fs.Own = []string{data.Path}
	}
	settled := func(id string, start error) {
		rn.Settled(id, start)
		rs.Settled(id)
	}
	ap.Stays, ap.Mend, ap.Settled = e.stays.Load, func(held func(string) bool) bool { return rs.Mend(false, held) }, settled
	vm.Stays, vm.Mend, vm.Settled = e.stays.Load, func(held func(string) bool) bool { return rs.Mend(true, held) }, settled
	rn.Restic, rn.Tuner, rn.Base, rn.Feed, rn.Server = env.Restic, env.Restic, base, d.feed, d.id
	rn.Dest, rn.Jobs, rn.Settings, rn.Storage, rn.Array, rn.Host, rn.Apps, rn.System = ds, js, sets, fs, env.Array, env.Files, held, env.Boot
	rn.Down, rn.Zone, js.Zone = d.down, env.Array.Zone, env.Array.Zone
	e.runner, e.folders, e.ops = rn, fs, operations.New(d.feed.Publish)

	ho := health.Options{
		Destinations: ds, Jobs: js, Runs: rn, Settings: sets, Array: env.Array, Apps: held, Restores: rs, Notifier: env.Notifier,
		Feed: d.feed, Repo: e.repo, DataFolder: func() health.DataFolder { return e.data }, Uploaded: env.Boot.Uploaded,
		Server: srv.Name, Host: d.id, TimeZone: func() string { return env.Array.Server().TimeZone }, Zone: env.Array.Zone, Version: env.Version, ResticVersion: d.restic(ctx),
	}
	if l := d.conf.Lost(); l != nil {
		ho.Lost, e.lost = l.Why, true
	}
	if data.State == health.DataStopped {
		// What was raised is in the history, and still holds.
		ho.Notifier = nil
	}
	hl, err := health.New(ho)
	if err != nil {
		return nil, err
	}
	// Pausing publishes nothing of its own.
	sets.OnChange(hl.Changed)
	fs.On = func(ev folders.Event) {
		ds.Recheck()
		rn.OnStorage(ev)
		hl.Changed()
	}
	e.handler, err = server.New(&handler.Handler{
		Ops: e.ops, Status: hl, Settings: sets, Destinations: ds, Backups: js, Copies: js, Apps: held, Folders: fs, Runs: rn, Activity: rn,
		Restore: rs, Array: d, SettingsSize: env.Boot.Size,
	})
	if err != nil {
		return nil, err
	}

	env.Restic.Set(base)
	ds.Recheck()
	e.bg.Go(func() { hl.Run(e.ctx) })
	if !e.ready() {
		rn.Off = cmp.Or(map[string]string{health.DataStopped: arrayOff}[data.State], dataOff)
		if d.conf.Lost() != nil {
			rn.Off = settingsOff
		}
		return e, nil
	}
	rn.Start()
	e.bg.Go(func() { ap.Watch(e.ctx) })
	e.bg.Go(func() { vm.Watch(e.ctx) })
	e.bg.Go(func() { fs.Watch(e.ctx) })
	return e, nil
}

// close stops the run going, which puts back what it changed, and lets go of
// the data folder and of everything else under /mnt.
func (e *engine) close(ctx context.Context, why runner.Why) {
	if e.ready() {
		if err := e.runner.Close(ctx, why); err != nil {
			slog.Warn("the run going didn't stop in time", "err", err)
		}
	}
	e.ops.Close()
	e.cancel()
	e.bg.Wait()
	e.folders.Close()
	if err := e.repo.Close(); err != nil {
		slog.Warn("closing the history", "err", err)
	}
}

// stateFile is the history, in the data folder.
const stateFile = "state.db"

// place finds the data folder: the owner's, or the one suggested.
func (d *Daemon) place(ctx context.Context) (health.DataFolder, error) {
	// Only its look at the mounts is used.
	repo, err := repository.Open(ctx, store.Memory)
	if err != nil {
		return health.DataFolder{}, err
	}
	defer func() { _ = repo.Close() }()
	fs, err := folders.New(repo, d.env.Files, d.env.Array)
	if err != nil {
		return health.DataFolder{}, err
	}
	var f health.DataFolder
	if d.conf.Lost() != nil {
		f.State = health.DataMissing
		if d.env.Array.Status().State != array.Started {
			f.State = health.DataStopped
		}
		return f, nil
	}
	if _, err := d.conf.Read(config.DataFolder, &f.Path); err != nil {
		return f, err
	}
	if at := fs.Suggest(); at != "" {
		f.Suggested = path.Join(at, "system", product.Name)
	}
	f.Path = cmp.Or(f.Path, f.Suggested)
	f.Pool = poolOf(f.Path)
	switch {
	case d.env.Array.Status().State != array.Started:
		f.State = health.DataStopped
	// Making its folder again would make its share again too.
	case f.Path == "" || !fs.Available(f.Path) || fs.Makes(f.Path) != nil:
		f.State = health.DataMissing
	default:
		f.State = health.DataReady
	}
	return f, nil
}

// poolOf is the pool or disk that p, a path below /mnt, is on.
func poolOf(p string) string {
	pool, _, _ := strings.Cut(strings.TrimPrefix(p, folders.Mnt+"/"), "/")
	return pool
}

// restic is the version of restic, "" when it can't be run.
func (d *Daemon) restic(ctx context.Context) string {
	if d.version == "" {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		v, err := d.env.Restic.Version(ctx)
		if err != nil {
			slog.Error("restic can't be run, so nothing can be backed up", "err", err)
		}
		d.version = v
	}
	return d.version
}

// ignore keeps the keys out of Unraid Connect's copy of the boot device.
func ignore(dir string) error {
	const text = secrets + "/\n"
	name := filepath.Join(dir, ".gitignore")
	if b, err := os.ReadFile(name); err == nil && string(b) == text {
		return nil
	}
	if err := safefile.Write(name, []byte(text), 0o600); err != nil {
		return fmt.Errorf("keeping the keys out of Unraid Connect's backup: %w", err)
	}
	return nil
}
