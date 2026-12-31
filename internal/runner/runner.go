// Package runner runs what shows in Activity: backups, copies, tidy-ups
// and checks, and the restores and repairs others submit. One run at a
// time, server-wide, the rest waiting in a queue in the order asked. It
// keeps the schedule, waits for the mover, a parity check, Docker and disks
// that aren't there, applies the settings to restic, and keeps the history in
// the database.
package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/problem"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/settings"
)

// Storage is this server's folders as the runner needs them; package folders
// fills it in.
type Storage interface {
	// There reports whether what paths are on is mounted.
	There(paths []string) bool
	Available(path string) bool
	// Resolve returns the name path's files go by, as a share's folder on
	// a pool goes by the share's.
	Resolve(path string) (name string, part bool)
	Reading(path string) folders.Reading
	// Allowed refuses a folder no backup may read, with its links followed, and
	// AllowedPart what an app brings, which can be a file.
	Allowed(path string) error
	AllowedPart(path string) error
	// Never are the paths no backup reads, whatever is chosen, and Others those
	// of them that are other storage mounted inside this server's.
	Never() []string
	Others() []string
	// Pools are the pools that keep part of a folder in a share, and Without
	// what it may be partly on that isn't there, had the pools it was on.
	Pools(path string) []string
	Without(path string, had []string) []string
	Label(path string) string
	Size(path string) (bytes, files int64, measured time.Time, ok bool)
	Record(path string, bytes, files int64, at time.Time)
}

// Array says whether the mover or a parity check is going; array.Array is one.
type Array interface {
	Status() array.Status
}

// Apps is Docker's apps and libvirt's virtual machines as backups read them;
// packages apps and vms fill it in.
type Apps interface {
	Docker() apps.Docker
	// VMs is the VM manager's state.
	VMs() apps.Docker
	Title(id string) string
	Source(id string, skip []string) (apps.Source, error)
	// Live is whether Docker has an app, Idle whether it doesn't run and
	// Unraid won't start it, and Holds whether it is stopped for a run.
	Live(id string) bool
	Idle(id string) bool
	Holds(id string) bool
	Hold(ctx context.Context, id string, how apps.How, out io.Writer, back func(context.Context) error) (err, start error)
}

// System is this server's settings as a source; package boot fills it in.
type System interface {
	Source() (boot.Source, error)
}

// Tuner takes the settings restic runs with; restic.Exec is one.
type Tuner interface {
	Set(s restic.Settings)
}

// Runner keeps the queue, the schedule and the history. The wiring sets
// its fields before Start.
type Runner struct {
	Restic restic.Engine
	Tuner  Tuner
	// Base are restic's settings before the server's: its program, cache
	// and temporary folders.
	Base     restic.Settings
	Dest     *dest.Store
	Jobs     *jobs.Store
	Settings *settings.Store
	Storage  Storage
	Array    Array
	// Server is this server's id, every snapshot's host.
	Server string
	// Host is where the backups' folders are; nil is this machine.
	Host   folders.Host
	Apps   Apps
	System System
	Feed   *feed.Feed
	// Now and Zone are the clock and the zone schedules are kept in; nil is
	// the system's.
	Now  func() time.Time
	Zone func() *time.Location
	// Off is why nothing can run, in the owner's words, for a runner that is
	// never started.
	Off string
	// Down is since when the array was seen stopped, before this start: a job
	// due after that was missed because of it.
	Down time.Time

	repo *repository.Repository

	mu    sync.Mutex
	idle  *sync.Cond
	cur   *run
	queue []*run
	st    upkeep
	snaps map[string]*listing
	left  queueFileData
	// holders are, by app, the run that last had it stopped.
	holders map[string]string
	closing bool
	wake    chan struct{}
	stopped chan struct{}
	looping sync.WaitGroup
	ticking sync.Mutex
	quit    context.CancelFunc
}

// run is a run queued, waiting or running.
type run struct {
	Run
	notes
	key  string
	work Work
	// steps are the spec's, which a run that waits starts from again.
	steps     []Step
	valid     func() bool
	awayFails string
	ready     func() bool
	// again is a run queued in place of one that was going when the daemon
	// died; it isn't queued again a second time, as it may be why.
	again bool
	// unreachable is a backup that failed because its destination couldn't
	// be reached, run again once it can be.
	unreachable bool
	// unfinished is what it leaves undone if stopped now.
	unfinished string
	// docker and mover are when it began to wait for each.
	docker, mover time.Time
	paths         []string
	// pos is where in the queue it was, so it waits in its place.
	pos    int
	cancel context.CancelCauseFunc
	done   chan struct{}
	sent   time.Time
}

// New reads the runner's state from repo.
func New(repo *repository.Repository) (*Runner, error) {
	r := &Runner{repo: repo, snaps: map[string]*listing{}, wake: make(chan struct{}, 1), stopped: make(chan struct{})}
	r.idle = sync.NewCond(&r.mu)
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) loc() *time.Location {
	if r.Zone != nil {
		return r.Zone()
	}
	return time.Local
}

// Start removes what a run that died left, queues what was missed while
// the daemon was down, and runs the queue and the schedule until Close.
func (r *Runner) Start() {
	ctx, quit := context.WithCancel(context.Background())
	r.quit = quit
	if r.Host == nil {
		r.Host = folders.System{}
	}
	r.restore()
	r.tune()
	r.Settings.OnChange(func() {
		r.tune()
		r.Wake()
	})
	r.Jobs.OnChange(r.Wake)
	next := r.tick()
	r.looping.Add(1)
	go func() {
		defer r.looping.Done()
		r.loop(ctx, next)
	}()
	r.looping.Go(func() { r.follow(ctx) })
	go r.worker(ctx)
}

// Why Close is called.
type Why int

const (
	// Shutdown is the daemon stopping, as for an update of the plugin.
	Shutdown Why = iota
	ArrayStopping
)

// Close stops the run going, keeps the queue for the next start, and
// returns once the run has put back what it changed, or ctx ends.
func (r *Runner) Close(ctx context.Context, why Why) error {
	r.mu.Lock()
	r.closing = true
	if r.cur != nil {
		r.cur.cancel(map[Why]*stop{Shutdown: errShutdown, ArrayStopping: errArray}[why])
	}
	r.idle.Broadcast()
	r.mu.Unlock()
	if r.quit != nil {
		r.quit()
	}
	done := make(chan struct{})
	go func() {
		<-r.stopped
		r.looping.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Wake has the schedule looked at again now.
func (r *Runner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// A stop is why a run's context was cancelled: what the owner reads.
type stop struct {
	detail string
	// wait, when its disk went, is what the run queued again in its place
	// says while it waits for it.
	wait string
}

func (s *stop) Error() string { return s.detail }

var (
	errByUser   = &stop{detail: "Stopped manually."}
	errShutdown = &stop{detail: "Stopped: the plugin was stopped or updated while it ran."}
	errArray    = &stop{detail: "Stopped: the array was stopped."}
)

// carriesOn ends the detail of a run the owner stopped, for the kinds
// that keep what they did so far.
var carriesOn = map[string]string{
	KindBackup: " The next run carries on from here.",
	KindCopy:   " The next run carries on from here.",
	KindRepair: " Repairing again carries on from here.",
}

// Submit queues a run of a kind of its own, as a restore. It isn't kept
// in the queue across a restart.
func (r *Runner) Submit(s Spec) (Run, error) {
	if s.Work == nil || s.Kind == "" || s.Trigger == "" {
		return Run{}, errors.New("runner: a run needs its kind, trigger and work")
	}
	if err := r.off(); err != nil {
		return Run{}, err
	}
	return r.enqueue(s, false), nil
}

// off refuses a run while nothing can run.
func (r *Runner) off() error {
	if r.Off == "" {
		return nil
	}
	return refuse.Conflict(r.Off)
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// enqueue queues s, unless a run with its key is queued or running: then
// that one is returned, a waiting one asked to try again. With behind, as
// for a copy after a backup, the run goes to the end of the queue even
// when one is queued already, and is queued again behind one running.
func (r *Runner) enqueue(s Spec, behind bool) Run {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.put(s, behind, nil).Run.clone()
}

// put is enqueue with r.mu held; with wait the run is queued waiting.
func (r *Runner) put(s Spec, behind bool, wait *Ended) *run {
	if s.Key != "" {
		if r.cur != nil && r.cur.key == s.Key && !behind && wait == nil {
			return r.cur
		}
		if i := slices.IndexFunc(r.queue, func(x *run) bool { return x.key == s.Key }); i >= 0 {
			x := r.queue[i]
			if wait != nil {
				return x
			}
			if x.State == Waiting {
				x.State, x.Detail, x.ready = Queued, "", nil
			}
			if behind {
				r.queue = append(slices.Delete(r.queue, i, i+1), x)
			}
			r.saveQueue()
			r.publishLocked(x)
			r.idle.Broadcast()
			return x
		}
	}
	x := &run{
		Run: Run{
			ID: newID(), Kind: s.Kind, State: Queued, Trigger: s.Trigger,
			JobID: s.JobID, JobName: s.JobName, DestinationID: s.DestinationID, FromID: s.FromID,
			Queued: r.now().UTC(), Steps: slices.Clone(s.Steps), Restore: s.Restore,
		},
		key: s.Key, work: s.Work, valid: s.valid, awayFails: s.awayFails, steps: s.Steps, done: make(chan struct{}),
	}
	x.DestinationName = r.destName(s.DestinationID)
	x.FromName = r.destName(s.FromID)
	if wait != nil {
		x.State, x.Detail, x.ready, x.WaitsFor = Waiting, wait.Detail, wait.ready, wait.parts
	}
	r.queue = append(r.queue, x)
	r.saveQueue()
	r.publishLocked(x)
	r.touch(x)
	r.idle.Broadcast()
	return x
}

func (r *Runner) destName(id string) string {
	if id == "" {
		return ""
	}
	name, _ := r.Dest.Name(id)
	return name
}

// worker runs the queue, one run at a time, until Close.
func (r *Runner) worker(ctx context.Context) {
	defer close(r.stopped)
	r.refreshAll(ctx)
	for {
		x, ctx := r.next()
		if x == nil {
			return
		}
		r.execute(ctx, x)
	}
}

// next takes the first run that can start from the queue, waiting for
// one, and makes it the run going; nil once closing.
func (r *Runner) next() (*run, context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for !r.closing {
		x := r.pick()
		if x == nil {
			r.idle.Wait()
			continue
		}
		now := r.now().UTC()
		x.State, x.Started, x.Detail, x.Progress = Running, &now, "", &Progress{}
		ctx, cancel := context.WithCancelCause(context.Background())
		x.cancel = cancel
		r.cur = x
		r.saveQueue()
		return x, ctx
	}
	return nil, nil
}

// pick takes the first queued run out of the queue, dropping those with
// nothing left to do; r.mu is held.
func (r *Runner) pick() *run {
	for i := 0; i < len(r.queue); {
		x := r.queue[i]
		if x.State != Queued {
			i++
			continue
		}
		r.queue = slices.Delete(r.queue, i, i+1)
		if x.valid == nil || x.valid() {
			x.pos = i
			return x
		}
		x.State, x.Detail = Stopped, "Its job or destination was removed."
		r.saveQueue()
		r.publishLocked(x)
		close(x.done)
	}
	return nil
}

func (r *Runner) execute(ctx context.Context, x *run) {
	r.publish(x)
	r.touch(x)
	err := r.away(x)
	if err == nil {
		err = r.disturbed(x)
	}
	if err == nil {
		r.busy(x, true)
		r.tune()
		err = x.work(restic.OnWait(ctx, func(on bool) { r.behind(x, on) }), &Handle{r: r, x: x})
		r.busy(x, false)
	}
	cause := context.Cause(ctx)
	x.cancel(nil)
	r.finish(x, err, cause)
}

// behind says while x runs that another server keeps it waiting.
func (r *Runner) behind(x *run, on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x.Detail = ""
	if on {
		names := []string{r.destName(x.DestinationID)}
		if x.FromID != "" {
			names = append(names, r.destName(x.FromID))
		}
		x.Detail = "Waits for another server that is using " + strings.Join(names, " or ") + "."
		x.Log = append(x.Log, LogLine{At: r.now().UTC(), Text: x.Detail})
	}
	r.publishLocked(x)
}

// away is how a run ends whose destination isn't there: it waits for it,
// unless it fails then. It is told before the destination shows busy,
// which hides that it is away.
func (r *Runner) away(x *run) error {
	for _, id := range []string{x.FromID, x.DestinationID} {
		d, err := r.Dest.Get(id)
		if id == "" || err != nil || d.State != dest.Away {
			continue
		}
		var detail string
		switch {
		case x.awayFails != "":
			return End(Failed, d.Name+x.awayFails)
		case x.Kind == KindCopy && id == x.FromID:
			detail = "Waits for " + d.Name + ", which it copies from."
		case x.Kind == KindCopy:
			detail = "Waits for " + d.Name + ", which it copies to."
		default:
			detail = d.Name + " isn't mounted. It runs once it's back."
		}
		return Wait(detail, r.back(id))
	}
	return nil
}

// busyStates are what each kind of run makes its destinations: the one it
// is about, and the one it takes backups from.
var busyStates = map[string][2]dest.State{
	KindBackup:  {dest.ReceivingBackup},
	KindCopy:    {dest.ReceivingCopy, dest.CopyingFrom},
	KindTidy:    {dest.Tidying},
	KindCheck:   {dest.Checking},
	KindRestore: {dest.RestoringFrom},
	KindRepair:  {dest.Repairing, dest.CopyingFrom},
}

func (r *Runner) busy(x *run, on bool) {
	st := busyStates[x.Kind]
	for i, id := range []string{x.DestinationID, x.FromID} {
		if id == "" || st[i] == "" {
			continue
		}
		if on {
			r.Dest.SetBusy(id, st[i])
		} else {
			r.Dest.SetBusy(id, dest.Ready)
		}
	}
}

// finish records how x ended: back in the queue when it waits, else in the
// history.
func (r *Runner) finish(x *run, err, cause error) {
	var s *stop
	var e *Ended
	r.mu.Lock()
	r.cur = nil
	x.Progress = nil
	now := r.now().UTC()
	switch {
	case errors.As(cause, &s):
		x.State, x.Detail = Stopped, s.detail
		if s == errByUser {
			x.Detail += carriesOn[x.Kind]
		}
		x.Detail = strings.TrimSpace(x.Detail + " " + x.unfinished)
	case errors.As(err, &e) && e.State == Waiting:
		x.State, x.Detail, x.ready, x.WaitsFor, x.Started, x.Steps = Waiting, e.Detail, e.ready, e.parts, nil, slices.Clone(x.steps)
		r.queue = slices.Insert(r.queue, min(x.pos, len(r.queue)), x)
		r.saveQueue()
		r.publishLocked(x)
		r.idle.Broadcast()
		r.mu.Unlock()
		r.touch(x)
		r.release()
		return
	case errors.As(err, &e):
		x.State, x.Detail = e.State, e.Detail
	case err != nil:
		x.State, x.Detail = Failed, failure(err)
		x.Log = append(x.Log, LogLine{At: now, Text: refuse.Words(err)})
	default:
		x.State = worst(x.Steps)
	}
	for i := range x.Steps {
		if st := x.Steps[i].State; st == Waiting || st == Running {
			x.Steps[i].State = Skipped
		}
	}
	x.Finished = &now
	switch {
	case s == errShutdown:
		r.first(x, TriggerMissed)
	case s == errArray && r.wanted(x):
		r.first(x, TriggerArray)
	}
	r.record(x)
	r.saveQueue()
	r.publishLocked(x)
	if s != nil && s.wait != "" {
		r.again(x, s.wait)
	}
	close(x.done)
	r.idle.Broadcast()
	r.mu.Unlock()
	r.Forgotten()
	r.touch(x)
	// What a run waits for can come back before it is queued to wait.
	r.release()
}

// Forgotten are the apps a run stopped and that nothing will start again, as
// the server was restarted meanwhile. Those that run since are let go of.
func (r *Runner) Forgotten() []string {
	r.mu.Lock()
	var held []string
	for app, id := range r.holders {
		if r.cur == nil || r.cur.ID != id {
			held = append(held, app)
		}
	}
	r.mu.Unlock()
	if len(held) == 0 {
		return nil
	}
	slices.Sort(held)
	var out, on []string
	for _, app := range held {
		switch {
		case r.Apps.Holds(app) || !r.Apps.Live(app):
		case r.Apps.Idle(app):
			out = append(out, app)
		default:
			on = append(on, app)
		}
	}
	if len(on) > 0 {
		r.mu.Lock()
		for _, app := range on {
			delete(r.holders, app)
		}
		r.saveQueue()
		r.mu.Unlock()
	}
	return out
}

// failure is an error a run's work returned, as the owner reads it.
func failure(err error) string {
	if p, ok := problem.From(err); ok && p.Detail != nil {
		return *p.Detail
	}
	return "It stopped with an error; the log says what."
}

// worst is the outcome of a run that is as bad as its worst step.
func worst(steps []Step) string {
	out := Done
	for _, s := range steps {
		switch s.State {
		case Failed:
			return Failed
		case Warnings, Skipped:
			out = Warnings
		}
	}
	return out
}

// wanted reports whether a run something cut short is to run again: the
// owner asked for it, or missed runs are run.
func (r *Runner) wanted(x *run) bool {
	return x.Trigger == TriggerUser || r.Settings.Get().CatchUp
}

// again queues, waiting with detail, a run whose disk went; r.mu is held.
func (r *Runner) again(x *run, detail string) {
	sp, ok := r.respec(x.Kind, x.key, x.Trigger)
	if !ok || !r.wanted(x) {
		return
	}
	paths := r.watched(x)
	r.put(sp, true, &Ended{State: Waiting, Detail: detail, ready: func() bool { return r.Storage.There(paths) }})
}

// publish tells those watching how x is now.
func (r *Runner) publish(x *run) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.publishLocked(x)
}

func (r *Runner) publishLocked(x *run) {
	r.Feed.Publish("run.changed", x.ID, x.Run.clone())
}

// touch tells the jobs that a run of theirs changed, so their last run and
// state are fetched again.
func (r *Runner) touch(x *run) {
	switch x.Kind {
	case KindBackup:
		r.Jobs.Touch(jobs.KindBackup, x.JobID)
	case KindCopy:
		r.Jobs.Touch(jobs.KindCopy, x.JobID)
	}
}

// ListRuns returns the run going, then the queue in the order it runs.
func (r *Runner) ListRuns() []Run {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Run{}
	if r.cur != nil {
		out = append(out, r.cur.Run.clone())
	}
	for _, x := range r.queue {
		out = append(out, x.Run.clone())
	}
	return out
}

// StopRun stops the run going, starting any app it stopped, and drops the
// runs queued behind it; a run waiting its turn just leaves the queue.
func (r *Runner) StopRun(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil && r.cur.ID == id {
		r.cur.cancel(errByUser)
		var keep []*run
		for _, x := range r.queue {
			if x.State == Waiting {
				keep = append(keep, x)
				continue
			}
			r.drop(x)
		}
		r.queue = keep
		r.saveQueue()
		return nil
	}
	i := slices.IndexFunc(r.queue, func(x *run) bool { return x.ID == id })
	if i < 0 {
		if _, ok := r.finished(id); ok {
			return refuse.Conflict("It has already finished.")
		}
		return refuse.Missing("There is no run " + id + ".")
	}
	x := r.queue[i]
	r.queue = slices.Delete(r.queue, i, i+1)
	if x.State == Waiting {
		// It shows in Activity already, so it stays there.
		now := r.now().UTC()
		x.State, x.Detail, x.Finished = Stopped, "Taken out of the queue.", &now
		r.record(x)
		r.publishLocked(x)
		close(x.done)
	} else {
		r.drop(x)
	}
	r.saveQueue()
	r.idle.Broadcast()
	return nil
}

// drop takes a run that never started out of sight; r.mu is held.
func (r *Runner) drop(x *run) {
	x.State = Stopped
	r.publishLocked(x)
	close(x.done)
	r.touch(x)
}

// first queues at the head of the queue a run of the job x was doing, to
// carry on from where it was stopped, for trigger unless the owner asked for
// it; r.mu is held.
func (r *Runner) first(x *run, trigger string) *run {
	if x.Trigger == TriggerUser {
		trigger = TriggerUser
	}
	sp, ok := r.respec(x.Kind, x.key, trigger)
	if !ok {
		return nil
	}
	n := len(r.queue)
	r.put(sp, false, nil)
	if len(r.queue) == n {
		return nil
	}
	y := r.queue[n]
	r.queue = append([]*run{y}, r.queue[:n]...)
	return y
}

// tune gives restic the settings for the runs it starts now: the upload
// limit of this hour, the cores and the priority.
func (r *Runner) tune() {
	s := r.Settings.Get()
	t := r.Base
	// Mbit/s to KiB/s.
	t.UploadLimit = s.UploadLimitAt(r.now(), r.loc()) * 1_000_000 / 8 / 1024
	t.Cores, t.Priority = s.Cores, s.Priority
	r.Tuner.Set(t)
}

var (
	_ jobs.Runs         = (*Runner)(nil)
	_ dest.Runner       = (*Runner)(nil)
	_ settings.Activity = (*Runner)(nil)
)
