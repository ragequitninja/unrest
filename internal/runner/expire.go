package runner

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
)

const (
	// ahead is how much later than now a backup can be dated before the clock
	// is taken to have been wrong.
	ahead = time.Hour
	// leap is a time without backups long enough that a wrong clock may have
	// made it up.
	leap = 90 * 24 * time.Hour
	// doubt is how long after one the owner is told so.
	doubt = 7 * 24 * time.Hour
)

// policy is a keep rule as restic takes it.
func policy(k jobs.Keep) restic.Keep {
	f := k.Forget()
	return restic.Keep{
		Last: f.Last, Within: f.Within, WithinWeekly: f.WithinWeekly, WithinMonthly: f.WithinMonthly, WithinYearly: f.WithinYearly,
	}
}

// ours reports whether s is of this server's backup id; another server can
// have a backup with the same id.
func (r *Runner) ours(s restic.Snapshot, backupID string) bool {
	return s.Host == r.Server && groupOf(s).backup == backupID
}

// expired are, by id, those of one backup's snaps that k lets go. Of each
// source the newest backup that has everything stays, whatever k says: one
// that couldn't read a disk would else be all that is left.
func (r *Runner) expired(snaps []restic.Snapshot, k jobs.Keep) map[string]bool {
	now := r.now()
	r.mu.Lock()
	partial := maps.Clone(r.st.Partial)
	r.mu.Unlock()
	out := map[string]bool{}
	for _, set := range bySource(snaps) {
		past, _ := pastOf(set, now)
		before, since := apart(past)
		for _, side := range [][]restic.Snapshot{before, since} {
			g, err := restic.Policy(side, policy(k), now.Add(ahead))
			if err != nil {
				slog.Warn("working out what expires", "err", err)
			}
			for _, s := range g.Remove {
				out[s.ID] = true
			}
		}
		for _, s := range slices.Backward(past) {
			if !partial[s.ID] && !partial[s.Tree] {
				delete(out, s.ID)
				break
			}
		}
	}
	return out
}

// bySource sorts snaps by their set of tags, as restic's own rules do, each
// oldest first.
func bySource(snaps []restic.Snapshot) map[string][]restic.Snapshot {
	out := map[string][]restic.Snapshot{}
	for _, s := range snaps {
		k := strings.Join(slices.Sorted(slices.Values(s.Tags)), ",")
		out[k] = append(out[k], s)
	}
	for _, set := range out {
		slices.SortStableFunc(set, func(a, b restic.Snapshot) int { return a.Time.Compare(b.Time) })
	}
	return out
}

// pastOf splits snaps, oldest first, at now. Those dated later were made while
// the clock was wrong, or it is now; they stay, and don't count as the newest.
func pastOf(snaps []restic.Snapshot, now time.Time) (past, future []restic.Snapshot) {
	i := slices.IndexFunc(snaps, func(s restic.Snapshot) bool { return s.Time.After(now.Add(ahead)) })
	if i < 0 {
		return snaps, nil
	}
	return snaps[:i], snaps[i:]
}

// apart splits snaps, oldest first, at a leap in time shortly before the
// newest. A rule counts back from the newest backup, so a clock set years
// ahead would have it let go of everything before; each side is ruled on its
// own until the new one has a history of its own.
func apart(snaps []restic.Snapshot) (before, since []restic.Snapshot) {
	for i := len(snaps) - 1; i > 0 && snaps[len(snaps)-1].Time.Sub(snaps[i].Time) < leap; i-- {
		if snaps[i].Time.Sub(snaps[i-1].Time) >= leap {
			return snaps[:i], snaps[i:]
		}
	}
	return nil, snaps
}

// clockSays is what a backup's dates at a destination say against this
// server's clock, if anything.
func (r *Runner) clockSays(destID, backupID string) string {
	snaps, _ := r.Listed(destID)
	snaps = slices.DeleteFunc(snaps, func(s restic.Snapshot) bool { return !r.ours(s, backupID) })
	slices.SortStableFunc(snaps, func(a, b restic.Snapshot) int { return a.Time.Compare(b.Time) })
	past, future := pastOf(snaps, r.now())
	const check = " This server's clock may be wrong: check its date and time."
	if len(future) > 0 && len(future) >= len(past) {
		return "Most of its backups are dated later than now." + check + " None of them are removed."
	}
	before, since := apart(past)
	if len(before) > 0 && since[len(since)-1].Time.Sub(since[0].Time) < doubt {
		return "The backup before " + dated(since[0].Time, r.loc()) + " is of " + dated(before[len(before)-1].Time, r.loc()) + "." + check + " The older ones are kept."
	}
	return ""
}

// keep applies a keep rule to a backup's runs at a destination, as just
// listed, and counts those it removed toward its next tidy-up.
func (r *Runner) keep(ctx context.Context, h *Handle, repo restic.Repo, destID, backupID string, k jobs.Keep) {
	r.mu.Lock()
	without := r.st.Without[backupID]
	r.mu.Unlock()
	if len(without) > 0 {
		b, _ := r.Jobs.Backup(backupID)
		h.Log("No older backups of " + b.Name + " are removed, as its last run was without " + listWords(without))
		return
	}
	snaps, _ := r.Listed(destID)
	snaps = slices.DeleteFunc(snaps, func(s restic.Snapshot) bool { return !r.ours(s, backupID) })
	expired := r.expired(snaps, k)
	if len(expired) == 0 {
		return
	}
	r.tune()
	if err := r.Restic.ForgetSnapshots(ctx, repo, slices.Sorted(maps.Keys(expired))); err != nil {
		h.Log("Expired backups couldn't be cleared out; the next pruning tries again.")
		logTail(h, err)
		return
	}
	gone := map[group]bool{}
	for _, s := range snaps {
		if expired[s.ID] {
			gone[groupOf(s)] = true
		}
	}
	r.mu.Lock()
	r.snaps[destID].snaps = slices.DeleteFunc(slices.Clone(r.snaps[destID].snaps), func(s restic.Snapshot) bool { return expired[s.ID] })
	r.st.Removed[destID] += len(gone)
	r.saveUpkeep()
	r.mu.Unlock()
}

// lacksSome notes that the snapshots ids don't have everything their source
// had. They go by id until settle has them by their contents, which their
// copies share.
func (r *Runner) lacksSome(ids ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		r.st.Partial[id] = true
	}
	r.saveUpkeep()
}

// settlePartial has the snapshots at a destination that lack some known by
// their contents, and those of whole not.
func (r *Runner) settlePartial(destID string, whole []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.snaps[destID]
	if l == nil {
		return
	}
	for _, s := range l.snaps {
		if r.st.Partial[s.ID] && s.Tree != "" {
			delete(r.st.Partial, s.ID)
			r.st.Partial[s.Tree] = true
		}
	}
	for _, s := range l.snaps {
		if slices.Contains(whole, s.ID) {
			delete(r.st.Partial, s.Tree)
		}
	}
	r.saveUpkeep()
}

// dropPartial forgets the marks of snapshots no destination holds any more,
// once every one of them is listed.
func (r *Runner) dropPartial() {
	ids := r.Dest.IDs()
	r.mu.Lock()
	defer r.mu.Unlock()
	there := map[string]bool{}
	for _, id := range ids {
		l := r.snaps[id]
		if l == nil {
			return
		}
		for _, s := range l.snaps {
			there[s.ID], there[s.Tree] = true, true
		}
	}
	n := len(r.st.Partial)
	maps.DeleteFunc(r.st.Partial, func(k string, _ bool) bool { return !there[k] })
	if len(r.st.Partial) < n {
		r.saveUpkeep()
	}
}
