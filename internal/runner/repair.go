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
	"github.com/ragequitninja/unrest/internal/restic"
)

// maxLost bounds the lines a repair logs for what one backup lost.
const maxLost = 20

func (r *Runner) repairSpec(id, from string, dropEmpty bool) Spec {
	key := "repair:" + id + ":" + from
	if dropEmpty {
		key += ":empty"
	}
	return Spec{
		Kind: KindRepair, Trigger: TriggerUser, DestinationID: id, FromID: from,
		Key:   key,
		Work:  func(ctx context.Context, h *Handle) error { return r.repair(ctx, h, id, from, dropEmpty) },
		valid: func() bool { return r.has(id)() && (from == "" || r.has(from)()) },
	}
}

// Repair queues the repair of what the last check of a destination found
// damaged: with from, the backups the damage touched are copied back whole
// from that destination; without, the damaged files are dropped from them.
// Backups nothing can be read of go only with dropEmpty.
func (r *Runner) Repair(destID, fromID string, dropEmpty bool) (Run, error) {
	if err := r.off(); err != nil {
		return Run{}, err
	}
	if _, err := r.Dest.Repo(destID); err != nil {
		return Run{}, err
	}
	r.mu.Lock()
	_, damaged := r.st.Damage[destID]
	_, mending := r.st.Mended[destID]
	r.mu.Unlock()
	if !damaged && !mending {
		name, _ := r.Dest.Name(destID)
		return Run{}, refuse.Conflict("No check of " + name + " has found damage, so there is nothing to repair.")
	}
	if fromID != "" {
		if fromID == destID {
			return Run{}, refuse.Invalid("A destination can't be repaired from itself.")
		}
		if _, err := r.Dest.Repo(fromID); err != nil {
			return Run{}, err
		}
		if err := r.Dest.CanCopy(fromID, destID); err != nil {
			return Run{}, err
		}
	}
	return r.enqueue(r.repairSpec(destID, fromID, dropEmpty), false), nil
}

// RepairFrom is the destination a repair of destID is best taken from:
// one at the other end of a copy and not damaged itself, there now, a
// disk first since reading one costs nothing; "" when there is none.
func (r *Runner) RepairFrom(destID string) string {
	best, score := "", 0
	for _, c := range r.Jobs.Copies() {
		other := c.FromID
		switch destID {
		case c.ToID:
		case c.FromID:
			other = c.ToID
		default:
			continue
		}
		d, err := r.Dest.Get(other)
		damaged := d.LastCheck != nil && d.LastCheck.Outcome == "damage"
		if err != nil || d.KeySaved == nil || damaged || r.Dest.CanCopy(other, destID) != nil {
			continue
		}
		s := 1
		if d.State != dest.Away && d.State != dest.Unreachable {
			s += 2
		}
		if d.Kind == dest.Disk {
			s++
		}
		if s > score {
			best, score = other, s
		}
	}
	return best
}

// mend is one backup run a repair touched: the snapshots of its sources
// that lost data.
type mend struct {
	g    group
	name string
	reps []restic.Repaired
}

// repair removes the damaged pieces, which rewrites the snapshots using
// them without what was lost. With from, each that from holds whole is
// copied back and the rewritten one removed; the rest stay as rewritten.
// A check follows, reading back the share the settings say.
func (r *Runner) repair(ctx context.Context, h *Handle, id, from string, dropEmpty bool) error {
	d, repo, err := r.open(h, id)
	if err != nil {
		return err
	}
	var src dest.Destination
	var srcRepo restic.Repo
	if from != "" {
		if src, err = r.Dest.Get(from); err != nil {
			return err
		}
		if srcRepo, err = r.Dest.Repo(from); err != nil {
			return err
		}
		h.Log("Repairing " + d.Name + " from " + src.Name)
	} else {
		h.Log("Repairing " + d.Name + " by dropping what is damaged")
	}
	r.mu.Lock()
	c, damaged := r.st.Damage[id]
	reps, mending := r.st.Mended[id]
	mending = mending && !r.st.Rewriting[id]
	r.mu.Unlock()
	if !damaged && !mending {
		h.Log("Nothing to repair: no check has found damage since the last repair")
		return nil
	}
	var there []restic.Snapshot
	if from != "" {
		r.tune()
		if there, err = r.Restic.Snapshots(ctx, srcRepo, nil); err != nil {
			return r.halted(ctx, h, src, "Reading the backups at", err)
		}
	}
	// The pieces are removed once, and what that rewrote is kept until it
	// is replaced, so a repair stopped half way carries on from there.
	if !mending {
		if reps, err = r.rewrite(ctx, h, d, repo, c, there, dropEmpty); err != nil {
			return err
		}
	}

	ms := r.mends(reps)
	steps := make([]Step, len(ms))
	for i, m := range ms {
		steps[i] = Step{Kind: StepBackup, Name: m.g.backup, Label: m.name, State: Waiting}
		if !m.at().IsZero() {
			at := m.at()
			steps[i].At = &at
		}
	}
	h.Update(func(x *Run) { x.Steps = steps })
	whole := map[string]bool{}
	var lost []restic.Repaired
	for i, m := range ms {
		h.Step(i, func(s *Step) { s.State = Running })
		left := m.reps
		if from != "" {
			if left, err = r.copyBack(ctx, h, i, len(ms), srcRepo, repo, there, m.reps); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				logTail(h, err)
				return End(Failed, "Copying back from "+src.Name+" stopped; the log says why. Repairing again carries on from here.")
			}
			for _, rep := range m.reps {
				whole[rep.Old.ID] = !slices.ContainsFunc(left, func(l restic.Repaired) bool { return l.Old.ID == rep.Old.ID })
			}
			r.mu.Lock()
			r.st.Mended[id] = slices.DeleteFunc(slices.Clone(reps), func(rep restic.Repaired) bool { return whole[rep.Old.ID] })
			r.saveUpkeep()
			r.mu.Unlock()
		}
		what := m.name
		if !m.at().IsZero() {
			what += " of " + dated(m.at(), r.loc())
		}
		switch {
		case from == "":
			h.Log(what + ": dropped what was damaged")
			h.Step(i, func(s *Step) { s.State, s.Detail = Done, "What was damaged is dropped." })
		case len(left) == 0:
			h.Log("Got back " + what + " whole from " + src.Name)
			h.Step(i, func(s *Step) { s.State = Done })
		default:
			h.Log(what + " isn't whole on " + src.Name + ", so it is kept without what was damaged")
			h.Step(i, func(s *Step) {
				s.State, s.Detail = Warnings, "It isn't whole on "+src.Name+", so it is kept without what was damaged."
			})
		}
		r.logLost(h, left)
		lost = append(lost, left...)
	}
	h.Damaged(r.lostFiles(lost)...)

	r.mu.Lock()
	for _, rep := range lost {
		if rep.New != "" {
			r.st.Partial[rep.New] = true
		}
	}
	delete(r.st.Damage, id)
	delete(r.st.Mended, id)
	delete(r.st.Empty, id)
	r.saveUpkeep()
	r.mu.Unlock()
	back := len(ms) - len(r.mends(lost))
	h.Update(func(x *Run) { x.Copied = back })
	r.settled(ctx, id)
	if err := r.check(ctx, h, id); err != nil {
		return err
	}
	kept := len(ms) - back
	switch {
	case len(ms) == 0:
		h.Log("Finished: nothing was lost")
	case from == "":
		h.Log("Finished: what was damaged is dropped, and everything else can be restored")
	case kept == 0:
		h.Log("Finished: the damaged backups are whole again")
	default:
		h.Log(fmt.Sprintf("Finished: %d of %s are whole again", back, plural(len(ms), "damaged backup")))
		say := plural(kept, "backup") + " aren't whole on " + src.Name + ", so they are kept without what was damaged."
		if kept == 1 {
			say = "1 backup isn't whole on " + src.Name + ", so it is kept without what was damaged."
		}
		return End(Warnings, say)
	}
	return nil
}

// rewrite takes what is damaged out of a destination: it writes the index
// again, removes the damaged pieces, and rewrites the backups that used them
// without what was lost, which it returns. The index goes first, as with a
// piece of it lost every backup looks damaged. there is what the originals
// come from.
func (r *Runner) rewrite(ctx context.Context, h *Handle, d dest.Destination, repo restic.Repo, c restic.CheckResult, there []restic.Snapshot, dropEmpty bool) ([]restic.Repaired, error) {
	r.tune()
	h.Log("Writing the list of what is stored again")
	err := r.Restic.RepairIndex(ctx, repo)
	var now restic.CheckResult
	if err == nil {
		now, err = r.Restic.Check(ctx, repo, 0)
	}
	if err == nil {
		packs := slices.Concat(c.BrokenPacks, now.BrokenPacks)
		slices.Sort(packs)
		if packs = slices.Compact(packs); len(packs) > 0 {
			h.Log("Removing " + plural(len(packs), "damaged piece"))
			err = r.Restic.RepairPacks(ctx, repo, packs)
		}
	}
	var reps []restic.Repaired
	if err == nil {
		reps, err = r.Restic.RepairSnapshots(ctx, repo, now.BrokenSnapshots, true)
	}
	if err != nil {
		return nil, r.halted(ctx, h, d, "Repairing", err)
	}
	reps = r.known(d.ID, reps)
	if n := len(r.mends(reps)); n > 0 {
		h.Log(plural(n, "backup") + " would lose files")
	}
	if err := r.tooMuch(ctx, h, d, repo, reps, there, dropEmpty); err != nil {
		return nil, err
	}
	// Kept before anything is rewritten: rewritten backups read back whole,
	// and nothing else would tell that they aren't.
	r.mu.Lock()
	for _, was := range r.st.Mended[d.ID] {
		if !slices.ContainsFunc(reps, func(rep restic.Repaired) bool { return rep.Old.ID == was.Old.ID }) {
			reps = append(reps, was)
		}
	}
	r.st.Mended[d.ID], r.st.Rewriting[d.ID] = reps, true
	r.saveUpkeep()
	r.mu.Unlock()
	if len(reps) > 0 {
		if _, err = r.Restic.RepairSnapshots(ctx, repo, now.BrokenSnapshots, false); err != nil {
			return nil, r.halted(ctx, h, d, "Repairing", err)
		}
		after, err := r.Restic.Snapshots(ctx, repo, nil)
		if err != nil {
			return nil, r.halted(ctx, h, d, "Repairing", err)
		}
		for i := range reps {
			for _, s := range after {
				if s.ID != reps[i].Old.ID && s.SameAs(reps[i].Old) {
					reps[i].New = s.ID
				}
			}
		}
	}
	r.mu.Lock()
	r.st.Mended[d.ID] = reps
	delete(r.st.Rewriting, d.ID)
	r.saveUpkeep()
	r.mu.Unlock()
	return reps, nil
}

// tooMuch stops a repair that would remove backups: those nothing can be read
// of unless dropEmpty, and never all there are of a source. Those that there
// holds are copied back.
func (r *Runner) tooMuch(ctx context.Context, h *Handle, d dest.Destination, repo restic.Repo, reps []restic.Repaired, there []restic.Snapshot, dropEmpty bool) error {
	gone := map[string]bool{}
	var empty []restic.Repaired
	for _, rep := range reps {
		if rep.Gone && !slices.ContainsFunc(there, rep.Old.SameAs) {
			gone[rep.Old.ID] = true
			empty = append(empty, rep)
		}
	}
	ms := r.mends(empty)
	r.mu.Lock()
	delete(r.st.Empty, d.ID)
	r.saveUpkeep()
	l := r.snaps[d.ID]
	r.mu.Unlock()
	if len(ms) == 0 {
		return nil
	}
	var snaps []restic.Snapshot
	if l != nil {
		snaps = l.snaps
	}
	if now, err := r.Restic.Snapshots(ctx, repo, nil); err == nil {
		snaps = now
	}
	// left is whether a source, of one server, keeps a backup.
	left := map[string]bool{}
	source := func(s restic.Snapshot) string {
		return s.Host + " " + strings.Join(slices.Sorted(slices.Values(s.Tags)), ",")
	}
	for _, s := range snaps {
		left[source(s)] = left[source(s)] || !gone[s.ID]
	}
	for _, m := range ms {
		for _, rep := range m.reps {
			if !rep.Old.Time.IsZero() && !left[source(rep.Old)] {
				h.Log("Nothing can be read of any backup of " + r.pathLabel(rep.Old, "/"))
				return End(Failed, "Stopped before removing any backup: nothing can be read of any backup of "+r.pathLabel(rep.Old, "/")+
					" at "+d.Name+", so repairing it would leave none. Back it up there again, then repair.")
			}
		}
		if !m.at().IsZero() {
			h.Log("Nothing can be read of " + m.name + " of " + dated(m.at(), r.loc()))
		}
	}
	if dropEmpty {
		return nil
	}
	// Only now, as the owner is offered to have them removed.
	r.mu.Lock()
	r.st.Empty[d.ID] = len(ms)
	r.saveUpkeep()
	r.mu.Unlock()
	say := "nothing can be read of " + plural(len(ms), "backup") + ", which repairing would remove."
	return End(Failed, "Stopped before removing any backup: "+say+" Repair again and choose to remove them to go on.")
}

func (m mend) at() time.Time {
	if m.reps[0].Old.Time.IsZero() {
		return time.Time{}
	}
	return time.Unix(m.g.at, 0).UTC()
}

// copyBack copies to to what there holds of the snapshots reps rewrote,
// removes the rewritten ones, and returns the reps it couldn't replace.
func (r *Runner) copyBack(ctx context.Context, h *Handle, step, steps int, from, to restic.Repo, there []restic.Snapshot, reps []restic.Repaired) ([]restic.Repaired, error) {
	of := map[string]restic.Repaired{}
	var ids []string
	for _, rep := range reps {
		if i := slices.IndexFunc(there, func(s restic.Snapshot) bool { return s.SameAs(rep.Old) }); i >= 0 {
			ids = append(ids, there[i].ID)
			of[there[i].ID] = rep
		}
	}
	if len(ids) == 0 {
		return reps, nil
	}
	r.tune()
	// One copied back before a repair was stopped isn't copied again.
	here, err := r.Restic.Snapshots(ctx, to, nil)
	if err != nil {
		return reps, err
	}
	made, err := r.Restic.Copy(ctx, from, to, restic.CopyOptions{Snapshots: ids}, func(p restic.Progress) {
		h.Progress(Progress{Permille: int((float64(step) + p.Fraction) / float64(steps) * 1000), Step: step, BackupsDone: step, BackupsTotal: steps})
	})
	if err != nil {
		return reps, err
	}
	got := map[string]bool{}
	var rewritten []string
	for sid, rep := range of {
		if !slices.ContainsFunc(made, func(c restic.Copied) bool { return strings.HasPrefix(sid, c.From) }) &&
			!slices.ContainsFunc(here, func(s restic.Snapshot) bool { return s.SameAs(rep.Old) && s.ID != rep.New && s.Tree == rep.Old.Tree }) {
			continue
		}
		got[rep.Old.ID] = true
		if rep.New != "" {
			rewritten = append(rewritten, rep.New)
		}
	}
	if len(rewritten) > 0 {
		if err := r.Restic.ForgetSnapshots(ctx, to, rewritten); err != nil {
			return reps, err
		}
	}
	return slices.DeleteFunc(slices.Clone(reps), func(rep restic.Repaired) bool { return got[rep.Old.ID] }), nil
}

// known fills in from the last listing the snapshots restic named only by
// id, as one whose file couldn't be read.
func (r *Runner) known(id string, reps []restic.Repaired) []restic.Repaired {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]restic.Repaired{}, reps...)
	l := r.snaps[id]
	for i := range out {
		if l == nil || !out[i].Old.Time.IsZero() {
			continue
		}
		if j := slices.IndexFunc(l.snaps, func(s restic.Snapshot) bool { return strings.HasPrefix(s.ID, out[i].Old.ID) }); j >= 0 {
			out[i].Old = l.snaps[j]
		}
	}
	return out
}

// mends groups reps by the backup run they are of, oldest first.
func (r *Runner) mends(reps []restic.Repaired) []mend {
	var out []mend
	for _, rep := range reps {
		g := groupOf(rep.Old)
		i := slices.IndexFunc(out, func(m mend) bool { return m.g == g })
		if i < 0 {
			name := "A backup that couldn't be read"
			if !rep.Old.Time.IsZero() {
				name = g.backup
				if b, ok := r.Jobs.Backup(g.backup); ok {
					name = b.Name
				}
			}
			i = len(out)
			out = append(out, mend{g: g, name: name})
		}
		out[i].reps = append(out[i].reps, rep)
	}
	slices.SortStableFunc(out, func(a, b mend) int { return cmp.Or(cmp.Compare(a.g.at, b.g.at), strings.Compare(a.name, b.name)) })
	return out
}

// logLost says in the log what reps lost, a line a file or folder.
func (r *Runner) logLost(h *Handle, reps []restic.Repaired) {
	var lines []string
	for _, rep := range reps {
		if slices.Contains(rep.Dirs, "/") {
			what := "It"
			if len(rep.Old.Paths) > 0 {
				what = r.pathLabel(rep.Old, "/")
			}
			lines = append(lines, what+" couldn't be read at all, so it was removed")
			continue
		}
		for _, p := range rep.Dirs {
			lines = append(lines, "Lost what was in "+r.pathLabel(rep.Old, p))
		}
		for _, p := range rep.Files {
			lines = append(lines, "Lost part of "+r.pathLabel(rep.Old, p))
		}
	}
	for i, l := range lines {
		if i == maxLost {
			h.Log(fmt.Sprintf("And %d more", len(lines)-i))
			return
		}
		h.Log(l)
	}
}

// lostFiles are what reps lost, as a check's damaged files are listed.
func (r *Runner) lostFiles(reps []restic.Repaired) []DamagedFile {
	var snaps []restic.Snapshot
	var ms []restic.Match
	for _, rep := range reps {
		if rep.Old.Time.IsZero() {
			continue
		}
		snaps = append(snaps, rep.Old)
		for _, p := range slices.Concat(rep.Files, rep.Dirs) {
			ms = append(ms, restic.Match{Snapshot: rep.Old.ID, Node: restic.Node{Path: p}})
		}
	}
	return r.damagedFiles(snaps, ms)
}

// settled records what a destination holds after a repair, and has the
// copies to and from it looked at again.
func (r *Runner) settled(ctx context.Context, id string) {
	r.Dest.Reach(id, nil)
	if err := r.refresh(ctx, id); err != nil {
		slog.Debug("listing a destination", "destination", id, "err", err)
	}
	if held, elsewhere, ok := r.held(id); ok {
		if err := r.Dest.Record(id, func(f *dest.Figures) { f.Held, f.HeldElsewhere = held, elsewhere }); err != nil {
			slog.Warn("recording a destination's figures", "destination", id, "err", err)
		}
	}
	for _, c := range r.Jobs.Copies() {
		if c.ToID == id || c.FromID == id {
			r.Jobs.Touch(jobs.KindCopy, c.ID)
		}
	}
}
