package vms

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/repository"
)

// How a machine is backed up. Stop is as an app's.
const (
	Stop     = apps.Stop
	Pause    = "pause"
	Snapshot = "snapshot"
)

var (
	// downLimit is how long a machine has to shut down. It is never forced.
	downLimit = 10 * time.Minute
	// nudge is how often it is told again: a guest can miss it while its
	// screen sleeps.
	nudge = time.Minute
	// late is how long after it was told one that shuts down after all is
	// started again.
	late = 30 * time.Minute
	poll = 2 * time.Second
	// startAgain are the waits before one that wouldn't start is tried again:
	// a device passed through can take a moment to be free.
	startAgain = []time.Duration{2 * time.Second, 5 * time.Second}
	// actLimit bounds starting, pausing or resuming one.
	actLimit = 2 * time.Minute
)

// hold is a machine that was shut down or paused, or is about to be, as Held
// keeps it. A snapshot isn't in it: that is in the machine's definition, which
// outlives the server.
type hold struct {
	UUID string `json:"uuid"`
	Mode string `json:"mode"`
	// Run is whether it is to run again.
	Run bool `json:"run"`
	// Asked is when it was told to shut down, until it has.
	Asked time.Time `json:"asked"`
	// Failed is whether it couldn't be let go. It is left to the owner.
	Failed bool   `json:"failed,omitempty"`
	Why    string `json:"why,omitempty"`
}

func (v *VMs) readHeld() {
	b, err := os.ReadFile(v.Held)
	if err == nil {
		err = json.Unmarshal(b, &v.held)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("reading which virtual machines a backup left stopped", "err", err)
	}
}

// setHeld writes down that machine id is held as h, or with none that it no
// longer is.
func (v *VMs) setHeld(id string, h *hold) error {
	v.holding.Lock()
	defer v.holding.Unlock()
	next := maps.Clone(v.held)
	if h == nil {
		delete(next, id)
	} else {
		next[id] = *h
	}
	if err := os.MkdirAll(filepath.Dir(v.Held), 0o700); err != nil {
		return err
	}
	temp := v.Held + ".new"
	if err := os.WriteFile(temp, []byte(repository.JSON(next)), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temp, v.Held); err != nil {
		return err
	}
	v.held = next
	return nil
}

func (v *VMs) getHeld(id string) (hold, bool) {
	v.holding.Lock()
	defer v.holding.Unlock()
	h, ok := v.held[id]
	return h, ok
}

func (v *VMs) own(id string, on bool) {
	v.holding.Lock()
	defer v.holding.Unlock()
	if on {
		v.mine[id] = true
	} else {
		delete(v.mine, id)
	}
}

// leftovers are the holds the run of now doesn't have.
func (v *VMs) leftovers() map[string]hold {
	v.holding.Lock()
	defer v.holding.Unlock()
	out := maps.Clone(v.held)
	maps.DeleteFunc(out, func(id string, _ hold) bool { return v.mine[id] })
	return out
}

func (v *VMs) stays() bool { return v.Stays != nil && v.Stays() }

// Left are the ids of the machines a run held that couldn't be let go, and
// still don't run.
func (v *VMs) Left() []string {
	var out []string
	for id, h := range v.leftovers() {
		if m := v.known(id); h.Failed && m != nil && (off(m.state) || still(m.state)) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// Why is why machine id, one of Left, couldn't be let go.
func (v *VMs) Why(id string) string {
	h, _ := v.getHeld(id)
	return h.Why
}

// Holds reports whether machine id was stopped for a run and is still to be
// started.
func (v *VMs) Holds(id string) bool {
	h, held := v.getHeld(id)
	return held && !h.Failed
}

// notStarted is why a machine doesn't run as it did, and what comes next.
type notStarted struct{ why, next string }

func (e *notStarted) Error() string { return e.why }

// Next is what the owner does, or waits for.
func (e *notStarted) Next() string { return e.next }

// waits is a start error for what is done later by itself, as is apps' one.
type waits struct {
	text string
	as   error
}

func (w waits) Error() string        { return w.text }
func (w waits) Is(target error) bool { return target == w.as }

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// act has virsh do something that is to be over even when its run is stopped.
func (v *VMs) act(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), actLimit)
	defer cancel()
	_, err := v.virsh(ctx, args...)
	v.fresh()
	return err
}

// take is machine id as it is now, what a run before left having been let go
// first. It is nil when libvirt has none.
func (v *VMs) take(id string) (*machine, error) {
	v.letting.Lock()
	defer v.letting.Unlock()
	v.settle(true)
	m, err := v.find(id)
	if err != nil {
		return nil, noAnswer(Name(id), err)
	}
	if why := v.Stuck()[id]; why != "" {
		return nil, &apps.NotRead{Why: why}
	}
	return m, nil
}

// Hold keeps a machine's disks still as how says, calls back, and lets it run
// on, even once ctx is done. One that doesn't run, or is paused, is just called
// back. What it does is written to out. With an apps.NotRead it wasn't called
// back, as reading disks that change is worth nothing. start is why the machine
// doesn't run as it did.
func (v *VMs) Hold(ctx context.Context, id string, how apps.How, out io.Writer, back func(context.Context) error) (err, start error) {
	m, err := v.take(id)
	if err != nil {
		return err, nil
	}
	if m != nil && m.state == "in shutdown" {
		if err := v.awaitOff(ctx, m, nil); err != nil {
			return err, nil
		}
		m.state = "shut off"
	}
	if m == nil || off(m.state) || still(m.state) {
		err := back(ctx)
		if m != nil && ctx.Err() == nil {
			if now, _ := v.state(m.uuid); now != "" && !off(now) && !still(now) {
				err = errors.Join(err, ranMeanwhile(m.Name))
			}
		}
		return err, nil
	}
	switch how.Mode {
	case Pause:
		return v.paused(ctx, m, out, back)
	case Snapshot:
		return v.snapshotted(ctx, m, out, back)
	}
	if err := v.shutdown(ctx, m); err != nil {
		return err, v.letGo(id)
	}
	_, _ = io.WriteString(out, "shut down for its backup\n")
	err = back(ctx)
	if now, _ := v.state(m.uuid); now != "" && !off(now) {
		err = errors.Join(err, ranMeanwhile(m.Name))
	}
	if start = v.letGo(id); start == nil {
		_, _ = io.WriteString(out, "started again\n")
	}
	return err, start
}

func ranMeanwhile(name string) error {
	return errors.New(name + " was started while it was backed up, so its disks may not be whole")
}

// WhileStopped shuts a machine down, calls back, and starts it again if it ran,
// even once ctx is done; back isn't called when it didn't shut down. One
// libvirt doesn't have is just called back.
func (v *VMs) WhileStopped(ctx context.Context, id string, back func(context.Context) error) (err, start error) {
	m, err := v.take(id)
	if err != nil {
		return err, nil
	}
	if m == nil {
		return back(ctx), nil
	}
	if err := v.shutdown(ctx, m); err != nil {
		return err, v.letGo(id)
	}
	return back(ctx), v.letGo(id)
}

func (v *VMs) paused(ctx context.Context, m *machine, out io.Writer, back func(context.Context) error) (err, start error) {
	if err := v.hold(m, Pause); err != nil {
		return err, nil
	}
	if err := v.act("suspend", m.uuid); err != nil {
		return &apps.NotRead{Why: m.Name + " couldn't be paused, so it wasn't backed up", Err: err}, v.letGo(m.id)
	}
	_, _ = io.WriteString(out, "paused for its backup\n")
	err = back(ctx)
	if now, _ := v.state(m.uuid); now != "" && now != "paused" {
		err = errors.Join(err, ranMeanwhile(m.Name))
	}
	if start = v.letGo(m.id); start == nil {
		_, _ = io.WriteString(out, "resumed\n")
	}
	return err, start
}

// hold writes down what is about to be done to a machine.
func (v *VMs) hold(m *machine, mode string) error {
	v.own(m.id, true)
	h := hold{UUID: m.uuid, Mode: mode, Run: !off(m.state) && m.state != "in shutdown", Asked: time.Now()}
	if err := v.setHeld(m.id, &h); err != nil {
		v.own(m.id, false)
		return &apps.NotRead{Why: m.Name + " was left as it is, as what is done to it couldn't be written down", Err: err}
	}
	return nil
}

// shutdown has a machine shut down, and waits until it has.
func (v *VMs) shutdown(ctx context.Context, m *machine) error {
	if err := v.hold(m, Stop); err != nil || off(m.state) {
		return err
	}
	switch m.state {
	case "paused":
		// It can't hear of it while paused.
		if err := v.act("resume", m.uuid); err != nil {
			return &apps.NotRead{Why: m.Name + " couldn't be resumed to be shut down", Err: err}
		}
	case "pmsuspended":
		if err := v.act("dompmwakeup", m.uuid); err != nil {
			return &apps.NotRead{Why: m.Name + " couldn't be woken to be shut down", Err: err}
		}
	}
	if err := v.awaitOff(ctx, m, func() error { return v.act("shutdown", m.uuid) }); err != nil {
		return err
	}
	h, _ := v.getHeld(m.id)
	h.Asked = time.Time{}
	return v.setHeld(m.id, &h)
}

// awaitOff waits until a machine is off, telling it to with tell, if any.
func (v *VMs) awaitOff(ctx context.Context, m *machine, tell func() error) error {
	began := time.Now()
	var told time.Time
	for {
		if tell != nil && time.Since(told) >= nudge {
			if err := tell(); err != nil && told.IsZero() {
				return &apps.NotRead{Why: m.Name + " couldn't be told to shut down", Err: err}
			}
			told = time.Now()
		}
		switch now, err := v.state(m.uuid); {
		case err != nil && !v.up():
			return noAnswer(m.Name, err)
		case err == nil && off(now):
			return nil
		case time.Since(began) >= downLimit:
			return &apps.NotRead{Why: m.Name + " didn't shut down within 10 minutes, and it isn't forced to"}
		}
		if err := wait(ctx, poll); err != nil {
			return err
		}
	}
}

// letGo has the machine a run held go on, unless none is to be started now.
func (v *VMs) letGo(id string) error {
	v.letting.Lock()
	defer v.letting.Unlock()
	defer v.own(id, false)
	h, ok := v.getHeld(id)
	if !ok {
		return nil
	}
	if h.Run && h.Mode == Stop && v.stays() {
		return apps.ErrStays
	}
	return v.release(id, h)
}

// release starts or resumes the machine of h. One that can't be is left
// written down; while libvirt doesn't run, to be let go once it does.
func (v *VMs) release(id string, h hold) error {
	name := Name(id)
	now, err := v.state(h.UUID)
	switch {
	case !h.Run:
		return v.setHeld(id, nil)
	case err != nil && !v.up():
		return waits{"the VM manager stopped while " + name + " was held, so it is started once that runs again", apps.ErrWaits}
	case err != nil:
		if m, gone := v.find(id); gone == nil && m == nil {
			return v.setHeld(id, nil)
		}
	case h.Mode == Pause && now == "paused":
		err = v.act("resume", h.UUID)
	case h.Mode == Pause:
	case off(now):
		if err = v.act("start", h.UUID); err != nil {
			for _, d := range startAgain {
				time.Sleep(d)
				if err = v.act("start", h.UUID); err == nil {
					break
				}
			}
		}
	case time.Since(h.Asked) < late:
		// It was told to shut down, and may do so yet.
		return nil
	}
	if err == nil {
		return v.setHeld(id, nil)
	}
	failed := &notStarted{name + " couldn't be started again: " + err.Error(), "Start it on the VMs page."}
	if h.Mode == Pause {
		failed = &notStarted{name + " couldn't be resumed: " + err.Error(), "Resume it on the VMs page."}
	}
	h.Failed, h.Why = true, apps.Told(failed)
	return cmp.Or(v.setHeld(id, &h), error(failed))
}

// settle lets go what a run that is over left held, and merges the snapshots
// it left, once libvirt runs and nothing says to wait. Snapshots that couldn't
// be are left for a while, unless now. v.letting is held.
func (v *VMs) settle(now bool) {
	if !v.up() || v.stays() {
		return
	}
	if !v.mended && v.Mend != nil && !v.Mend(v.untouched) {
		return
	}
	v.mended = true
	left := v.leftovers()
	for _, id := range slices.Sorted(maps.Keys(left)) {
		h := left[id]
		if h.Failed {
			if st, err := v.state(h.UUID); err == nil && !off(st) && !still(st) {
				if err := v.setHeld(id, nil); err != nil {
					slog.Warn("forgetting a virtual machine that runs again", "id", id, "err", err)
				}
			}
			continue
		}
		err := v.release(id, h)
		if err != nil {
			slog.Warn("starting a virtual machine that a run left stopped", "id", id, "err", err)
		}
		if after, held := v.getHeld(id); held && !after.Failed {
			continue
		}
		if v.Settled != nil {
			v.Settled(id, err)
		}
	}
	v.mergeLeft(now)
}

// untouched reports whether machine id can't have run since a run that is over
// held it, or isn't here.
func (v *VMs) untouched(id string) bool {
	m, err := v.find(id)
	if err != nil || m == nil {
		return err == nil
	}
	h, held := v.getHeld(id)
	return held && h.Mode == Stop && off(m.state)
}
