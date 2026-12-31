package runner

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
	"github.com/ragequitninja/unrest/internal/restic"
)

// The history keeps a year of runs, up to maxRuns, which hourly backups
// with a copy after each reach in about three months. Details go sooner.
const (
	keepRuns  = 366 * 24 * time.Hour
	maxRuns   = 5000
	keepNotes = 90 * 24 * time.Hour
	maxNotes  = 500
)

// entry is a run as the queue and the history keep it.
type entry struct {
	Run
	Key         string `json:"key,omitempty"`
	Again       bool   `json:"again,omitempty"`
	Unreachable bool   `json:"unreachable,omitempty"`
	Unfinished  string `json:"unfinished,omitempty"`
}

// upkeep is what the runner keeps besides the runs.
type upkeep struct {
	// Since is, by job, the time its schedule is counted from, and the
	// schedule it was counted for.
	Since map[string]since `json:"since"`
	// Removed counts the backups cleared out at each destination since its
	// last tidy-up.
	Removed map[string]int `json:"removed"`
	// Discard has, by backup tag, the destinations it is still to be
	// deleted from.
	Discard map[string][]string `json:"discard"`
	// Damage is the last check's finding at each destination that has
	// damage, for its repair.
	Damage map[string]restic.CheckResult `json:"damage"`
	// Mended has, by destination, the snapshots a repair rewrote without
	// their damaged data and hasn't yet replaced with whole copies.
	Mended map[string][]restic.Repaired `json:"mended,omitempty"`
	// Rewriting has the destinations whose Mended is what a repair set out to
	// rewrite and may not have.
	Rewriting map[string]bool `json:"rewriting,omitempty"`
	// Empty counts, by destination, the backups a repair stopped over, as
	// nothing can be read of them.
	Empty map[string]int `json:"empty,omitempty"`
	// Partial are the snapshots that lack some of what their source had, by id
	// or by Tree.
	Partial map[string]bool `json:"partial,omitempty"`
	// Without has, by backup, the disks its last run was without.
	Without map[string][]string `json:"without,omitempty"`
	// Pools are, by backup and source, those that kept part of it when it was
	// last read with every disk there.
	Pools map[string]map[string][]string `json:"pools,omitempty"`
	// Read is when each source of a backup was last read in full.
	Read map[string]map[string]time.Time `json:"read,omitempty"`
}

type since struct {
	At time.Time `json:"at"`
	Of string    `json:"of"`
}

type queueFileData struct {
	Running *entry            `json:"running,omitempty"`
	Queue   []*entry          `json:"queue"`
	Holders map[string]string `json:"holders,omitempty"`
}

func (r *Runner) load() error {
	ctx := context.Background()
	if _, err := r.repo.Document(ctx, repository.Upkeep, &r.st); err != nil {
		return fmt.Errorf("reading the schedule: %w", err)
	}
	if r.st.Since == nil {
		r.st.Since = map[string]since{}
	}
	if r.st.Removed == nil {
		r.st.Removed = map[string]int{}
	}
	if r.st.Discard == nil {
		r.st.Discard = map[string][]string{}
	}
	if r.st.Damage == nil {
		r.st.Damage = map[string]restic.CheckResult{}
	}
	if r.st.Mended == nil {
		r.st.Mended = map[string][]restic.Repaired{}
	}
	if r.st.Rewriting == nil {
		r.st.Rewriting = map[string]bool{}
	}
	if r.st.Empty == nil {
		r.st.Empty = map[string]int{}
	}
	if r.st.Partial == nil {
		r.st.Partial = map[string]bool{}
	}
	if r.st.Without == nil {
		r.st.Without = map[string][]string{}
	}
	if r.st.Pools == nil {
		r.st.Pools = map[string]map[string][]string{}
	}
	if r.st.Read == nil {
		r.st.Read = map[string]map[string]time.Time{}
	}
	if _, err := r.repo.Document(ctx, repository.Queue, &r.left); err != nil {
		return fmt.Errorf("reading the queue: %w", err)
	}
	if r.holders = r.left.Holders; r.holders == nil {
		r.holders = map[string]string{}
	}
	return nil
}

// restore puts back the queue the last start left: the run that was going
// is recorded as stopped and queued again first, those queued and waiting
// are queued to be looked at again, and those submitted by others, which
// can't be rebuilt, are recorded as not run.
func (r *Runner) restore() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now().UTC()
	q := r.left
	r.left = queueFileData{}
	for _, e := range q.Queue {
		sp, ok := r.respec(e.Kind, e.Key, e.Trigger)
		if !ok {
			x := &run{Run: e.Run}
			x.State, x.Detail, x.Finished = Stopped, "Not run: the plugin or the array was stopped first.", &now
			r.record(x)
			continue
		}
		x := &run{Run: e.Run, key: e.Key, again: e.Again, work: sp.Work, valid: sp.valid, done: make(chan struct{})}
		x.State, x.Detail, x.Steps, x.Started = Queued, "", nil, nil
		r.queue = append(r.queue, x)
	}
	if e := q.Running; e != nil {
		x := &run{Run: e.Run, key: e.Key, again: e.Again}
		x.State, x.Detail, x.Progress, x.Finished = Stopped, strings.TrimSpace("Stopped: the server or the plugin stopped while it ran. "+e.Unfinished), nil, &now
		for i := range x.Steps {
			if st := x.Steps[i].State; st == Waiting || st == Running {
				x.Steps[i].State = Skipped
			}
		}
		r.record(x)
		if !x.again {
			if y := r.first(x, TriggerMissed); y != nil {
				y.again = true
			}
		}
	}
	r.saveQueue()
}

// saveQueue writes the run going and the queue; r.mu is held.
func (r *Runner) saveQueue() {
	q := queueFileData{Queue: []*entry{}, Holders: r.holders}
	if r.cur != nil {
		e := r.entry(r.cur)
		e.Progress = nil
		q.Running = e
	}
	for _, x := range r.queue {
		q.Queue = append(q.Queue, r.entry(x))
	}
	if err := r.repo.SetDocument(context.Background(), repository.Queue, q); err != nil {
		slog.Warn("saving the queue", "err", err)
	}
}

func (r *Runner) entry(x *run) *entry {
	return &entry{Run: x.Run.clone(), Key: x.key, Again: x.again, Unreachable: x.unreachable, Unfinished: x.unfinished}
}

func (r *Runner) saveUpkeep() {
	if err := r.repo.SetDocument(context.Background(), repository.Upkeep, r.st); err != nil {
		slog.Warn("saving the schedule", "err", err)
	}
}

// record adds a finished run to the history, with its details, and keeps
// the history within its bounds; r.mu is held.
func (r *Runner) record(x *run) {
	e := r.entry(x)
	e.Progress = nil
	ctx := context.Background()
	now := r.now()
	err := r.repo.InTx(ctx, func(tx *repository.Repository) error {
		q := tx.Q()
		if err := insert(ctx, q, e, x.notes); err != nil {
			return err
		}
		return errors.Join(
			q.DeleteRunsBefore(ctx, repository.Time(now.Add(-keepRuns))),
			q.DeleteRunsBeyond(ctx, maxRuns),
			q.DeleteRunDetailsBefore(ctx, repository.Time(now.Add(-keepNotes))),
			q.DeleteRunDetailsBeyond(ctx, maxNotes),
		)
	})
	if err != nil {
		slog.Warn("saving a run", "run", x.ID, "err", err)
	}
}

func insert(ctx context.Context, q *db.Queries, e *entry, n notes) error {
	if err := q.InsertRun(ctx, toRow(e)); err != nil {
		return err
	}
	if len(n.Log)+len(n.UnreadableFiles)+len(n.DamagedFiles) == 0 {
		return nil
	}
	return q.InsertRunDetails(ctx, db.InsertRunDetailsParams{
		RunID: e.ID, UnreadableFiles: repository.JSON(n.UnreadableFiles),
		DamagedFiles: repository.JSON(n.DamagedFiles), Log: repository.JSON(n.Log),
	})
}

// Amend adds detail to what a finished run says, and ends it as state
// instead when that is given.
func (r *Runner) Amend(id, state, detail string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.finished(id)
	if !ok {
		return
	}
	e, err := fromRow(row)
	if err == nil {
		x := &run{Run: e.Run}
		x.State, x.Detail = cmp.Or(state, x.State), strings.TrimSpace(x.Detail+" "+detail)
		if err = r.repo.Q().AmendRun(context.Background(), db.AmendRunParams{ID: id, State: x.State, Detail: x.Detail}); err == nil {
			r.publishLocked(x)
			r.touch(x)
		}
	}
	if err != nil {
		slog.Warn("saving a run", "run", id, "err", err)
	}
}

// Settled has the run that left an app stopped say why the app couldn't be
// started again since, if it couldn't.
func (r *Runner) Settled(app string, start error) {
	r.mu.Lock()
	id := r.holders[app]
	r.mu.Unlock()
	if start != nil {
		r.Amend(id, "", apps.Told(start))
	}
}

// Seed gives an empty history runs, in the order they finished.
func Seed(ctx context.Context, repo *repository.Repository, runs []Details) error {
	return repo.InTx(ctx, func(tx *repository.Repository) error {
		for _, d := range runs {
			if err := insert(ctx, tx.Q(), &entry{Run: d.Run}, d.notes); err != nil {
				return err
			}
		}
		return nil
	})
}

// when is the time a run is listed at: when it started, or was queued.
func when(r Run) time.Time {
	if r.Started != nil {
		return *r.Started
	}
	return r.Queued
}

// Query picks runs for Activity: Kind all, backups, copies, upkeep or
// restores; Job a backup's or copy's id; Before the Next of an earlier
// page.
type Query struct {
	Kind   string
	Job    string
	Before string
	Limit  int
}

// Page is the contract's ActivityPage.
type Page struct {
	Runs []Run  `json:"runs"`
	Next string `json:"next,omitempty"`
}

var activityKinds = map[string][]string{
	"backups":  {KindBackup},
	"copies":   {KindCopy},
	"upkeep":   {KindTidy, KindCheck, KindRepair},
	"restores": {KindRestore},
}

// Activity lists runs newest first: those going and waiting, then the
// finished.
func (r *Runner) Activity(q Query) (Page, error) {
	kinds, ok := activityKinds[q.Kind]
	if !ok && q.Kind != "" && q.Kind != "all" {
		return Page{}, refuse.Invalid("kind is all, backups, copies, upkeep or restores.")
	}
	if q.Limit == 0 {
		q.Limit = 25
	}
	if q.Limit < 1 || q.Limit > 100 {
		return Page{}, refuse.Invalid("limit is from 1 to 100.")
	}
	var at time.Time
	var after string
	if q.Before != "" {
		ns, id, ok := strings.Cut(q.Before, "_")
		n, err := strconv.ParseInt(ns, 10, 64)
		if !ok || err != nil {
			return Page{}, refuse.Invalid("before is the next of an earlier answer.")
		}
		at, after = time.Unix(0, n), id
	}
	order := func(a, b Run) int {
		return cmp.Or(when(b).Compare(when(a)), strings.Compare(b.ID, a.ID))
	}
	wanted := func(x Run) bool {
		return (kinds == nil || slices.Contains(kinds, x.Kind)) && (q.Job == "" || x.JobID == q.Job) &&
			(q.Before == "" || order(Run{ID: after, Queued: at}, x) < 0)
	}
	var all []Run
	r.mu.Lock()
	if r.cur != nil && wanted(r.cur.Run) {
		all = append(all, r.cur.Run.clone())
	}
	for _, x := range r.queue {
		if x.State == Waiting && wanted(x.Run) {
			all = append(all, x.Run.clone())
		}
	}
	args := db.ListRunsParams{JobID: q.Job, BeforeID: after, Max: int64(q.Limit) + 1}
	if kinds != nil {
		args.Kinds = repository.JSON(kinds)
	}
	if q.Before != "" {
		args.BeforeAt = repository.Time(at)
	}
	rows, err := r.repo.Q().ListRuns(context.Background(), args)
	r.mu.Unlock()
	if err != nil {
		return Page{}, fmt.Errorf("reading the runs: %w", err)
	}
	for _, row := range rows {
		e, err := fromRow(row)
		if err != nil {
			return Page{}, err
		}
		all = append(all, e.Run)
	}
	slices.SortFunc(all, order)
	p := Page{Runs: all}
	if len(all) > q.Limit {
		p.Runs = all[:q.Limit]
		last := p.Runs[q.Limit-1]
		p.Next = strconv.FormatInt(when(last).UnixNano(), 10) + "_" + last.ID
	}
	if p.Runs == nil {
		p.Runs = []Run{}
	}
	return p, nil
}

// finished is the run with id in the history, ok false when it isn't
// there; r.mu is held.
func (r *Runner) finished(id string) (db.Run, bool) {
	row, err := r.repo.Q().GetRun(context.Background(), id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("reading a run", "run", id, "err", err)
	}
	return row, err == nil
}

// Details returns a run, finished or not, with its details.
func (r *Runner) Details(id string) (Details, error) {
	ctx := context.Background()
	r.mu.Lock()
	for _, x := range append([]*run{r.cur}, r.queue...) {
		if x != nil && x.ID == id {
			d := Details{Run: x.Run.clone(), notes: x.notes.clone()}
			r.mu.Unlock()
			return d, nil
		}
	}
	row, ok := r.finished(id)
	if !ok {
		r.mu.Unlock()
		return Details{}, refuse.Missing("There is no run " + id + ".")
	}
	e, err := fromRow(row)
	if err != nil {
		r.mu.Unlock()
		return Details{}, err
	}
	_, damaged := r.st.Damage[e.DestinationID]
	if damaged = damaged && e.Kind == KindCheck && e.Damaged > 0; damaged {
		again, err := r.repo.Q().CheckedSince(ctx, db.CheckedSinceParams{DestinationID: e.DestinationID, Seq: row.Seq})
		if err != nil {
			slog.Warn("reading the runs", "err", err)
		}
		damaged = !again
	}
	var n notes
	dr, err := r.repo.Q().GetRunDetails(ctx, id)
	r.mu.Unlock()
	switch {
	case err == nil:
		err = errors.Join(json.Unmarshal([]byte(dr.UnreadableFiles), &n.UnreadableFiles),
			json.Unmarshal([]byte(dr.DamagedFiles), &n.DamagedFiles), json.Unmarshal([]byte(dr.Log), &n.Log))
		if err != nil {
			slog.Warn("reading a run's details", "run", id, "err", err)
		}
	case !errors.Is(err, sql.ErrNoRows):
		slog.Warn("reading a run's details", "run", id, "err", err)
	}
	d := Details{Run: e.Run, notes: n.clone()}
	if damaged {
		d.RepairFrom = r.RepairFrom(e.DestinationID)
		r.mu.Lock()
		d.RepairEmpty = r.st.Empty[e.DestinationID]
		r.mu.Unlock()
	}
	return d, nil
}

// last is the newest run of a job, going, waiting or finished; r.mu is
// held.
func (r *Runner) last(kind, id string) (Run, bool) {
	if r.cur != nil && r.cur.Kind == kind && r.cur.JobID == id {
		return r.cur.Run.clone(), true
	}
	for _, x := range r.queue {
		if x.State == Waiting && x.Kind == kind && x.JobID == id {
			return x.Run.clone(), true
		}
	}
	if e, ok := r.lastFinished(kind, id); ok {
		return e.Run, true
	}
	return Run{}, false
}

// lastFinished is the newest run of a job in the history; r.mu is held.
func (r *Runner) lastFinished(kind, id string) (*entry, bool) {
	row, err := r.repo.Q().LastRun(context.Background(), db.LastRunParams{Kind: kind, JobID: id})
	if err == nil {
		var e *entry
		if e, err = fromRow(row); err == nil {
			return e, true
		}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("reading the runs", "err", err)
	}
	return nil, false
}
