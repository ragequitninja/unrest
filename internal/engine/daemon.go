package engine

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/handler"
	"github.com/ragequitninja/unrest/internal/health"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/problem"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/server"
)

const (
	// secrets is the folder of keys in the daemon's on the boot device.
	secrets = "secrets"

	// letGo is how long a run has to stop when the array does: the event
	// script waits for 30 seconds.
	letGo = 25 * time.Second
	// endRun is how long it has when the daemon does, which is killed after 60.
	endRun = 50 * time.Second
	// lookEvery is how often the array's state is looked at, for the events
	// that didn't come.
	lookEvery = 5 * time.Second
	// stopping is how long the array can still say it is started after the
	// event that it stops.
	stopping = 10 * time.Minute
)

// Daemon serves the API from the engine there is, and changes that engine as
// the array starts and stops.
type Daemon struct {
	env  Env
	conf *config.Store
	feed *feed.Feed
	// id is this server's in its backups, for good.
	id string
	// own serves what changes the engine, so that no request to it waits for
	// itself.
	own  http.Handler
	wake chan struct{}

	// changing is held while the engine is changed, or it is decided whether to.
	changing sync.Mutex
	version  string
	// told is when the array was reported to be stopping, until its state says so.
	told time.Time
	// down is when the array was seen stopped.
	down time.Time
	// failed is why the data folder last couldn't be used.
	failed string

	// mu is held for reading by the requests cur serves.
	mu  sync.RWMutex
	cur *engine
}

// New opens the daemon on env.
func New(ctx context.Context, env Env) (*Daemon, error) {
	d := &Daemon{env: env, feed: feed.New(), wake: make(chan struct{}, 1)}
	for _, dir := range []string{env.Config, env.Run} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	if err := d.settings(); err != nil {
		return nil, err
	}
	var err error
	if d.own, err = server.New(&handler.Handler{Array: d}); err != nil {
		return nil, err
	}
	d.changing.Lock()
	defer d.changing.Unlock()
	return d, d.look(ctx)
}

// settings reads the settings, and names a new server for its backups.
func (d *Daemon) settings() error {
	var err error
	d.id = ""
	if d.conf, err = config.Open(d.env.Config); err != nil {
		slog.Error("the settings can't be read, so nothing runs", "err", err)
		return nil
	}
	if err := ignore(d.env.Config); err != nil {
		return err
	}
	if ok, err := d.conf.Read(config.Server, &d.id); err != nil || ok {
		return err
	}
	d.id = jobs.ServerID(d.env.Array.Server().Name)
	return d.conf.Write(map[string]any{config.Server: d.id})
}

// Run follows the array and sends events until ctx ends, then closes the
// engine.
func (d *Daemon) Run(ctx context.Context) {
	var bg sync.WaitGroup
	bg.Go(func() { d.feed.Run(ctx, d.env.Sink) })
	t := time.NewTicker(lookEvery)
	defer t.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-d.wake:
		case <-t.C:
		}
		if ctx.Err() != nil {
			break
		}
		d.changing.Lock()
		if err := d.look(ctx); err != nil {
			slog.Error("following the array", "err", err)
		}
		d.changing.Unlock()
	}
	d.changing.Lock()
	defer d.changing.Unlock()
	d.change(endRun, runner.Shutdown, func() (*engine, error) { return nil, nil })
	bg.Wait()
}

// ServeHTTP serves the API. A request that a change of engine interrupts ends
// first.
func (d *Daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/v1/array/") || r.URL.Path == "/v1/settings/data-folder" {
		d.own.ServeHTTP(w, r)
		return
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.cur == nil {
		problem.Write(w, problem.New(http.StatusServiceUnavailable, problem.Unavailable, "Backups is starting or stopping. Try again in a moment."))
		return
	}
	if d.cur.lost && r.Method != http.MethodGet {
		// Without the settings a change can't tell the keys in use from others.
		problem.Write(w, problem.New(http.StatusConflict, problem.Conflict, settingsOff))
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(d.cur.ctx, cancel)()
	d.cur.handler.ServeHTTP(w, r.WithContext(ctx))
}

// look opens the engine that fits the array's state now, if it isn't the one
// there is. d.changing is held.
func (d *Daemon) look(ctx context.Context) error {
	started := d.env.Array.Status().State == array.Started
	switch {
	case !started:
		d.told = time.Time{}
	case !d.told.IsZero() && time.Since(d.told) < stopping:
		return nil
	}
	cur := d.cur
	// The owner may have put them back.
	back := false
	if d.conf.Lost() != nil {
		if _, err := config.Open(d.env.Config); err == nil {
			if err := d.settings(); err != nil {
				return err
			}
			back = true
		}
	}
	if !back && cur != nil && cur.ready() == started && (started || cur.data.State == health.DataStopped) {
		return nil
	}
	data, err := d.place(ctx)
	if err != nil {
		return err
	}
	if !back && cur != nil && data.State == cur.data.State && data.State != health.DataReady {
		return nil
	}
	if !started && d.down.IsZero() {
		d.down = time.Now()
	}
	if cur != nil && data.State == health.DataReady && cur.data.State == health.DataMissing {
		// It takes the place of the one there only once it works.
		e, err := d.open(ctx, data)
		if err != nil {
			d.unusable(data, err)
			return nil
		}
		d.settled(data)
		d.change(letGo, runner.Shutdown, func() (*engine, error) { return e, nil })
		return nil
	}
	d.change(letGo, runner.ArrayStopping, func() (*engine, error) { return d.openAt(ctx, data) })
	if d.cur == nil {
		return fmt.Errorf("the daemon has nothing to work with")
	}
	return nil
}

// openAt opens the engine on data. A data folder that is there and can't be
// used counts as missing.
func (d *Daemon) openAt(ctx context.Context, data health.DataFolder) (*engine, error) {
	e, err := d.open(ctx, data)
	if data.State != health.DataReady {
		return e, err
	}
	if err == nil {
		d.settled(data)
		return e, nil
	}
	d.unusable(data, err)
	data.State = health.DataMissing
	return d.open(ctx, data)
}

// settled keeps where the data folder is: what is suggested can change with
// the pools, and the history stays.
func (d *Daemon) settled(data health.DataFolder) {
	d.failed, d.down = "", time.Time{}
	var kept string
	if _, err := d.conf.Read(config.DataFolder, &kept); err != nil || kept != "" {
		return
	}
	if err := d.conf.Write(map[string]any{config.DataFolder: data.Path}); err != nil {
		slog.Warn("keeping where the data folder is", "err", err)
	}
}

// unusable logs why the data folder can't be used, once for each reason.
func (d *Daemon) unusable(data health.DataFolder, err error) {
	if d.failed != err.Error() {
		d.failed = err.Error()
		slog.Error("the data folder can't be used", "path", data.Path, "err", err)
	}
}

// change closes the engine, waiting for its requests, and opens another.
// d.changing is held.
func (d *Daemon) change(within time.Duration, why runner.Why, open func() (*engine, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	old := d.cur
	if old != nil {
		old.stays.Store(why == runner.ArrayStopping)
		old.cancel()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if old != nil {
		old.close(ctx, why)
	}
	e, err := open()
	if err != nil {
		slog.Error("opening the settings and the history", "err", err)
	}
	d.cur = e
}

// Event implements handler.Array.
func (d *Daemon) Event(ctx context.Context, name string) error {
	switch name {
	case "stopping":
		return d.stopping(ctx)
	case "started":
		d.changing.Lock()
		d.told = time.Time{}
		d.changing.Unlock()
	}
	select {
	case d.wake <- struct{}{}:
	default:
	}
	return nil
}

// stopping lets go of everything under /mnt before the array is stopped.
func (d *Daemon) stopping(ctx context.Context) error {
	d.changing.Lock()
	defer d.changing.Unlock()
	d.told = time.Now()
	if d.cur != nil && d.cur.data.State == health.DataStopped {
		return nil
	}
	data, err := d.place(ctx)
	if err != nil {
		return err
	}
	data.State, d.down = health.DataStopped, d.told
	d.change(letGo, runner.ArrayStopping, func() (*engine, error) { return d.open(context.WithoutCancel(ctx), data) })
	return nil
}

// DataFolder implements handler.Array.
func (d *Daemon) DataFolder() health.DataFolder {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.cur == nil {
		return health.DataFolder{State: health.DataStopped}
	}
	return d.cur.data
}

// MoveData implements handler.Array.
func (d *Daemon) MoveData(ctx context.Context, to string) (health.DataFolder, error) {
	// A page that is closed doesn't leave it half moved.
	ctx = context.WithoutCancel(ctx)
	d.changing.Lock()
	defer d.changing.Unlock()
	cur := d.cur
	if cur == nil || cur.data.State == health.DataStopped {
		return health.DataFolder{}, refuse.Conflict("The array is stopped. Start it to choose where the history is kept.")
	}
	if d.conf.Lost() != nil {
		return health.DataFolder{}, refuse.Conflict(settingsOff)
	}
	to = path.Clean(to)
	if to == cur.data.Path && cur.ready() {
		return cur.data, nil
	}
	if err := cur.folders.DataFolder(to); err != nil {
		return health.DataFolder{}, err
	}
	from, there := d.env.Files.Path(cur.data.Path), d.env.Files.Path(to)
	if cur.ready() {
		if slices.ContainsFunc(cur.runner.ListRuns(), func(r runner.Run) bool { return r.State == runner.Running }) {
			return health.DataFolder{}, refuse.Conflict("Something is running. Wait until it is done, or stop it, and then move the history.")
		}
		if _, err := os.Lstat(filepath.Join(there, stateFile)); err == nil {
			return health.DataFolder{}, refuse.Conflict("There is a history in that folder already. Choose another folder.")
		}
	}
	data := health.DataFolder{Path: to, State: health.DataReady, Suggested: cur.data.Suggested}
	data.Pool, _, _ = strings.Cut(strings.TrimPrefix(to, "/mnt/"), "/")
	var failed error
	d.change(letGo, runner.Shutdown, func() (*engine, error) {
		e, err := d.moved(ctx, cur, from, there, data)
		if err != nil {
			failed = fmt.Errorf("moving the history: %w", err)
			return d.openAt(ctx, cur.data)
		}
		return e, nil
	})
	if failed != nil {
		return health.DataFolder{}, failed
	}
	if cur.ready() {
		wipe(from)
	}
	return data, nil
}

// moved copies the history of the engine closed to there and opens it on it.
func (d *Daemon) moved(ctx context.Context, was *engine, from, there string, data health.DataFolder) (*engine, error) {
	if err := os.MkdirAll(there, 0o700); err != nil {
		return nil, err
	}
	if was.ready() {
		if err := copyFile(filepath.Join(from, stateFile), filepath.Join(there, stateFile)); err != nil {
			return nil, err
		}
	}
	e, err := d.open(ctx, data)
	if err == nil {
		if err = d.conf.Write(map[string]any{config.DataFolder: data.Path}); err == nil {
			return e, nil
		}
		e.cancel()
		e.close(ctx, runner.Shutdown)
	}
	if was.ready() {
		wipe(there)
	}
	return nil, err
}

// wipe removes what the daemon keeps in a data folder, and the folder if
// that was all.
func wipe(dir string) {
	for _, n := range []string{stateFile, stateFile + "-wal", stateFile + "-shm", "cache", "tmp"} {
		if err := os.RemoveAll(filepath.Join(dir, n)); err != nil {
			slog.Warn("clearing the old data folder", "err", err)
		}
	}
	_ = os.Remove(dir)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(to)
	}
	return err
}
