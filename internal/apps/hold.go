package apps

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/repository"
)

var (
	// commandLimit is how long an app's own command can take.
	commandLimit = time.Hour
	// startLimit bounds starting an app again, and makeLimit making it.
	startLimit = 10 * time.Minute
	makeLimit  = time.Hour
	// startAgain are the waits before a container that wouldn't start is
	// tried again: its port or its network can take a moment to be free.
	startAgain = []time.Duration{2 * time.Second, 5 * time.Second}
	// healthyLimit is how long a container that others wait for has to say
	// that it is well.
	healthyLimit = 2 * time.Minute
	// arriveLimit is how long an app that Unraid is about to start is waited
	// for.
	arriveLimit = 10 * time.Minute
	// askAgain are the waits before a Docker that didn't answer is asked
	// again.
	askAgain = []time.Duration{2 * time.Second, 10 * time.Second}
	poll     = time.Second
)

// maxOutput is how much of what a command says is kept: a dump written there
// by mistake would fill the log.
const maxOutput = 64 << 10

// hold is an app that was stopped, or is about to be, as Held keeps it.
type hold struct {
	// Containers are in the order they start, those of other apps that had to
	// stop with it last.
	Containers []stopped `json:"containers"`
	// Make is whether its container has to be made from its template first.
	Make bool `json:"make,omitempty"`
	// Only are the keys of what that container may have, none when its owner
	// made its template here.
	Only []string `json:"only,omitempty"`
	// Failed is whether it couldn't be started again. It is left to the owner.
	Failed bool `json:"failed,omitempty"`
	// Why is what the owner is told of that.
	Why string `json:"why,omitempty"`
}

// stopped is a container as it was before it was stopped.
type stopped struct {
	Name string `json:"name"`
	ID   string `json:"id"`
	// Started tells whether someone has started it since.
	Started string `json:"started"`
	// Run is whether it is to run again.
	Run bool `json:"run"`
	// Healthy is whether those after it wait until it is well.
	Healthy bool `json:"healthy,omitempty"`
}

func (a *Apps) readHeld() {
	b, err := os.ReadFile(a.Held)
	if err == nil {
		err = json.Unmarshal(b, &a.held)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("reading which apps a backup left stopped", "err", err)
	}
}

// setHeld writes down that app id is held as h, or with none that it no longer
// is.
func (a *Apps) setHeld(id string, h *hold) error {
	a.holding.Lock()
	defer a.holding.Unlock()
	next := maps.Clone(a.held)
	if h == nil {
		delete(next, id)
	} else {
		next[id] = *h
	}
	if err := os.MkdirAll(filepath.Dir(a.Held), 0o700); err != nil {
		return err
	}
	temp := a.Held + ".new"
	if err := os.WriteFile(temp, []byte(repository.JSON(next)), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temp, a.Held); err != nil {
		return err
	}
	a.held = next
	return nil
}

func (a *Apps) getHeld(id string) (hold, bool) {
	a.holding.Lock()
	defer a.holding.Unlock()
	h, ok := a.held[id]
	return h, ok
}

// leftovers are the holds no run of now has.
func (a *Apps) leftovers() map[string]hold {
	a.holding.Lock()
	defer a.holding.Unlock()
	out := maps.Clone(a.held)
	maps.DeleteFunc(out, func(id string, _ hold) bool { return a.mine[id] })
	return out
}

func (a *Apps) own(id string, on bool) {
	a.holding.Lock()
	defer a.holding.Unlock()
	if on {
		a.mine[id] = true
	} else {
		delete(a.mine, id)
	}
}

func (a *Apps) stays() bool { return a.Stays != nil && a.Stays() }

// Left are the ids of the apps a run has stopped that still don't run, less
// those Docker no longer has.
func (a *Apps) Left() []string {
	left := a.leftovers()
	if len(left) == 0 {
		return nil
	}
	v := a.look()
	var out []string
	for id, h := range left {
		if slices.ContainsFunc(h.Containers, func(c stopped) bool {
			return c.Run && slices.ContainsFunc(v.containers, func(o docker.Container) bool { return o.Name == c.Name && !o.Running && !o.Paused })
		}) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// Why is why app id, one of Left, couldn't be started.
func (a *Apps) Why(id string) string {
	h, _ := a.getHeld(id)
	return h.Why
}

// Holds reports whether app id was stopped for a run and is still to be
// started or made.
func (a *Apps) Holds(id string) bool {
	h, held := a.getHeld(id)
	return held && !h.Failed
}

// Container is the number of the container of an app that is one, "" when it
// has none.
func (a *Apps) Container(id string) (string, error) {
	st, err := a.state(name(id))
	if errors.Is(err, docker.ErrMissing) {
		return "", nil
	}
	return st.ID, err
}

// Idle reports whether app id doesn't run, and Unraid won't start it by itself.
func (a *Apps) Idle(id string) bool {
	p := a.fresh().apps[id]
	if p == nil || p.Running {
		return false
	}
	starts := a.autostarts()
	return !slices.ContainsFunc(p.containers, func(c docker.Container) bool {
		_, will := starts[c.Name]
		return will
	})
}

// take is app id as Docker has it now, what a run before left stopped having
// been started first.
func (a *Apps) take(id string) (*view, *found) {
	a.letting.Lock()
	defer a.letting.Unlock()
	a.settle()
	v := a.fresh()
	return v, v.apps[id]
}

// ask is take from a Docker that may be too busy to answer the first time. An
// app that isn't found is one Docker doesn't have, or Docker is off.
func (a *Apps) ask(ctx context.Context, id string) (*view, *found, error) {
	v, p := a.take(id)
	for _, d := range askAgain {
		if v.err == nil || wait(ctx, d) != nil {
			break
		}
		v, p = a.take(id)
	}
	if v.err != nil {
		return nil, nil, noAnswer(name(id), v.err)
	}
	return v, p, nil
}

func noAnswer(title string, err error) error {
	return fmt.Errorf("%w, so %s was left as it is: %w", ErrNoAnswer, title, err)
}

// shared are the running containers but those in but that can write to a
// folder or volume app p keeps its state in.
func (a *Apps) shared(v *view, p *found, but []docker.Container) error {
	var errs []error
	for _, c := range v.containers {
		if !c.Running || slices.ContainsFunc(but, func(o docker.Container) bool { return o.ID == c.ID }) {
			continue
		}
		for _, q := range p.Parts {
			own, _ := a.Folders.Resolve(q.Path)
			if brings(q.Kind) && slices.ContainsFunc(c.Mounts, func(m docker.Mount) bool {
				n, _ := a.Folders.Resolve(path.Clean(m.Source))
				return m.Source != "" && !m.ReadOnly && within(n, own)
			}) {
				errs = append(errs, fmt.Errorf("%s uses the same folder as %s, %s, and wasn't stopped, so its files may not fit together", c.Name, p.Name, q.Label))
				break
			}
		}
	}
	return errors.Join(errs...)
}

// Hold runs how's commands in an app, stops the app when how says so, calls
// back, and starts again what it stopped, even once ctx is done. What the
// commands write goes to out. err joins back's error with what went wrong
// getting ready: back is called all the same, since a backup read while the
// app runs beats none. start is why it isn't running again, or ErrStays. An
// app that wasn't running isn't started, and one Docker doesn't have is just
// called back. With ErrNoAnswer it wasn't called back: whether the app runs
// can't be told.
func (a *Apps) Hold(ctx context.Context, id string, how How, out io.Writer, back func(context.Context) error) (err, start error) {
	a.arrive(ctx, id)
	v, p, err := a.ask(ctx, id)
	if err != nil {
		return cmp.Or(ctx.Err(), err), nil
	}
	if p == nil || !p.Running {
		err := back(ctx)
		if p != nil && how.Mode == Stop && ctx.Err() == nil {
			if now := a.fresh().apps[id]; now != nil && now.Running {
				err = errors.Join(err, startedMeanwhile(p.Name))
			}
		}
		return err, nil
	}
	errs := []error{a.commands(ctx, p, how.Commands, out)}
	if ctx.Err() != nil {
		return ctx.Err(), nil
	}
	if how.Mode == Keep {
		return errors.Join(append(errs, back(ctx))...), nil
	}
	others := v.after(p.containers)
	err = a.stop(ctx, p, others, out)
	if errors.Is(err, ErrNoAnswer) && ctx.Err() == nil {
		return errors.Join(err, errors.Join(errs...)), a.start(id)
	}
	errs = append(errs, err, a.shared(v, p, slices.Concat(p.containers, others)))
	if ctx.Err() == nil {
		errs = append(errs, back(ctx))
		if a.touched(id) {
			errs = append(errs, startedMeanwhile(p.Name))
		}
	} else {
		errs = []error{ctx.Err()}
	}
	return errors.Join(errs...), a.start(id)
}

func startedMeanwhile(title string) error {
	return errors.New(title + " was started while it was backed up, so its files may not fit together")
}

// arrive waits for an app that Unraid is about to start: after a boot it
// starts them one by one, which would be in the middle of a backup.
func (a *Apps) arrive(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(ctx, arriveLimit)
	defer cancel()
	for a.dockerStarting() {
		p := a.look().apps[id]
		starts := a.autostarts()
		if p == nil || !slices.ContainsFunc(p.containers, func(c docker.Container) bool {
			_, will := starts[c.Name]
			return will && !c.Running
		}) || wait(ctx, poll) != nil {
			return
		}
	}
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// commands runs those of an app's containers before its backup, in the order
// the containers start. One that fails doesn't keep the others from running.
func (a *Apps) commands(ctx context.Context, p *found, by map[string]string, out io.Writer) error {
	var names []string
	var errs []error
	run := func(in, command string) {
		if command == "" || ctx.Err() != nil {
			return
		}
		if p.Kind == "stack" {
			_, _ = io.WriteString(out, "Running the command in "+in+"\n")
		}
		if err := a.command(ctx, in, command, out); err != nil {
			names, errs = append(names, in), append(errs, err)
		}
	}
	run(p.Containers[0], by[""])
	for _, in := range p.Containers {
		run(in, by[in])
	}
	for _, in := range slices.Sorted(maps.Keys(by)) {
		if in != "" && !slices.Contains(p.Containers, in) {
			names = append(names, in)
			errs = append(errs, errors.New(p.Name+"'s command before its backup didn't run: it has no container "+in+" any more"))
		}
	}
	if len(errs) < 2 {
		return errors.Join(errs...)
	}
	// Only what comes before the colon is told beside the backup.
	return fmt.Errorf("The commands in %s before the backup didn't work: %w", strings.Join(names, " and "), errors.Join(errs...))
}

// command runs a container's own command before its app's backup.
func (a *Apps) command(ctx context.Context, in, command string, out io.Writer) error {
	within, cancel := context.WithTimeout(ctx, commandLimit)
	defer cancel()
	c := &capped{w: out, left: maxOutput}
	err := a.Engine.Exec(within, in, command, c)
	if c.left < 0 {
		_, _ = io.WriteString(out, "\nThe rest of what it wrote is left out.\n")
	}
	switch {
	case err == nil || ctx.Err() != nil:
		return nil
	case within.Err() != nil:
		return errors.New(in + "'s command before its backup took longer than an hour, so it was ended")
	}
	return errors.New(in + "'s command before its backup failed: " + err.Error())
}

// capped passes on the first left bytes; left is below 0 once more came.
type capped struct {
	w    io.Writer
	left int
}

func (c *capped) Write(p []byte) (int, error) {
	if c.left >= 0 {
		n := min(c.left, len(p))
		if _, err := c.w.Write(p[:n]); err != nil {
			return 0, err
		}
		if c.left -= n; n < len(p) {
			c.left = -1
		}
	}
	return len(p), nil
}

// WhileStopped stops an app, calls back, and starts it again if it ran, even
// once ctx is done; back isn't called when it couldn't be stopped. An app
// Docker doesn't have is just called back.
func (a *Apps) WhileStopped(ctx context.Context, id string, back func(context.Context) error) (err, start error) {
	v, p, err := a.ask(ctx, id)
	if err != nil {
		return cmp.Or(ctx.Err(), err), nil
	}
	if p == nil {
		return back(ctx), nil
	}
	if err := a.stop(ctx, p, v.after(p.containers), io.Discard); err != nil {
		return err, a.start(id)
	}
	r := &remaking{a: a, name: p.Name, v: v}
	leads := r.leads()
	err = back(ctx)
	return err, errors.Join(r.links(leads), a.start(id))
}

// after are the running containers that have no network of their own but that
// of one of cs, or of another such one. They lose it when that one stops, and
// have it back only when they are started after it.
func (v *view) after(cs []docker.Container) []docker.Container {
	in := slices.Clone(cs)
	for i := 0; i < len(in); i++ {
		for _, c := range v.containers {
			if c.Running && uses(c, in[i]) && !slices.ContainsFunc(in, func(o docker.Container) bool { return o.ID == c.ID }) {
				in = append(in, c)
			}
		}
	}
	return in[len(cs):]
}

// stop writes down what runs of an app and of others that go with it, and
// stops them, the last to start first. A paused one is stopped too, and left
// so.
func (a *Apps) stop(ctx context.Context, p *found, others []docker.Container, out io.Writer) error {
	a.letting.Lock()
	defer a.letting.Unlock()
	old, _ := a.getHeld(p.ID)
	var h hold
	limits := map[string]time.Duration{}
	usual := 10 * time.Second
	if n, err := strconv.Atoi(a.settings()["DOCKER_TIMEOUT"]); err == nil && n > 0 {
		usual = time.Duration(n) * time.Second
	}
	waited := map[string]bool{}
	for _, c := range p.containers {
		for service, until := range depends(c) {
			waited[service] = waited[service] || until == "service_healthy"
		}
	}
	for _, c := range after(slices.Concat(p.containers, others), uses) {
		st, err := a.state(c.Name)
		if errors.Is(err, docker.ErrMissing) {
			continue
		}
		if err != nil {
			return noAnswer(p.Name, err)
		}
		s := stopped{Name: c.Name, ID: st.ID, Started: st.Started, Run: st.Running, Healthy: waited[c.Labels[labelService]]}
		for _, o := range old.Containers {
			// One a run before couldn't start again is still to run.
			s.Run = s.Run || o.Name == s.Name && o.ID == s.ID && o.Started == s.Started && o.Run
		}
		h.Containers = append(h.Containers, s)
		if st.Running || st.Paused {
			limits[c.Name] = cmp.Or(st.StopLimit, usual)
		}
	}
	a.own(p.ID, true)
	if err := a.setHeld(p.ID, &h); err != nil {
		a.own(p.ID, false)
		return fmt.Errorf("%s wasn't stopped, as that couldn't be written down: %w", p.Name, err)
	}
	for _, c := range others {
		if _, ok := limits[c.Name]; ok {
			_, _ = io.WriteString(out, c.Name+" goes with it, so it is stopped too\n")
		}
	}
	var errs []error
	for _, s := range slices.Backward(h.Containers) {
		limit, ok := limits[s.Name]
		if !ok {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := a.halt(ctx, s.Name, limit); err != nil && !errors.Is(err, docker.ErrMissing) {
			if errors.Is(err, docker.ErrDown) || errors.Is(err, context.DeadlineExceeded) {
				return noAnswer(p.Name, err)
			}
			errs = append(errs, couldNotStop(s.Name, err))
		}
	}
	return errors.Join(errs...)
}

func couldNotStop(name string, err error) error {
	return errors.New(name + " couldn't be stopped: " + err.Error())
}

// state is a container as it is now.
func (a *Apps) state(name string) (docker.State, error) {
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	return a.Engine.Look(ctx, name)
}

// halt stops a container. Docker goes on stopping one whatever becomes of who
// asked, and one started meanwhile stops all the same, so that is waited for
// even once ctx is done, unless nothing is to be started now.
func (a *Apps) halt(ctx context.Context, name string, limit time.Duration) error {
	done := make(chan error, 1)
	go func() {
		stopping, cancel := context.WithCancel(context.Background())
		if limit > 0 {
			stopping, cancel = context.WithTimeout(context.Background(), limit+2*time.Minute)
		}
		defer cancel()
		done <- a.Engine.Stop(stopping, name, limit)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	if a.stays() {
		return ctx.Err()
	}
	return <-done
}

// touched reports whether someone has started a container of app id's since it
// was stopped.
func (a *Apps) touched(id string) bool {
	h, _ := a.getHeld(id)
	return slices.ContainsFunc(h.Containers, func(c stopped) bool {
		st, err := a.state(c.Name)
		return err == nil && c.Run && st.Started != "" && st.Started != c.Started
	})
}

// start has what a run held of app id go on, unless nothing is to be started
// now.
func (a *Apps) start(id string) error {
	a.letting.Lock()
	defer a.letting.Unlock()
	defer a.own(id, false)
	h, ok := a.getHeld(id)
	if !ok {
		return nil
	}
	if a.stays() && (h.Make || slices.ContainsFunc(h.Containers, func(c stopped) bool { return c.Run })) {
		return ErrStays
	}
	return a.release(id, h)
}

// release starts the containers of h that are to run. What can't be started
// is left written down; while Docker doesn't run, to be started once it does.
func (a *Apps) release(id string, h hold) error {
	limit := startLimit
	if h.Make {
		limit += makeLimit
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var errs []error
	var left []stopped
	if h.Make {
		if err := a.make(ctx, id, &h, io.Discard); errors.Is(err, docker.ErrDown) {
			return waits(name(id))
		} else if err != nil {
			not := &NotRemade{Why: name(id) + "'s container couldn't be made again: " + strings.TrimSuffix(err.Error(), ".") + ".", Next: "It is set up as it was before. Restore it again."}
			if _, err := a.state(name(id)); errors.Is(err, docker.ErrMissing) {
				not.Next = "Add it from its template on the Docker page."
			}
			if more := (*excess)(nil); errors.As(err, &more) {
				not.Next = "Look at what else is in that backup before you use it."
			}
			errs = append(errs, not)
		}
	}
	for _, c := range h.Containers {
		if !c.Run {
			continue
		}
		err := a.bring(ctx, c)
		if errors.Is(err, docker.ErrDown) {
			return waits(name(id))
		}
		if err != nil {
			errs, left = append(errs, err), append(left, c)
		}
	}
	if len(left) == 0 {
		return errors.Join(append(errs, a.setHeld(id, nil))...)
	}
	err := errors.Join(errs...)
	return errors.Join(err, a.setHeld(id, &hold{Containers: left, Failed: true, Why: Told(err)}))
}

func waits(title string) error {
	return fmt.Errorf("Docker stopped while %s was stopped, so %w", title, ErrWaits)
}

// bring starts a container that a run stopped, unless its owner has started or
// removed it meanwhile. One made anew by an update meanwhile is started: the
// update found it stopped, and left it so.
func (a *Apps) bring(ctx context.Context, c stopped) error {
	st, err := a.state(c.Name)
	for n := 0; errors.Is(err, docker.ErrMissing) && n < 3; n++ {
		// An update removes it just before it makes the new one.
		if wait(ctx, poll) != nil {
			break
		}
		st, err = a.state(c.Name)
	}
	switch {
	case errors.Is(err, docker.ErrMissing):
		slog.Info("a container that was stopped for a backup or a restore is gone", "container", c.Name)
		return nil
	case err != nil:
		return couldNotStart(c.Name, err)
	case st.Running || st.Paused:
		return nil
	case st.ID == c.ID && st.Started != c.Started, st.ID != c.ID && st.Started != "":
		slog.Info("a container was started and stopped again since a backup or a restore stopped it, so it stays stopped", "container", c.Name)
		return nil
	}
	if gone := a.gone(ctx, c.Name); gone != "" {
		return errors.New(c.Name + " wasn't started again: its folder " + gone + " isn't there")
	}
	err = a.Engine.Start(ctx, c.Name)
	for _, d := range startAgain {
		if err == nil || errors.Is(err, docker.ErrDown) || wait(ctx, d) != nil {
			break
		}
		err = a.Engine.Start(ctx, c.Name)
	}
	if err != nil {
		return couldNotStart(c.Name, err)
	}
	if c.Healthy {
		a.well(ctx, c.Name)
	}
	return nil
}

func couldNotStart(name string, err error) error {
	return fmt.Errorf("%s couldn't be started again: %w", name, err)
}

// gone is a folder of a container's that isn't there. Docker would make it,
// which on a disk that isn't mounted is in memory, and in /mnt/user a share.
func (a *Apps) gone(ctx context.Context, name string) string {
	cs, err := a.Engine.Containers(ctx)
	if err != nil {
		return ""
	}
	for _, c := range cs {
		for _, m := range c.Mounts {
			if c.Name != name || m.Type != "bind" || !within(m.Source, "/mnt") {
				continue
			}
			if _, err := os.Stat(a.Host.Path(m.Source)); errors.Is(err, os.ErrNotExist) {
				return m.Source
			}
		}
	}
	return ""
}

// well waits until a container says that it is well, or not.
func (a *Apps) well(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(ctx, healthyLimit)
	defer cancel()
	for {
		if st, err := a.state(name); err != nil || !st.Running || st.Health != "starting" || wait(ctx, poll) != nil {
			return
		}
	}
}

// settle starts what a run that is over left stopped, once Docker runs and
// nothing says to wait. a.letting is held.
func (a *Apps) settle() {
	left := a.leftovers()
	if len(left) == 0 && a.mended || a.stays() || !a.look().up {
		return
	}
	if !a.mended && a.Mend != nil && !a.Mend(a.untouched) {
		return
	}
	a.mended = true
	for _, id := range slices.Sorted(maps.Keys(left)) {
		h := left[id]
		if h.Failed {
			if a.over(h) {
				if err := a.setHeld(id, nil); err != nil {
					slog.Warn("forgetting an app that runs again", "app", id, "err", err)
				}
			}
			continue
		}
		err := a.release(id, h)
		if err != nil {
			slog.Warn("starting an app that a run left stopped", "app", id, "err", err)
			if now, held := a.getHeld(id); held && !now.Failed {
				continue
			}
		}
		if a.Settled != nil {
			a.Settled(id, err)
		}
	}
}

// over reports whether the owner has seen to every container of h.
func (a *Apps) over(h hold) bool {
	return !slices.ContainsFunc(h.Containers, func(c stopped) bool {
		st, err := a.state(c.Name)
		if errors.Is(err, docker.ErrMissing) {
			return false
		}
		return err != nil || !st.Running && st.ID == c.ID && st.Started == c.Started
	})
}

// untouched reports whether nothing of app id's can have run since a run that
// is over held it, or it was never here.
func (a *Apps) untouched(id string) bool {
	h, held := a.getHeld(id)
	if own, ok := strings.CutPrefix(id, "container:"); ok && !slices.ContainsFunc(h.Containers, func(c stopped) bool { return c.Name == own }) {
		if _, err := a.state(own); !errors.Is(err, docker.ErrMissing) {
			return false
		}
	} else if !ok && !held {
		return a.look().apps[id] == nil
	}
	return !slices.ContainsFunc(h.Containers, func(c stopped) bool {
		st, err := a.state(c.Name)
		if errors.Is(err, docker.ErrMissing) {
			return false
		}
		return err != nil || st.Running || st.ID != c.ID || st.Started != c.Started
	})
}

// Watch starts, once Docker is up and Stays allows it, the apps that runs now
// over left stopped, and publishes apps.changed when what List says has
// changed, until ctx is done. What a run holds now it leaves alone.
func (a *Apps) Watch(ctx context.Context) {
	changed := make(chan struct{}, 1)
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		a.follow(ctx, changed)
	}()
	defer func() { <-followed }()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	var last string
	var asked time.Time
	for ctx.Err() == nil {
		// What isn't Docker's, such as a template or an icon, has no events.
		if time.Since(asked) > time.Minute {
			a.fresh()
			asked = time.Now()
		}
		a.letting.Lock()
		a.settle()
		a.letting.Unlock()
		now := repository.JSON(a.List())
		if last != "" && last != now {
			a.Feed.Publish("apps.changed", "", nil)
		}
		last = now
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-changed:
			// They come several at once.
			_ = wait(ctx, 300*time.Millisecond)
			select {
			case <-changed:
			default:
			}
			asked = time.Time{}
		}
	}
}

// follow follows Docker, again each time it comes back, and tells of changes.
func (a *Apps) follow(ctx context.Context, changed chan<- struct{}) {
	tell := func(on bool) {
		a.mu.Lock()
		if a.followed = on; !on {
			a.cur = nil
		}
		a.mu.Unlock()
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	for down := false; ctx.Err() == nil; _ = wait(ctx, 2*time.Second) {
		err := a.Engine.Follow(ctx, func() {
			down = false
			tell(true)
		})
		if !down {
			tell(false)
		}
		if down = true; err != nil && !errors.Is(err, docker.ErrDown) && ctx.Err() == nil {
			slog.Warn("following Docker", "err", err)
		}
	}
}
