package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/problem"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/vms"
)

const settingsLabel = "This server's settings"

// remotes is where other servers' storage is mounted; a backup reads it
// only when a folder in it is chosen.
const remotes = "/mnt/remotes"

func (r *Runner) backupSpec(id, trigger string) Spec {
	b, _ := r.Jobs.Backup(id)
	return Spec{
		Kind: KindBackup, Trigger: trigger, JobID: id, JobName: b.Name,
		DestinationID: b.DestinationID, Key: "backup:" + id,
		Work: func(ctx context.Context, h *Handle) error { return r.backup(ctx, h, id) },
		valid: func() bool {
			b, ok := r.Jobs.Backup(id)
			return ok && b.Runs()
		},
	}
}

// source is what one restic run of a backup reads.
type source struct {
	paths []string
	tags  []string
	// app is the app it is, held as how says while it is read; live is
	// whether Docker has it.
	app, title string
	how        apps.How
	live       bool
	// leave are the folders of an app the owner left out of this backup.
	leave    []string
	settings bool
	// skip is why it isn't read, known before the run; with is the step
	// that reads it already, by its label, and withStep which that is.
	skip, with string
	withStep   int
	// leftOut are the parts of an app that can't be backed up, with why;
	// partial is whether one of them could be if Docker ran.
	leftOut []string
	partial bool
	weight  float64
	// snap is the snapshot it was backed up as.
	snap string
}

// take has s read what src brings.
func (s *source) take(src apps.Source) {
	s.title, s.paths, s.live, s.partial = src.Title, src.Paths, src.Live, src.Partial
	s.leftOut = nil
	for _, p := range src.Unreadable {
		s.leftOut = append(s.leftOut, p.Label+" isn't backed up: "+lowerFirst(p.Reason))
	}
}

// sources are a backup's steps, in turn: this server's settings, each
// app, then each folder. A folder one of those already reads isn't read
// again.
func (r *Runner) sources(b jobs.Backup) ([]Step, []source) {
	var steps []Step
	var srcs []source
	add := func(st Step, s source) {
		st.State = Waiting
		steps, srcs = append(steps, st), append(srcs, s)
	}
	if b.Settings {
		add(Step{Kind: StepSettings, Name: "settings", Label: settingsLabel},
			source{settings: true, tags: []string{"folder:" + jobs.FolderKey(boot.Root), jobs.SettingsTag}})
	}
	var seen []read
	for _, a := range b.Apps {
		s := source{tags: []string{jobs.AppTag(a.ID)}, app: a.ID, title: r.Apps.Title(a.ID), leave: a.Skip,
			how: apps.How{Mode: a.Mode, Commands: a.Commands}}
		if vms.Is(a.ID) {
			// A reader that knows no virtual machines has it as a folder.
			s.tags = append(s.tags, "folder:"+jobs.FolderKey(vms.Folder(a.ID)))
		}
		if src, err := r.Apps.Source(a.ID, a.Skip); err == nil {
			s.take(src)
		} else {
			slog.Warn("looking up what an app keeps", "app", a.ID, "err", err)
			s.skip = "It isn't on this server any more."
			if p, ok := problem.From(err); ok && p.Status != http.StatusNotFound {
				s.skip = refuse.Words(err)
			}
		}
		for _, p := range s.paths {
			rn, part := r.Storage.Resolve(p)
			seen = append(seen, read{path: p, name: rn, part: part, step: len(steps)})
		}
		add(Step{Kind: StepApp, Name: a.ID, Label: s.title, Mode: a.Mode}, s)
	}
	for _, p := range b.Folders {
		s := source{paths: []string{p}, tags: []string{"folder:" + jobs.FolderKey(p)}}
		rn, part := r.Storage.Resolve(p)
		if i := slices.IndexFunc(seen, func(o read) bool { return o.covers(p, rn) }); i >= 0 && !r.linked(p) {
			s.withStep = seen[i].step
			s.with = steps[s.withStep].Label
		}
		seen = append(seen, read{path: p, name: rn, part: part, step: len(steps)})
		add(Step{Kind: StepFolder, Name: p, Label: r.Storage.Label(p)}, s)
	}
	r.weigh(srcs)
	return steps, srcs
}

// read is a folder an earlier step reads: its path, the name its files go
// by, and whether it holds only part of them.
type read struct {
	path, name string
	part       bool
	step       int
}

// covers reports whether o has everything in the folder at p, which goes by
// name.
func (o read) covers(p, name string) bool {
	return within(p, o.path) || !o.part && within(name, o.name)
}

// weigh gives each source its share of the run's time by its size as last
// measured: those never measured count as the average, and this server's
// settings, small, as a twentieth of it.
func (r *Runner) weigh(srcs []source) {
	var sum float64
	n := 0
	for i := range srcs {
		for _, p := range srcs[i].paths {
			if b, _, _, ok := r.Storage.Size(p); ok {
				srcs[i].weight += float64(b)
			}
		}
		if srcs[i].weight > 0 {
			sum += srcs[i].weight
			n++
		}
	}
	avg := 1.0
	if n > 0 {
		avg = sum / float64(n)
	}
	for i := range srcs {
		switch {
		case srcs[i].settings:
			srcs[i].weight = avg / 20
		case srcs[i].weight == 0:
			srcs[i].weight = avg
		}
	}
}

// backing is a backup going.
type backing struct {
	r     *Runner
	h     *Handle
	b     jobs.Backup
	d     dest.Destination
	repo  restic.Repo
	srcs  []source
	when  time.Time
	total float64
	// cut is why the destination couldn't be reached; nothing more is
	// tried.
	cut    string
	wrote  bool
	stored int64
	unread int
	// whole are the snapshots made that have all of their source.
	whole   []string
	failed  []string
	warned  []string
	started []string
	// waits are the sources left until their storage or disk is back.
	waits     []string
	waitPaths []string
	waitWhy   string
	// without are the disks that weren't there for sources read without what
	// they keep.
	without []string
	// before is what the destination held when the run began.
	before []restic.Snapshot
}

func (r *Runner) backup(ctx context.Context, h *Handle, id string) error {
	b, _ := r.Jobs.Backup(id)
	d, err := r.Dest.Get(b.DestinationID)
	if err != nil {
		return err
	}
	h.Update(func(x *Run) { x.JobName, x.DestinationName = b.Name, d.Name })
	repo, err := r.Dest.Repo(d.ID)
	if err != nil {
		return err
	}
	if what := r.coming(h.x, b.Apps); what != "" {
		return Wait("Waits for "+what+" to start.", func() bool { return r.coming(h.x, b.Apps) == "" })
	}
	steps, srcs := r.sources(b)
	first := !r.Stored(b.ID, d.ID)
	h.Update(func(x *Run) { x.Steps, x.First = steps, first })
	run := h.Run()
	bk := &backing{r: r, h: h, b: b, d: d, repo: repo, srcs: srcs, when: run.Started.Truncate(time.Second)}
	var listed time.Time
	if bk.before, listed = r.Listed(d.ID); listed.IsZero() {
		// It was away, or didn't answer, when the daemon started.
		if bk.before, err = r.List(ctx, d.ID); err != nil {
			slog.Debug("listing a destination", "destination", d.ID, "err", err)
		}
	}
	for _, s := range srcs {
		bk.total += s.weight
	}
	h.Log(fmt.Sprintf("Started %s, to %s", b.Name, d.Name))
	for k := range srcs {
		if ctx.Err() != nil || bk.cut != "" {
			break
		}
		bk.source(ctx, k)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if bk.wrote {
		r.Dest.Reach(d.ID, nil)
		if err := r.refresh(ctx, d.ID); err != nil {
			slog.Debug("listing a destination", "destination", d.ID, "err", err)
		} else {
			r.settlePartial(d.ID, bk.whole)
			bk.missed()
			r.keep(ctx, h, repo, d.ID, b.ID, b.Keep)
		}
		if say := r.clockSays(d.ID, b.ID); say != "" {
			h.Log(say)
			bk.warned = append(bk.warned, say)
		}
		r.figures(ctx, repo, d.ID, bk.stored)
		for _, c := range r.Jobs.Copies() {
			if len(c.Carries([]jobs.Backup{b})) > 0 {
				r.Jobs.Touch(jobs.KindCopy, c.ID)
			}
		}
	}
	return bk.end(run)
}

// source reads source k, an app while it is held.
func (bk *backing) source(ctx context.Context, k int) {
	bk.again(k)
	if !bk.ready(k) {
		return
	}
	s := bk.srcs[k]
	if s.app == "" {
		bk.read(ctx, k, false)
		return
	}
	if s.how.Mode == jobs.ModeKeep || !s.live {
		bk.hold(ctx, k, false)
		return
	}
	// Nothing is kept stopped while another server uses the destination: it
	// is stopped once that has finished, and started again meanwhile when one
	// comes in between.
	for range lockTries {
		if err := bk.r.Restic.Free(ctx, bk.repo); err != nil {
			bk.broke(ctx, k, err)
			return
		}
		if !bk.hold(ctx, k, true) {
			return
		}
	}
	bk.broke(ctx, k, &restic.Error{Op: "backup", Kind: restic.Locked})
}

// lockTries is how often a backup stops an app only to find that another
// server has begun to use the destination.
const lockTries = 5

// hold reads the app source k is while it is held, and says whether, for one
// it stops, the destination was locked.
func (bk *backing) hold(ctx context.Context, k int, stops bool) (locked bool) {
	s, h := bk.srcs[k], bk.h
	out := &lineWriter{h: h, prefix: s.title + ": "}
	if stops && s.how.Mode == jobs.ModeStop {
		h.Holding(s.app)
	}
	// A virtual machine says itself what is done to it.
	tell := stops && !vms.Is(s.app)
	holdErr, startErr := bk.r.Apps.Hold(ctx, s.app, s.how, out, func(ctx context.Context) error {
		if tell {
			h.Log(s.title + ": stopped for its backup")
		}
		locked = bk.read(ctx, k, stops)
		return nil
	})
	out.flush()
	var not *apps.NotRead
	switch {
	case errors.As(holdErr, &not):
		h.Log(holdErr.Error())
		bk.failed = append(bk.failed, s.title)
		bk.fail(k, not.Why+". Its older backups are kept.")
	case errors.Is(holdErr, apps.ErrNoAnswer):
		h.Log(holdErr.Error())
		h.Step(k, func(st *Step) { st.State, st.Detail = Skipped, "Docker didn't answer. Its older backups are kept." })
	case holdErr != nil && !errors.Is(holdErr, context.Canceled):
		h.Log(holdErr.Error())
		bk.lacks(k)
		bk.warn(k, firstClause(holdErr))
		bk.warned = append(bk.warned, firstClause(holdErr))
	}
	switch {
	case errors.Is(startErr, apps.ErrStays):
		h.Log(s.title + ": " + startErr.Error())
	case startErr != nil:
		h.Log(startErr.Error())
		bk.warn(k, firstClause(startErr))
		bk.started = append(bk.started, apps.Told(startErr))
	case tell:
		h.Log(s.title + ": started again")
	}
	return locked
}

// again asks what app source k reads once more, now that its turn has
// come: a long run may have planned it hours ago, and its mounts may have
// changed since.
func (bk *backing) again(k int) {
	s := &bk.srcs[k]
	if s.app == "" || s.skip != "" {
		return
	}
	if src, err := bk.r.Apps.Source(s.app, s.leave); err == nil {
		s.take(src)
	}
}

// ready says whether source k can be read now, and if not marks it
// skipped with why.
func (bk *backing) ready(k int) bool {
	s := bk.srcs[k]
	if s.with != "" {
		state, detail := Done, "Backed up with "+s.with+"."
		if o := bk.h.x.Steps[s.withStep].State; o == Failed || o == Skipped {
			state, detail = o, "It is backed up with "+s.with+"."
		}
		bk.h.Step(k, func(st *Step) { st.State, st.Detail = state, detail })
		return false
	}
	why, wait := s.skip, false
	if why == "" {
		why, wait = bk.r.absent(s.paths, bk.h.x.Steps[k].Kind == StepFolder)
	}
	if why == "" {
		why = bk.r.refused(s)
	}
	if why == "" {
		return true
	}
	if wait {
		bk.waits = append(bk.waits, bk.h.x.Steps[k].Label)
		bk.waitPaths = append(bk.waitPaths, s.paths...)
		bk.waitWhy = why
	}
	bk.h.Step(k, func(st *Step) { st.State, st.Detail = Skipped, why })
	return false
}

// absent is why paths can't be read now, and whether they can later. A
// folder that isn't there at all is gone; an app's missing folder is
// restic's to report.
func (r *Runner) absent(paths []string, folder bool) (why string, wait bool) {
	for _, p := range paths {
		if !r.Storage.Available(p) {
			return "Its disk isn't mounted.", true
		}
		if _, err := os.Stat(r.Host.Path(p)); folder && err != nil && !r.linked(p) {
			return "It isn't there any more.", false
		}
	}
	return "", false
}

// linked reports whether p itself is a link, of which restic would store the
// link and nothing it leads to.
func (r *Runner) linked(p string) bool {
	fi, err := os.Lstat(r.Host.Path(p))
	return err == nil && fi.Mode().Type() == os.ModeSymlink
}

// around is the one of paths whose files the link p is among, if any. restic
// can't be shown the folder behind p without hiding p's neighbours.
func (r *Runner) around(p string, paths []string) string {
	dir, err := filepath.EvalSymlinks(r.Host.Path(path.Dir(p)))
	if err != nil {
		return ""
	}
	for _, q := range paths {
		if root, err := filepath.EvalSymlinks(r.Host.Path(q)); err == nil && within(dir, root) {
			return q
		}
	}
	return ""
}

// refused is why one of s's paths isn't to be read: it was moved since it was
// chosen, and a link to where no backup reads, or to nothing, is in its place.
// None of them is read then, so that their older backups stay: one without that
// folder would in time be all that is kept.
func (r *Runner) refused(s source) string {
	allowed := r.Storage.Allowed
	if s.app != "" {
		allowed = r.Storage.AllowedPart
	}
	for _, p := range s.paths {
		label, linked := r.Storage.Label(p), r.linked(p)
		if linked {
			if _, err := os.Stat(r.Host.Path(p)); err != nil {
				return label + " is a link that leads to nothing. Its older backups are kept."
			}
		}
		if within(p, folders.Mnt) {
			if err := allowed(p); err != nil {
				return refuse.Words(err) + " Its older backups are kept."
			}
		}
		if linked && r.Storage.Reading(p).Behind == "" {
			return label + " is a link to somewhere no backup reads. Its older backups are kept."
		}
	}
	return ""
}

// fullRead reports whether source k is due to be read in full: what
// is read through shfs is told by its size and date alone in between, which a
// change that keeps both gets past.
func (bk *backing) fullRead(k int) bool {
	r := bk.r
	every := r.Settings.Get().FullRead
	if every == "never" {
		return false
	}
	r.mu.Lock()
	last := r.st.Read[bk.b.ID][bk.srcs[k].tags[0]]
	r.mu.Unlock()
	last, now := last.In(r.loc()), bk.when.In(r.loc())
	if every == "weekly" {
		ly, lw := last.ISOWeek()
		y, w := now.ISOWeek()
		return ly != y || lw != w
	}
	return last.Year() != now.Year() || last.Month() != now.Month()
}

// readFully notes that source k has been.
func (bk *backing) readFully(k int) {
	r := bk.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st.Read[bk.b.ID] == nil {
		r.st.Read[bk.b.ID] = map[string]time.Time{}
	}
	r.st.Read[bk.b.ID][bk.srcs[k].tags[0]] = bk.when.UTC()
	r.saveUpkeep()
}

// read backs up source k. With noWait it leaves it, and says so, when another
// server is using the destination.
func (bk *backing) read(ctx context.Context, k int, noWait bool) (locked bool) {
	r, h, s := bk.r, bk.h, bk.srcs[k]
	label := h.x.Steps[k].Label
	if !s.settings {
		// An app can take a while to stop.
		if why := r.refused(s); why != "" {
			h.Step(k, func(st *Step) { st.State, st.Detail = Skipped, why })
			return false
		}
	}
	paths, exclude := s.paths, []string{}
	// links are those among paths read as no more than that.
	var links []string
	// broken says which of the settings can't be read.
	var broken []string
	opts := restic.BackupOptions{Tags: append([]string{jobs.BackupTag(bk.b.ID)}, s.tags...), Host: r.Server, Time: bk.when, NoWait: noWait, Extra: bk.b.ExtraOptions}
	if s.settings {
		t, err := r.System.Source()
		if err != nil {
			h.Log(refuse.Words(err))
			detail := "They couldn't be read; the log says why."
			if _, ok := problem.From(err); ok {
				detail = refuse.Words(err)
			}
			bk.failed = append(bk.failed, label)
			bk.fail(k, detail)
			return false
		}
		paths, opts.Behind, broken = bk.settled(t.Paths)
		bk.warned = append(bk.warned, broken...)
		for _, p := range t.Exclude {
			exclude = append(exclude, escape(p))
		}
	} else {
		exclude = anchor(paths, slices.Concat(bk.b.Exclude, r.never(paths)))
		for _, p := range paths {
			rd := r.Storage.Reading(p)
			opts.IgnoreInode = opts.IgnoreInode || rd.Fuse
			if q := r.around(p, paths); rd.Behind != "" && q != "" {
				bk.warned = append(bk.warned, fmt.Sprintf("%s is a link inside %s, so what it leads to isn't backed up. Choose the folder it leads to as well.", r.Storage.Label(p), r.Storage.Label(q)))
				links = append(links, p)
				continue
			}
			if rd.Behind != "" {
				if opts.Behind == nil {
					opts.Behind = map[string]string{}
				}
				opts.Behind[p] = rd.Behind
			}
		}
	}
	opts.Excludes = exclude
	var without []string
	if !s.settings {
		without = bk.absentDisks(k)
	}
	full := opts.IgnoreInode && bk.fullRead(k)
	if opts.Force = full && !h.x.First; opts.Force {
		h.Update(func(x *Run) { x.FullRead = true })
		h.Log(label + ": reading every file in full")
	}
	h.Reading(s.paths...)
	h.Step(k, func(st *Step) { st.State = Running })
	start := r.now()
	before := 0.0
	for _, x := range bk.srcs[:k] {
		before += x.weight
	}
	progress := func(p restic.Progress) {
		pr := Progress{
			Permille: int((before + p.Fraction*s.weight) / bk.total * 1000), Step: k,
			FilesDone: int64(p.FilesDone), FilesTotal: int64(p.FilesTotal),
			BytesDone: int64(p.BytesDone), BytesTotal: int64(p.BytesTotal), SecondsLeft: int(p.SecondsLeft),
		}
		if el := r.now().Sub(start).Seconds(); el >= 1 {
			pr.Speed = int64(float64(p.BytesDone) / el)
		}
		if len(p.Current) > 0 {
			pr.Reading = bk.label(s, paths, p.Current[0])
		}
		h.Progress(pr)
	}
	sum, err := r.Restic.Backup(ctx, bk.repo, paths, opts, progress)
	if ctx.Err() != nil {
		return false
	}
	kind := restic.KindOf(err)
	switch {
	case kind == restic.Locked && noWait:
		h.Log(label + ": another server began to use " + bk.d.Name)
		return true
	case err == nil || kind == restic.Incomplete && sum.SnapshotID != "":
		bk.wrote = true
		bk.made(k, sum.SnapshotID)
		if sum.UnreadableCount > 0 || err != nil || s.partial {
			bk.lacks(k)
		}
		bk.stored += int64(sum.DataStored)
		if full {
			bk.readFully(k)
		}
		st := Step{State: Done}
		var notes []string
		if sum.UnreadableCount > 0 {
			st.State = Warnings
			notes = append(notes, plural(sum.UnreadableCount, "file")+" couldn't be read.")
			bk.unread += sum.UnreadableCount
			var files []UnreadableFile
			for _, f := range sum.Unreadable {
				fl := bk.label(s, paths, f.Path)
				files = append(files, UnreadableFile{Path: f.Path, Label: fl, Reason: unreadable(f.Message)})
				h.Log("Couldn't read " + fl)
			}
			h.Unreadable(files...)
		}
		if err != nil && sum.UnreadableCount == 0 {
			st.State = Warnings
			bk.warned = append(bk.warned, label+" may not have been backed up whole; the log says why.")
			logTail(h, err)
		}
		if len(links) > 0 {
			st.State = Warnings
		}
		if len(broken) > 0 {
			st.State = Warnings
			notes = append(notes, broken...)
			bk.lacks(k)
		}
		if s.partial {
			st.State = Warnings
			bk.warned = append(bk.warned, label+" wasn't backed up whole, as Docker isn't running.")
		}
		if len(without) > 0 {
			st.State = Warnings
			notes = append(notes, listWords(without)+" couldn't be mounted, so what is on it isn't in this backup.")
			bk.lacks(k)
		} else if say := bk.shrunk(k, opts.Tags, sum.TotalFiles); say != "" {
			st.State = Warnings
			notes = append(notes, say)
			bk.warned = append(bk.warned, label+": "+say)
			bk.lacks(k)
		}
		if !s.settings {
			for _, x := range r.inside(s.paths, r.Storage.Others()) {
				notes = append(notes, r.Storage.Label(x)+" is other storage mounted inside it and isn't backed up; choose it as a folder of its own to have it backed up.")
			}
		}
		notes = append(notes, s.leftOut...)
		h.Step(k, func(x *Step) {
			x.State, x.Detail = st.State, strings.Join(notes, " ")
			x.Added, x.FilesNew, x.FilesChanged = int64(sum.DataStored), int64(sum.FilesNew), int64(sum.FilesChanged)
		})
		h.Update(func(x *Run) {
			x.Added += int64(sum.DataStored)
			x.FilesNew += int64(sum.FilesNew)
			x.FilesChanged += int64(sum.FilesChanged)
			x.Unreadable += sum.UnreadableCount
		})
		h.Log(fmt.Sprintf("%s: %s looked at, %s new", label, plural(int(sum.TotalFiles), "file"), size(int64(sum.DataStored))))
		if h.x.Steps[k].Kind == StepFolder {
			r.Storage.Record(s.paths[0], int64(sum.TotalBytes), int64(sum.TotalFiles), r.now())
		}
	default:
		bk.broke(ctx, k, err)
	}
	return false
}

// broke ends source k with why it couldn't be backed up.
func (bk *backing) broke(ctx context.Context, k int, err error) {
	if ctx.Err() != nil {
		return
	}
	logTail(bk.h, err)
	switch restic.KindOf(err) {
	case restic.Unreachable, restic.NoRepository, restic.WrongPassword:
		bk.cut = bk.r.unreachable(bk.d.ID, err)
		bk.r.mu.Lock()
		bk.h.x.unreachable = true
		bk.r.mu.Unlock()
		bk.fail(k, bk.cut)
	case restic.Locked:
		bk.cut = "Another server kept using " + bk.d.Name + ", so not everything could be backed up."
		bk.fail(k, "Another server kept using "+bk.d.Name+".")
	default:
		bk.failed = append(bk.failed, bk.h.x.Steps[k].Label)
		bk.fail(k, "It couldn't be backed up; the log says why.")
	}
}

// settled are the settings' paths that can be read, and the folders behind
// those that are links. A link to a file, or to nothing, is left out and told of.
func (bk *backing) settled(all []string) (paths []string, behind map[string]string, broken []string) {
	host := bk.r.Host
	for _, p := range all {
		if !bk.r.linked(p) {
			paths = append(paths, p)
			continue
		}
		to, err := filepath.EvalSymlinks(host.Path(p))
		if fi, serr := os.Stat(host.Path(p)); err != nil || serr != nil || !fi.IsDir() {
			broken = append(broken, p+" wasn't backed up with this server's settings: it is a link that can't be followed.")
			continue
		}
		if behind == nil {
			behind = map[string]string{}
		}
		paths, behind[p] = append(paths, p), to
	}
	return paths, behind, broken
}

// made notes the snapshot source k was backed up as.
func (bk *backing) made(k int, id string) {
	bk.srcs[k].snap = id
	bk.whole = append(bk.whole, id)
}

// lacks notes that source k's snapshot, if it made one, isn't all of it.
func (bk *backing) lacks(k int) {
	id := bk.srcs[k].snap
	if i := slices.Index(bk.whole, id); i >= 0 {
		bk.whole = slices.Delete(bk.whole, i, i+1)
		bk.r.lacksSome(id)
	}
}

// absentDisks are the disks and pools source k may be partly on that aren't
// there. With none, it notes the pools that keep it, to miss them by.
func (bk *backing) absentDisks(k int) []string {
	r, s := bk.r, bk.srcs[k]
	r.mu.Lock()
	had := r.st.Pools[bk.b.ID][s.tags[0]]
	r.mu.Unlock()
	var without, pools []string
	for _, p := range s.paths {
		without = append(without, r.Storage.Without(p, had)...)
		pools = append(pools, r.Storage.Pools(p)...)
	}
	slices.Sort(without)
	if without = slices.Compact(without); len(without) > 0 {
		bk.without = append(bk.without, without...)
		return without
	}
	slices.Sort(pools)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st.Pools[bk.b.ID] == nil {
		r.st.Pools[bk.b.ID] = map[string][]string{}
	}
	r.st.Pools[bk.b.ID][s.tags[0]] = slices.Compact(pools)
	r.saveUpkeep()
	return nil
}

// missed keeps which disks the run was without, for expiry to wait for them.
// A run that didn't get to every source doesn't tell that they are back.
func (bk *backing) missed() {
	slices.Sort(bk.without)
	bk.without = slices.Compact(bk.without)
	r := bk.r
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case len(bk.without) > 0:
		r.st.Without[bk.b.ID] = bk.without
	case bk.cut == "" && len(bk.failed) == 0 && len(bk.waits) == 0:
		delete(r.st.Without, bk.b.ID)
	}
	r.saveUpkeep()
}

// few is how many files a source has to lose at once to be told of.
const few = 100

// shrunk is what to say when source k has far fewer files than the last time,
// which a disk that was emptied or a folder that wasn't mounted looks like.
func (bk *backing) shrunk(k int, tags []string, files uint64) string {
	var last restic.Snapshot
	for _, s := range bk.before {
		if s.Host == bk.r.Server && slices.Equal(slices.Sorted(slices.Values(s.Tags)), slices.Sorted(slices.Values(tags))) && s.Time.After(last.Time) {
			last = s
		}
	}
	if last.Files == 0 || files > 0 && (last.Files < files+few || files*2 >= last.Files) {
		return ""
	}
	return fmt.Sprintf("It has %s, where the backup before had %s. If they weren't removed on purpose, check its disks; the older backups still have them.",
		plural(int(files), "file"), plural(int(last.Files), "file"))
}

func (bk *backing) fail(k int, detail string) {
	bk.h.Step(k, func(x *Step) { x.State, x.Detail = Failed, detail })
}

// warn has step k end with warnings at worst, saying why.
func (bk *backing) warn(k int, detail string) {
	bk.h.Step(k, func(x *Step) {
		if x.State == Done || x.State == Running {
			x.State = Warnings
		}
		x.Detail = strings.TrimSpace(detail + " " + x.Detail)
	})
}

// label writes out a path a source read, as the owner knows it.
func (bk *backing) label(s source, paths []string, p string) string {
	if !s.settings {
		return bk.r.Storage.Label(p)
	}
	for _, root := range paths {
		if rel, ok := strings.CutPrefix(p, root+"/"); ok {
			return settingsLabel + " › " + rel
		}
	}
	return settingsLabel
}

// end says how the backup went: what failed first, then what waits, then
// what couldn't be read. Sources left for their disk run again
// when it is back, when the owner asked or missed runs are run.
func (bk *backing) end(run Run) error {
	r, h := bk.r, bk.h
	say := slices.Clone(bk.started)
	if bk.cut != "" {
		say = append(say, bk.cut)
	}
	if len(bk.failed) > 0 {
		say = append(say, listWords(bk.failed)+" couldn't be backed up; the log says why.")
	}
	if len(bk.without) > 0 {
		say = append(say, listWords(bk.without)+" couldn't be mounted, so what is on it isn't in this backup. No older backups are removed until it is back.")
	}
	say = append(say, bk.warned...)
	steps := h.Run().Steps
	for k, s := range steps {
		if s.State == Skipped && bk.srcs[k].with == "" && !slices.Contains(bk.waits, s.Label) {
			why := s.Detail
			// It may begin with a folder's name.
			if strings.HasPrefix(why, "It ") || strings.HasPrefix(why, "Its ") {
				why = lowerFirst(why)
			}
			say = append(say, s.Label+" was left out: "+why)
		}
	}
	ran := slices.ContainsFunc(steps, func(s Step) bool { return s.State != Skipped && s.State != Waiting })
	allowed := r.wanted(h.x)
	if len(bk.waits) > 0 && bk.cut == "" {
		why := strings.ToLower(strings.TrimSuffix(bk.waitWhy, "."))
		ready := func() bool { return r.Storage.There(bk.waitPaths) }
		if !ran {
			if allowed {
				return &Ended{State: Waiting, Detail: "Waits: " + why + ".", ready: ready, parts: bk.waits}
			}
			return End(Stopped, "Didn't run: "+why+".")
		}
		say = append(say, WaitWords(bk.waits, "Waits: "+why+"."))
		if allowed {
			r.mu.Lock()
			r.put(r.backupSpec(bk.b.ID, run.Trigger), true, &Ended{State: Waiting, Detail: "Waits: " + why + ".", ready: ready, parts: bk.waits})
			r.mu.Unlock()
		}
	}
	if bk.unread > 0 {
		say = append(say, plural(bk.unread, "file")+" couldn't be read.")
	}
	h.Log(fmt.Sprintf("Finished: %s changed, %s new", plural(int(h.Run().FilesChanged), "file"), size(h.Run().Added)))
	state := worst(steps)
	if !ran {
		state = Failed
		say = append(say, "Nothing could be backed up; its parts say why.")
	}
	if state == Done && len(bk.warned) > 0 {
		state = Warnings
	}
	if state == Done {
		return nil
	}
	return End(state, strings.Join(say, " "))
}

// WaitWords is what a run says of the parts it left waiting for their disk, and
// waits what the run that waits for them does.
func WaitWords(parts []string, waits string) string {
	verb := " wait"
	if len(parts) == 1 {
		verb = " waits"
	}
	return listWords(parts) + verb + strings.TrimPrefix(waits, "Waits")
}

// never are what no backup of paths walks into, as restic's exclusions:
// what Storage never has read, other servers' storage, and snapshot folders,
// by every name paths know them by.
func (r *Runner) never(paths []string) []string {
	out := []string{".zfs", ".snapshots"}
	for _, x := range r.inside(paths, append(r.Storage.Never(), remotes)) {
		out = append(out, escape(x))
	}
	return out
}

// inside are those of these that are in one of paths, by every name it knows
// them by. A folder chosen inside one is read on purpose.
func (r *Runner) inside(paths, these []string) []string {
	var out []string
	for _, p := range paths {
		rp, _ := r.Storage.Resolve(p)
		for _, n := range these {
			n = path.Clean(n)
			if within(p, n) {
				continue
			}
			rn, _ := r.Storage.Resolve(n)
			for _, x := range []string{n, rn} {
				switch {
				case within(x, p):
					out = append(out, x)
				case within(x, rp):
					out = append(out, p+strings.TrimPrefix(x, rp))
				}
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// within reports whether p is dir or below it.
func within(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// anchor has the name patterns in exclude match only below paths. restic
// matches them anywhere in a path, so "cache" would leave out all of
// /mnt/cache/appdata. One of several names, such as Downloads/incomplete, can
// start with the folder's own.
func anchor(paths, exclude []string) []string {
	var out []string
	for _, e := range exclude {
		name, not := strings.CutPrefix(e, "!")
		if path.IsAbs(name) {
			out = append(out, e)
			continue
		}
		name = strings.TrimPrefix(path.Clean(name), "**/")
		for _, p := range paths {
			if strings.Contains(name, "/") {
				p = path.Dir(p)
			}
			a := escape(strings.TrimSuffix(p, "/")) + "/**/" + name
			if not {
				a = "!" + a
			}
			out = append(out, a)
		}
	}
	return out
}

// escape makes a path match only itself as a restic pattern.
func escape(p string) string {
	var b strings.Builder
	for _, c := range p {
		if strings.ContainsRune(`*?[]\`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// unreachable records that a destination couldn't be reached, and says
// so.
func (r *Runner) unreachable(id string, err error) string {
	r.Dest.Reach(id, err)
	name, _ := r.Dest.Name(id)
	if why := r.Dest.Why(id); why != "" {
		return "Couldn't connect to " + name + ": " + why + "."
	}
	return "Couldn't connect to " + name + "."
}

// logTail puts what restic last said in the log.
func logTail(h *Handle, err error) {
	var e *restic.Error
	if !errors.As(err, &e) {
		h.Log(refuse.Words(err))
		return
	}
	for _, l := range strings.Split(e.Stderr, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			h.Log(l)
		}
	}
}

// lineWriter puts an app's own command's output in the log, a line at a
// time.
type lineWriter struct {
	h      *Handle
	prefix string
	buf    []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		w.line(w.buf[:i])
		w.buf = w.buf[i+1:]
	}
}

func (w *lineWriter) flush() {
	w.line(w.buf)
	w.buf = nil
}

func (w *lineWriter) line(b []byte) {
	if s := strings.TrimSpace(string(b)); s != "" {
		w.h.Log(w.prefix + s)
	}
}
