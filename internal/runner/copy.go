package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/restic"
)

// listing is what a destination holds, as last listed: kept so a copy's
// state is cheap to tell, and listed again by the runs that change it.
type listing struct {
	snaps []restic.Snapshot
	at    time.Time
}

// group is one backup as the owner counts them: the snapshots of one run
// of a backup, which all take the run's start as their time.
type group struct {
	backup string
	at     int64
}

func groupOf(s restic.Snapshot) group {
	g := group{at: s.Time.Unix()}
	for _, t := range s.Tags {
		if id, ok := strings.CutPrefix(t, "backup:"); ok {
			g.backup = id
		}
	}
	return g
}

// refresh lists what a destination holds again.
func (r *Runner) refresh(ctx context.Context, id string) error {
	repo, err := r.Dest.Repo(id)
	if err != nil {
		return err
	}
	snaps, err := r.Restic.Snapshots(ctx, repo, nil)
	if err != nil {
		return err
	}
	r.mu.Lock()
	// It can have been removed meanwhile, and a new one can get its id.
	there := slices.Contains(r.Dest.IDs(), id)
	if there {
		r.snaps[id] = &listing{snaps: snaps, at: r.now()}
	}
	r.mu.Unlock()
	if !there {
		return errors.New("the destination was removed")
	}
	return r.Dest.Found(snaps)
}

// Listed is what a destination holds as last listed, and when that was, zero
// when it hasn't been since the daemon started.
func (r *Runner) Listed(id string) ([]restic.Snapshot, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.snaps[id]
	if l == nil {
		return nil, time.Time{}
	}
	return slices.Clone(l.snaps), l.at
}

// List lists what a destination holds again, and keeps it for Listed.
func (r *Runner) List(ctx context.Context, id string) ([]restic.Snapshot, error) {
	if err := r.refresh(ctx, id); err != nil {
		return nil, err
	}
	snaps, _ := r.Listed(id)
	return snaps, nil
}

// refreshAll lists what each destination there now holds, before the
// first run, and has the copies' states fetched again.
func (r *Runner) refreshAll(ctx context.Context) {
	for _, id := range r.confirmed() {
		if d, err := r.Dest.Get(id); err != nil || d.State == dest.Away {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		err := r.refresh(ctx, id)
		cancel()
		if err != nil {
			slog.Debug("listing a destination", "destination", id, "err", err)
			continue
		}
		held, elsewhere, _ := r.held(id)
		if err := r.Dest.Record(id, func(f *dest.Figures) { f.Held, f.HeldElsewhere = held, elsewhere }); err != nil {
			slog.Warn("recording a destination's figures", "destination", id, "err", err)
		}
	}
	for _, c := range r.Jobs.Copies() {
		r.Jobs.Touch(jobs.KindCopy, c.ID)
	}
}

// held counts the backups at a destination as last listed, and those another
// server made.
func (r *Runner) held(id string) (held, elsewhere int, ok bool) {
	r.mu.Lock()
	l := r.snaps[id]
	r.mu.Unlock()
	if l == nil {
		return 0, 0, false
	}
	held, elsewhere = r.Dest.Count(l.snaps)
	return held, elsewhere, true
}

// LastSize is what a backup's newest run at a destination read, as the
// destination was last listed, for jobs.
func (r *Runner) LastSize(backupID, destID string) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.snaps[destID]
	if l == nil {
		return 0, false
	}
	var last group
	var n int64
	for _, s := range l.snaps {
		switch g := groupOf(s); {
		case g.backup != backupID:
		case g.at > last.at:
			last, n = g, int64(s.Bytes)
		case g == last:
			n += int64(s.Bytes)
		}
	}
	return n, last.backup != ""
}

// figures records at a destination what a run just did: the backups it
// holds, its last one now, and added to what is stored, which is counted
// afresh for a disk when it isn't known.
func (r *Runner) figures(ctx context.Context, repo restic.Repo, id string, added int64) {
	held, elsewhere, ok := r.held(id)
	d, err := r.Dest.Get(id)
	if err != nil {
		return
	}
	var stored *int64
	switch {
	case d.Stored != nil:
		n := *d.Stored + added
		stored = &n
	case d.Kind == dest.Disk:
		if st, err := r.Restic.Stats(ctx, repo, restic.StatsOptions{Mode: restic.RawData}); err == nil {
			n := int64(st.TotalSize)
			stored = &n
		}
	}
	now := r.now().UTC()
	err = r.Dest.Record(id, func(f *dest.Figures) {
		if ok {
			f.Held, f.HeldElsewhere = held, elsewhere
		}
		if stored != nil {
			f.Stored = stored
		}
		f.LastBackup = &now
	})
	if err != nil {
		slog.Warn("recording a destination's figures", "destination", id, "err", err)
	}
	if err := r.Dest.Measure(ctx, id); err != nil {
		slog.Debug("measuring a destination", "destination", id, "err", err)
	}
}

// lack is what a copy has still to send of one backup: its runs, and their
// snapshots, oldest first.
type lack struct {
	runs  []group
	snaps []string
}

// lacking are, for each backup in bs, the runs at c's From that its To
// doesn't have and c's keep rule would keep there, and when To has every one
// up to; ok is false while either isn't listed.
func (r *Runner) lacking(c jobs.Copy, bs []jobs.Backup) (lacks map[string]lack, upTo time.Time, ok bool) {
	r.mu.Lock()
	lf, lt := r.snaps[c.FromID], r.snaps[c.ToID]
	r.mu.Unlock()
	if lf == nil || lt == nil {
		return nil, time.Time{}, false
	}
	has := map[string]bool{}
	for _, s := range lt.snaps {
		has[s.Root()] = true
	}
	// Whether To lacks some of each run that To has or would keep.
	missing := map[group]bool{}
	lacks = map[string]lack{}
	for _, b := range bs {
		var all []restic.Snapshot
		for _, s := range lt.snaps {
			if r.ours(s, b.ID) {
				all = append(all, s)
			}
		}
		for _, s := range lf.snaps {
			if r.ours(s, b.ID) && !has[s.Root()] {
				all = append(all, s)
			}
		}
		expired := r.expired(all, c.KeepFor(b))
		var l lack
		for _, s := range lf.snaps {
			g, there := groupOf(s), has[s.Root()]
			if !r.ours(s, b.ID) || !there && expired[s.ID] {
				continue
			}
			missing[g] = missing[g] || !there
			if there {
				continue
			}
			l.snaps = append(l.snaps, s.ID)
			if !slices.Contains(l.runs, g) {
				l.runs = append(l.runs, g)
			}
		}
		if len(l.runs) > 0 {
			slices.SortFunc(l.runs, func(a, b group) int { return cmp.Compare(a.at, b.at) })
			lacks[b.ID] = l
		}
	}
	for _, g := range slices.SortedFunc(maps.Keys(missing), func(a, b group) int { return cmp.Compare(a.at, b.at) }) {
		if missing[g] {
			break
		}
		upTo = time.Unix(g.at, 0)
	}
	return lacks, upTo, true
}

// added is, by run, what the backups to a destination added, as the
// history has it: what copying them sends, near enough.
func (r *Runner) added(destID string) map[group]int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[group]int64{}
	rows, err := r.repo.Q().BackupsAdded(context.Background(), destID)
	if err != nil {
		slog.Warn("reading the runs", "err", err)
	}
	for _, row := range rows {
		started, err := repository.ParseTime(*row.Started)
		if err != nil {
			slog.Warn("reading the runs", "err", err)
			continue
		}
		out[group{row.JobID, started.Unix()}] = row.Added
	}
	return out
}

func (r *Runner) copySpec(id, trigger string) Spec {
	c, _ := r.Jobs.Copy(id)
	return Spec{
		Kind: KindCopy, Trigger: trigger, JobID: id, JobName: c.Name,
		DestinationID: c.ToID, FromID: c.FromID, Key: "copy:" + id,
		Work: func(ctx context.Context, h *Handle) error { return r.copy(ctx, h, id) },
		valid: func() bool {
			_, ok := r.Jobs.Copy(id)
			return ok
		},
	}
}

func (r *Runner) copy(ctx context.Context, h *Handle, id string) error {
	c, _ := r.Jobs.Copy(id)
	from, err := r.Dest.Get(c.FromID)
	if err != nil {
		return err
	}
	to, err := r.Dest.Get(c.ToID)
	if err != nil {
		return err
	}
	bs := c.Carries(r.Jobs.Backups())
	var names []string
	for _, b := range bs {
		names = append(names, b.Name)
	}
	h.Update(func(x *Run) {
		x.JobName, x.DestinationID, x.DestinationName, x.FromID, x.FromName, x.Carried = c.Name, to.ID, to.Name, from.ID, from.Name, names
	})
	if err := r.Dest.CanCopy(from.ID, to.ID); err != nil {
		return End(Failed, failure(err))
	}
	fromRepo, err := r.Dest.Repo(from.ID)
	if err != nil {
		return err
	}
	toRepo, err := r.Dest.Repo(to.ID)
	if err != nil {
		return err
	}
	name := c.Name
	if name == "" {
		name = from.Name + " to " + to.Name
	}
	h.Log(fmt.Sprintf("Started %s: %s, from %s to %s", name, listWords(names), from.Name, to.Name))
	if len(bs) == 0 {
		h.Log("Nothing to copy: no backup it carries goes to " + from.Name)
		return nil
	}
	for _, end := range []dest.Destination{from, to} {
		if err := r.refresh(ctx, end.ID); err != nil {
			return r.cut(ctx, h, from, end, err)
		}
	}
	lacks, _, _ := r.lacking(c, bs)
	var steps []Step
	var todo []jobs.Backup
	total := 0
	for _, b := range bs {
		if n := len(lacks[b.ID].runs); n > 0 {
			steps = append(steps, Step{Kind: StepBackup, Name: b.ID, Label: b.Name, State: Waiting})
			todo = append(todo, b)
			total += n
		}
	}
	if total == 0 {
		h.Log(to.Name + " has every backup already")
		return nil
	}
	h.Update(func(x *Run) { x.Steps = steps })
	h.Log(fmt.Sprintf("%s lacks %s of %s", to.Name, plural(total, "backup"), listWords(names)))
	if from.Kind == dest.S3 {
		h.Log("Copying from S3 storage downloads what it sends.")
	}
	est := r.added(from.ID)
	r.mu.Lock()
	byID := map[string]restic.Snapshot{}
	for _, s := range r.snaps[from.ID].snaps {
		byID[s.ID] = s
	}
	r.mu.Unlock()
	done, copied := 0, 0
	var sent int64
	for i, b := range todo {
		h.Step(i, func(s *Step) { s.State = Running })
		n := len(lacks[b.ID].runs)
		made, err := r.Restic.Copy(ctx, fromRepo, toRepo, restic.CopyOptions{Snapshots: lacks[b.ID].snaps, Extra: c.ExtraOptions}, func(p restic.Progress) {
			h.Progress(Progress{Permille: int((float64(done) + p.Fraction*float64(n)) / float64(total) * 1000), Step: i, BackupsDone: done, BackupsTotal: total})
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch k := restic.KindOf(err); {
		case errors.Is(err, restic.ErrIncompatible):
			return End(Failed, failure(r.Dest.CanCopy(from.ID, to.ID)))
		case k == restic.Unreachable || k == restic.NoRepository || k == restic.WrongPassword:
			return r.cut(ctx, h, from, to, err)
		case err != nil:
			logTail(h, err)
			h.Step(i, func(s *Step) { s.State, s.Detail = Failed, "It couldn't be copied; the log says why." })
			done += n
			continue
		}
		got := map[group]bool{}
		for _, m := range made {
			for sid, s := range byID {
				if strings.HasPrefix(sid, m.From) {
					got[groupOf(s)] = true
				}
			}
		}
		var at time.Time
		for g := range got {
			if t := time.Unix(g.at, 0).UTC(); t.After(at) {
				at = t
			}
			sent += est[g]
		}
		h.Step(i, func(s *Step) {
			s.State = Done
			if !at.IsZero() {
				s.At = &at
			}
		})
		done += n
		copied += len(got)
	}
	if err := r.refresh(ctx, to.ID); err != nil {
		slog.Debug("listing a destination", "destination", to.ID, "err", err)
	} else {
		for _, b := range todo {
			r.keep(ctx, h, toRepo, to.ID, b.ID, c.KeepFor(b))
		}
	}
	r.Dest.Reach(from.ID, nil)
	r.Dest.Reach(to.ID, nil)
	r.figures(ctx, toRepo, to.ID, sent)
	h.Update(func(x *Run) { x.Copied, x.Sent = copied, sent })
	h.Log(fmt.Sprintf("Finished: %s copied, %s sent", plural(copied, "backup"), size(sent)))
	return nil
}

// cut ends a copy that couldn't reach end: it waits, the backups at from
// untouched, and tries again on its next run or once end can be reached.
func (r *Runner) cut(ctx context.Context, h *Handle, from, end dest.Destination, err error) error {
	logTail(h, err)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch restic.KindOf(err) {
	case restic.Unreachable, restic.NoRepository, restic.WrongPassword:
	default:
		return End(Failed, "What is at "+end.Name+" couldn't be read; the log says why.")
	}
	why := r.unreachable(end.ID, err)
	return Wait(why+" The backups on "+from.Name+" stay as they are; it tries again on its next run.", r.back(end.ID))
}

// CopyState is what a copy waits for and how far it is, for jobs.
func (r *Runner) CopyState(id string) jobs.CopyState {
	c, ok := r.Jobs.Copy(id)
	if !ok {
		return jobs.CopyState{}
	}
	var st jobs.CopyState
	lacks, upTo, listed := r.lacking(c, c.Carries(r.Jobs.Backups()))
	if listed {
		est := r.added(c.FromID)
		for _, l := range lacks {
			st.Waiting += len(l.runs)
			for _, g := range l.runs {
				st.WaitingSize += est[g]
			}
		}
		st.UpTo = upTo
	}
	r.mu.Lock()
	key := "copy:" + id
	var waiting *run
	switch {
	case r.cur != nil && r.cur.key == key:
		st.State = "copying"
	default:
		for _, x := range r.queue {
			if x.key != key {
				continue
			}
			if x.State == Queued {
				st.State = "queued"
			} else {
				waiting = x
			}
		}
	}
	last, ran := r.last(KindCopy, id)
	var detail string
	if waiting != nil {
		detail = waiting.Detail
	}
	r.mu.Unlock()
	if st.State != "" {
		return st
	}
	for _, end := range []string{c.FromID, c.ToID} {
		if d, err := r.Dest.Get(end); err == nil && d.State == dest.Away {
			st.State, st.WaitingFor = "waiting", end
			return st
		}
	}
	switch {
	case waiting != nil:
		st.State, st.Problem = "behind", detail
	case ran && last.State == Failed:
		st.State, st.Problem = "behind", last.Detail
	case c.When.Mode == jobs.ModeManual && st.Waiting > 0:
		st.State = "not_copied"
	case ran:
		st.State = "up_to_date"
	}
	return st
}
