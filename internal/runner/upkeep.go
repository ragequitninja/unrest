package runner

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/vms"
)

func (r *Runner) tidySpec(id, trigger string) Spec {
	return Spec{
		Kind: KindTidy, Trigger: trigger, DestinationID: id, Key: "tidy:" + id,
		Work:  func(ctx context.Context, h *Handle) error { return r.tidy(ctx, h, id) },
		valid: r.has(id),
	}
}

func (r *Runner) checkSpec(id, trigger string) Spec {
	return Spec{
		Kind: KindCheck, Trigger: trigger, DestinationID: id, Key: "check:" + id,
		Work:  func(ctx context.Context, h *Handle) error { return r.check(ctx, h, id) },
		valid: r.has(id),
	}
}

func (r *Runner) has(id string) func() bool {
	return func() bool {
		_, ok := r.Dest.Name(id)
		return ok
	}
}

// open is the destination an upkeep run is about, and how to reach it.
func (r *Runner) open(h *Handle, id string) (dest.Destination, restic.Repo, error) {
	d, err := r.Dest.Get(id)
	if err != nil {
		return d, restic.Repo{}, err
	}
	h.Update(func(x *Run) { x.DestinationName = d.Name })
	repo, err := r.Dest.Repo(id)
	return d, repo, err
}

// halted ends an upkeep run that restic failed: what doing it to d
// couldn't finish.
func (r *Runner) halted(ctx context.Context, h *Handle, d dest.Destination, doing string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	logTail(h, err)
	switch restic.KindOf(err) {
	case restic.Unreachable, restic.NoRepository, restic.WrongPassword:
		return End(Failed, r.unreachable(d.ID, err))
	case restic.Locked:
		return End(Failed, "Another server kept using "+d.Name+". Try again once it has finished.")
	}
	return End(Failed, doing+" "+d.Name+" didn't finish; the log says why.")
}

// tidy clears out at a destination what removed backups left and what the
// keep rules let go, then removes the data nothing uses any more: on S3
// storage only what is wholly unused when the settings say
// so, which downloads nothing.
func (r *Runner) tidy(ctx context.Context, h *Handle, id string) error {
	d, repo, err := r.open(h, id)
	if err != nil {
		return err
	}
	h.Log("Removing expired backups from " + d.Name)
	removed := 0
	r.mu.Lock()
	var tags []string
	for tag, ds := range r.st.Discard {
		if slices.Contains(ds, id) {
			tags = append(tags, tag)
		}
	}
	r.mu.Unlock()
	slices.Sort(tags)
	for _, tag := range tags {
		n, err := r.forgetAll(ctx, repo, []string{tag})
		if err != nil {
			return r.halted(ctx, h, d, "Pruning", err)
		}
		removed += n
		r.mu.Lock()
		r.st.Discard[tag] = slices.DeleteFunc(r.st.Discard[tag], func(x string) bool { return x == id })
		if len(r.st.Discard[tag]) == 0 {
			delete(r.st.Discard, tag)
		}
		r.saveUpkeep()
		r.mu.Unlock()
	}
	if err := r.refresh(ctx, id); err != nil {
		return r.halted(ctx, h, d, "Pruning", err)
	}
	backups := r.Jobs.Backups()
	for _, b := range backups {
		if b.DestinationID == id {
			r.keep(ctx, h, repo, id, b.ID, b.Keep)
		}
	}
	for _, c := range r.Jobs.Copies() {
		if c.ToID == id {
			for _, b := range c.Carries(backups) {
				r.keep(ctx, h, repo, id, b.ID, c.KeepFor(b))
			}
		}
	}
	cloud := d.Kind == dest.S3
	light := cloud && r.Settings.Get().TidyCloud == "light"
	opts := restic.PruneOptions{}
	if light {
		opts.MaxUnused = "unlimited"
	}
	r.tune()
	sum, err := r.Restic.Prune(ctx, repo, opts)
	if err != nil {
		return r.halted(ctx, h, d, "Pruning", err)
	}
	var download *int64
	if cloud {
		n := int64(0)
		if light {
			if dry, err := r.Restic.Prune(ctx, repo, restic.PruneOptions{DryRun: true}); err == nil {
				n = int64(dry.RepackBytes)
			}
		}
		download = &n
	}
	r.mu.Lock()
	removed += r.st.Removed[id]
	delete(r.st.Removed, id)
	r.saveUpkeep()
	r.mu.Unlock()
	r.dropPartial()
	held, elsewhere, listed := r.held(id)
	stored := int64(sum.RemainingBytes)
	err = r.Dest.Record(id, func(f *dest.Figures) {
		f.Stored = &stored
		if download != nil {
			f.TidyDownload = download
		}
		if listed {
			f.Held, f.HeldElsewhere = held, elsewhere
		}
	})
	if err != nil {
		slog.Warn("recording a destination's figures", "destination", id, "err", err)
	}
	r.Dest.Reach(id, nil)
	h.Update(func(x *Run) {
		x.Removed, x.Freed = removed, int64(sum.FreedBytes)
		if light {
			x.Unused = int64(sum.RemainingUnused)
		} else if cloud {
			x.Downloaded = int64(sum.RepackBytes)
		}
	})
	if light {
		h.Log(fmt.Sprintf("%s removed without downloading: %s freed, %s left unused", plural(removed, "expired backup"), size(int64(sum.FreedBytes)), size(int64(sum.RemainingUnused))))
	} else {
		h.Log(fmt.Sprintf("%s removed: %s freed", plural(removed, "expired backup"), size(int64(sum.FreedBytes))))
	}
	h.Log("Finished")
	for _, c := range r.Jobs.Copies() {
		if c.ToID == id || c.FromID == id {
			r.Jobs.Touch(jobs.KindCopy, c.ID)
		}
	}
	return nil
}

// forgetAll removes this server's snapshots with any of tags, or every one
// there when tags is empty, and counts the backups they were.
func (r *Runner) forgetAll(ctx context.Context, repo restic.Repo, tags []string) (int, error) {
	r.tune()
	snaps, err := r.Restic.Snapshots(ctx, repo, tags)
	if err != nil || len(snaps) == 0 {
		return 0, err
	}
	var ids []string
	gs := map[group]bool{}
	for _, s := range snaps {
		// Another server's backups go only with everything.
		if len(tags) > 0 && s.Host != r.Server {
			continue
		}
		ids = append(ids, s.ID)
		gs[groupOf(s)] = true
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return len(gs), r.Restic.ForgetSnapshots(ctx, repo, ids)
}

// BeforeWords begin what a check says that found only damage an earlier one had.
const BeforeWords = "The damage found before isn't repaired yet"

// check reads back the settings' share of what a destination holds and
// keeps what it found, for a repair.
func (r *Runner) check(ctx context.Context, h *Handle, id string) error {
	d, repo, err := r.open(h, id)
	if err != nil {
		return err
	}
	pct := r.Settings.Get().CheckPercent
	h.Update(func(x *Run) { x.Percent = pct })
	h.Log(fmt.Sprintf("Checking %s: reading back %d%%", d.Name, pct))
	r.tune()
	res, err := r.Restic.Check(ctx, repo, float64(pct))
	if err != nil {
		return r.halted(ctx, h, d, "Checking", err)
	}
	var read int64
	if d.Stored != nil {
		read = *d.Stored * int64(pct) / 100
	}
	before := r.unrepaired(ctx, id, repo, pct, res.BrokenPacks)
	res.BrokenPacks = append(res.BrokenPacks, before...)
	res.Errors = max(res.Errors, len(res.BrokenPacks))
	damaged := len(res.BrokenPacks) + len(res.BrokenSnapshots)
	if damaged == 0 && res.Damaged() {
		damaged = res.Errors
	}
	r.mu.Lock()
	if damaged > 0 {
		r.st.Damage[id] = res
	} else {
		delete(r.st.Damage, id)
	}
	r.saveUpkeep()
	r.mu.Unlock()
	c := &dest.Check{At: r.now().UTC(), Outcome: "ok", Percent: pct, Read: read, Damaged: damaged}
	if damaged > 0 {
		c.Outcome = "damage"
	}
	if err := r.Dest.Record(id, func(f *dest.Figures) { f.LastCheck = c }); err != nil {
		slog.Warn("recording a check", "destination", id, "err", err)
	}
	r.Dest.Reach(id, nil)
	h.Update(func(x *Run) { x.Read, x.Damaged = read, damaged })
	for _, m := range res.Messages {
		h.Log(m)
	}
	if damaged > 0 {
		r.nameDamaged(ctx, h, id, repo, res.BrokenPacks)
		say := plural(damaged, "piece") + " don't match what was written"
		if damaged == 1 {
			say = "1 piece doesn't match what was written"
		}
		if len(before) == damaged {
			h.Log("Everything read back matches, but the damage found before isn't repaired: " + say)
			return End(Failed, BeforeWords+": "+say+".")
		}
		h.Log(say)
		return End(Failed, "Damage found: "+say+".")
	}
	h.Log("Everything read back matches")
	return nil
}

// unrepaired are the pieces an earlier check found damaged, besides found, that
// a backup still uses: a check that reads a share needn't have read them again.
func (r *Runner) unrepaired(ctx context.Context, id string, repo restic.Repo, pct int, found []string) []string {
	r.mu.Lock()
	was := r.st.Damage[id].BrokenPacks
	r.mu.Unlock()
	if pct >= 100 {
		return nil
	}
	left := slices.DeleteFunc(slices.Clone(was), func(p string) bool { return slices.Contains(found, p) })
	used := func(packs []string) bool {
		ms, err := r.Restic.FindPacks(ctx, repo, packs)
		return len(ms) > 0 || err != nil && restic.KindOf(err) != restic.Failed
	}
	if len(left) == 0 || used(left) {
		return left
	}
	// find fails for all when a tidy-up has removed one.
	return slices.DeleteFunc(left, func(p string) bool { return !used([]string{p}) })
}

// nameDamaged lists in the check's details the files that use the broken
// packs. Finding them walks the folders of every backup there, which is
// worth it only once damage is found.
func (r *Runner) nameDamaged(ctx context.Context, h *Handle, id string, repo restic.Repo, packs []string) {
	ms, err := r.Restic.FindPacks(ctx, repo, packs)
	if err == nil {
		err = r.refresh(ctx, id)
	}
	if err != nil {
		slog.Debug("naming the damaged files", "destination", id, "err", err)
		return
	}
	r.mu.Lock()
	snaps := r.snaps[id].snaps
	r.mu.Unlock()
	h.Damaged(r.damagedFiles(snaps, ms)...)
}

// damagedFiles are the files of ms, each with the backup holding it and
// how many of its runs, most first.
func (r *Runner) damagedFiles(snaps []restic.Snapshot, ms []restic.Match) []DamagedFile {
	byID := map[string]restic.Snapshot{}
	for _, s := range snaps {
		byID[s.ID] = s
	}
	type file struct{ backup, path string }
	runs := map[file][]int64{}
	var order []file
	labels := map[file]string{}
	for _, m := range ms {
		s, ok := byID[m.Snapshot]
		if !ok {
			continue
		}
		g := groupOf(s)
		f := file{g.backup, m.Path}
		if _, ok := runs[f]; !ok {
			order = append(order, f)
			labels[f] = r.pathLabel(s, m.Path)
		}
		if !slices.Contains(runs[f], g.at) {
			runs[f] = append(runs[f], g.at)
		}
	}
	var out []DamagedFile
	for _, f := range order {
		ats := runs[f]
		slices.Sort(ats)
		first, last := time.Unix(ats[0], 0).UTC(), time.Unix(ats[len(ats)-1], 0).UTC()
		name := f.backup
		if b, ok := r.Jobs.Backup(f.backup); ok {
			name = b.Name
		}
		out = append(out, DamagedFile{Label: labels[f], BackupName: name, Count: len(ats), First: &first, Last: &last})
	}
	slices.SortFunc(out, func(a, b DamagedFile) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Label, b.Label), strings.Compare(a.BackupName, b.BackupName))
	})
	return out
}

// pathLabel writes out a path in a snapshot as the owner knows it: in an
// app's, after the app's name; "/" is all the snapshot holds.
func (r *Runner) pathLabel(s restic.Snapshot, p string) string {
	var head string
	for _, t := range s.Tags {
		if name, app := strings.CutPrefix(t, "app:"); app || vms.Is(t) {
			head = r.Apps.Title(name)
		} else if t == jobs.SettingsTag || t == jobs.SystemTag {
			head = settingsLabel
		}
	}
	if head == "" {
		if p == "/" && len(s.Paths) > 0 {
			p = s.Paths[0]
		}
		return r.Storage.Label(p)
	}
	for _, root := range s.Paths {
		if rel, ok := strings.CutPrefix(p, root+"/"); ok {
			return head + " › " + rel
		}
	}
	return head
}

// Damage is what the last check of a destination found wrong, for its
// repair; ok is false when it found nothing.
func (r *Runner) Damage(destID string) (restic.CheckResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.st.Damage[destID]
	return c, ok
}

// DeleteStored deletes every backup at a destination, in the queue as a
// tidy-up, for dest's removing it.
func (r *Runner) DeleteStored(ctx context.Context, destID string) error {
	if err := r.off(); err != nil {
		return err
	}
	r.mu.Lock()
	x := r.put(Spec{
		Kind: KindTidy, Trigger: TriggerUser, DestinationID: destID,
		Work:      func(ctx context.Context, h *Handle) error { return r.deleteAll(ctx, h, destID) },
		awayFails: " isn't there now, so what is stored there can't be deleted.",
	}, false, nil)
	r.mu.Unlock()
	select {
	case <-x.done:
	case <-ctx.Done():
		r.withdraw(x)
		return ctx.Err()
	}
	r.mu.Lock()
	state, detail := x.State, x.Detail
	r.mu.Unlock()
	if state != Done {
		return refuse.Unavailable(detail)
	}
	return nil
}

// withdraw stops x alone, or takes it out of the queue.
func (r *Runner) withdraw(x *run) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur == x {
		x.cancel(errByUser)
		return
	}
	if i := slices.Index(r.queue, x); i >= 0 {
		r.queue = slices.Delete(r.queue, i, i+1)
		r.drop(x)
		r.saveQueue()
	}
}

func (r *Runner) deleteAll(ctx context.Context, h *Handle, id string) error {
	d, repo, err := r.open(h, id)
	if err != nil {
		return err
	}
	h.Log("Deleting everything stored at " + d.Name)
	if err := r.refresh(ctx, id); err != nil {
		return r.halted(ctx, h, d, "Deleting what is stored at", err)
	}
	// What the owner was told goes is what goes.
	if held, elsewhere, _ := r.held(id); elsewhere > d.HeldElsewhere {
		if err := r.Dest.Record(id, func(f *dest.Figures) { f.Held, f.HeldElsewhere = held, elsewhere }); err != nil {
			h.Log(err.Error())
		}
		return End(Failed, fmt.Sprintf("Nothing was deleted: %s now holds %s that other servers made. Remove it again if they can go too.", d.Name, plural(elsewhere, "backup")))
	}
	n, err := r.forgetAll(ctx, repo, nil)
	if err != nil {
		return r.halted(ctx, h, d, "Deleting what is stored at", err)
	}
	sum, err := r.Restic.Prune(ctx, repo, restic.PruneOptions{MaxUnused: "unlimited"})
	if err != nil {
		return r.halted(ctx, h, d, "Deleting what is stored at", err)
	}
	h.Update(func(x *Run) { x.Removed, x.Freed = n, int64(sum.FreedBytes) })
	h.Log(fmt.Sprintf("Deleted %s: %s freed", plural(n, "backup"), size(int64(sum.FreedBytes))))
	if err := r.Dest.Clear(ctx, id); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h.Log(refuse.Words(err))
		return End(Failed, "What was stored at "+d.Name+" is deleted, but its folder can't be used with a new recovery key yet: "+strings.TrimSuffix(refuse.Words(err), ".")+".")
	}
	return nil
}

// Removed forgets what is kept of a destination that was removed: another
// one added later can have its id.
func (r *Runner) Removed(destID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.snaps, destID)
	delete(r.st.Removed, destID)
	delete(r.st.Damage, destID)
	delete(r.st.Mended, destID)
	delete(r.st.Rewriting, destID)
	delete(r.st.Empty, destID)
	for tag, ds := range r.st.Discard {
		if r.st.Discard[tag] = slices.DeleteFunc(ds, func(x string) bool { return x == destID }); len(r.st.Discard[tag]) == 0 {
			delete(r.st.Discard, tag)
		}
	}
	r.saveUpkeep()
}

// Discard has what a removed backup stored deleted from every destination
// at its next tidy-up.
func (r *Runner) Discard(backupID string) error {
	if err := r.off(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.st.Discard[jobs.BackupTag(backupID)] = r.Dest.IDs()
	return r.repo.SetDocument(context.Background(), repository.Upkeep, r.st)
}

// Stored reports whether a backup has stored anything at a destination:
// as the destination was last listed, else as the history has it.
func (r *Runner) Stored(backupID, destID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.snaps[destID]; l != nil {
		return slices.ContainsFunc(l.snaps, func(s restic.Snapshot) bool { return groupOf(s).backup == backupID })
	}
	stored, err := r.repo.Q().BackedUp(context.Background(), db.BackedUpParams{JobID: backupID, DestinationID: destID})
	if err != nil {
		slog.Warn("reading the runs", "err", err)
	}
	return stored
}

// LastRun is a job's newest run, going, waiting or finished, for jobs;
// nil for none.
func (r *Runner) LastRun(kind, id string) any {
	r.mu.Lock()
	defer r.mu.Unlock()
	if x, ok := r.last(kind, id); ok {
		return x
	}
	return nil
}

// Paused keeps the owner pausing backups in Activity.
func (r *Runner) Paused(at time.Time) { r.note(KindPause, at) }

// Resumed keeps the owner resuming backups in Activity.
func (r *Runner) Resumed(at time.Time) { r.note(KindResume, at) }

func (r *Runner) note(kind string, at time.Time) {
	at = at.UTC()
	x := &run{Run: Run{ID: newID(), Kind: kind, State: Done, Trigger: TriggerUser, Queued: at, Started: &at, Finished: &at}}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record(x)
	r.publishLocked(x)
}
