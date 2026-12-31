package runner

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/vms"
)

const (
	// dockerWait is how long a run with apps waits for Docker to start, and one
	// with virtual machines for the VM manager.
	dockerWait = 10 * time.Minute
)

// followEvery is how often the runs waiting look whether they can go.
var followEvery = 5 * time.Second

// OnStorage follows the disks and pools that come and go; the wiring calls it
// after dest's Recheck. When one goes, the run using it is stopped and waits
// for it.
func (r *Runner) OnStorage(ev folders.Event) {
	if ev.Kind == folders.Mounted {
		r.release()
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	x := r.cur
	if x == nil {
		return
	}
	uses := slices.ContainsFunc(r.watched(x), func(p string) bool {
		return slices.ContainsFunc(ev.Paths, func(m string) bool { return within(p, m) })
	})
	if uses {
		x.cancel(&stop{detail: "Stopped: the disk it used was unmounted.", wait: "Waits for its disk to be mounted again."})
	}
}

// watched are the folders on this server x uses: what its work reads now,
// and its destinations' own; r.mu is held.
func (r *Runner) watched(x *run) []string {
	out := slices.Clone(x.paths)
	for _, id := range []string{x.DestinationID, x.FromID} {
		if f, ok := r.Dest.Folder(id); ok {
			out = append(out, f)
		}
	}
	return out
}

// disturbed is how a scheduled run ends that the settings have wait for the
// mover or a parity check. One the owner asked for goes at once, and so does a
// copy after a backup, which has waited.
func (r *Runner) disturbed(x *run) error {
	if x.Trigger == TriggerUser || x.Trigger == TriggerAfter {
		return nil
	}
	why := r.disturbance(x)
	if why == "" {
		return nil
	}
	return Wait(why, func() bool { return r.disturbance(x) == "" })
}

func (r *Runner) disturbance(x *run) string {
	set, now := r.Settings.Get(), r.now()
	st := r.Array.Status()
	if set.WaitMover && st.Mover {
		r.mu.Lock()
		if x.mover.IsZero() {
			x.mover = now
		}
		waits := !set.MoverLimit || now.Sub(x.mover) < time.Duration(set.MoverHours)*time.Hour
		r.mu.Unlock()
		if waits {
			return "Waits for the mover to finish."
		}
	}
	if set.WaitParity && st.ParityCheck {
		return "Waits for " + cmp.Or(syncs[st.Sync], syncs[array.ParityCheck]) + "."
	}
	return ""
}

// syncs are what goes over every disk, and is slowed by a backup reading them.
var syncs = map[array.Sync]string{
	array.ParityCheck: "the parity check to finish",
	array.ParitySync:  "parity to be built",
	array.Rebuild:     "the disk's rebuild to finish",
	array.ReadCheck:   "the read check to finish",
	array.Clear:       "the new disk to be cleared",
}

// coming is what x, which has these apps, waits for: Docker or the VM manager,
// if it is starting and hasn't kept x for dockerWait yet. One the owner stopped
// or turned off isn't waited for.
func (r *Runner) coming(x *run, held []jobs.App) string {
	what := ""
	for _, a := range held {
		d, name := r.Apps.Docker, "Docker"
		if vms.Is(a.ID) {
			d, name = r.Apps.VMs, "the VM manager"
		}
		if st := d(); st.State == apps.Down && st.Starting {
			what = name
			break
		}
	}
	if what == "" {
		return ""
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if x.docker.IsZero() {
		x.docker = now
	}
	if now.Sub(x.docker) >= dockerWait {
		return ""
	}
	return what
}

// follow lets the runs that wait go once they can. Nothing tells of the mover,
// a parity check or Docker, so they are looked at.
func (r *Runner) follow(ctx context.Context) {
	t := time.NewTicker(followEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.release()
		}
	}
}

// release queues the waiting runs that can run now.
func (r *Runner) release() {
	r.mu.Lock()
	ready := map[*run]func() bool{}
	for _, x := range r.queue {
		if x.State == Waiting && x.ready != nil {
			ready[x] = x.ready
		}
	}
	r.mu.Unlock()
	maps.DeleteFunc(ready, func(_ *run, f func() bool) bool { return !f() })
	if len(ready) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.queue {
		if ready[x] == nil || x.State != Waiting {
			continue
		}
		x.State, x.Detail, x.ready = Queued, "", nil
		r.publishLocked(x)
	}
	// The copies after them found nothing new while they waited.
	for x := range ready {
		if b, ok := r.Jobs.Backup(x.JobID); ok && x.Kind == KindBackup && x.Trigger != TriggerUser {
			r.copiesAfter(b)
		}
	}
	r.saveQueue()
	r.idle.Broadcast()
}

// copiesAfter queues the copies that run after b; r.mu is held.
func (r *Runner) copiesAfter(b jobs.Backup) []Run {
	var out []Run
	for _, c := range r.Jobs.Copies() {
		if c.When.Mode == jobs.ModeAfter && len(c.Carries([]jobs.Backup{b})) > 0 {
			out = append(out, r.put(r.copySpec(c.ID, TriggerAfter), true, nil).Run.clone())
		}
	}
	return out
}

// Reached runs what waited for a destination to be reachable, and, when
// missed runs are run, the backups to it that failed because it couldn't
// be reached; dest calls it when a test or a new login works.
func (r *Runner) Reached(destID string) {
	r.release()
	if r.Off != "" || !r.Settings.Get().CatchUp {
		return
	}
	for _, b := range r.Jobs.Backups() {
		if b.DestinationID != destID || !b.Runs() {
			continue
		}
		r.mu.Lock()
		e, ok := r.lastFinished(KindBackup, b.ID)
		r.mu.Unlock()
		if ok && e.State == Failed && e.Unreachable {
			r.backups([]string{b.ID}, true, TriggerMissed)
		}
	}
}

// back is ready once destination id is there and can be reached.
func (r *Runner) back(id string) func() bool {
	return func() bool {
		d, err := r.Dest.Get(id)
		return err == nil && d.State != dest.Away && d.State != dest.Unreachable
	}
}

var _ Array = (*array.Array)(nil)
