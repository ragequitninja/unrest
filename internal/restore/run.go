package restore

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/problem"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/vms"
)

// What to do with a file that is there and different.
const (
	KeepBoth = "keep_both"
	Replace  = "replace"
	Skip     = "skip"
)

// FilesInput is the contract's FilesRestore.
type FilesInput struct {
	DestinationID string   `json:"destination_id"`
	Snapshot      string   `json:"snapshot"`
	Paths         []string `json:"paths"`
	// Folder is where they go; empty for where they were.
	Folder   string `json:"folder"`
	Existing string `json:"existing"`
}

// defines reports whether p is what the plugin wrote down of an app or a
// virtual machine for its backup.
func defines(p string) bool { return within(p, apps.Definitions) || within(p, vms.Definitions) }

// AppInput is the contract's AppRestore.
type AppInput struct {
	DestinationID string `json:"destination_id"`
	Snapshot      string `json:"snapshot"`
	App           string `json:"app"`
	// Folder is where its files go, with Docker and libvirt left alone; empty
	// for back where they were.
	Folder string `json:"folder"`
	// Accept is the owner's word for what the app asks for in that backup and
	// doesn't have here.
	Accept bool `json:"accept"`
}

// aside is what an app's folder is renamed to before it is put back.
const aside = ".before-restore"

// handle is how a restore's work reports; *runner.Handle is one.
type handle interface {
	Holding(app string)
	Reading(paths ...string)
	Unfinished(text string)
	Log(text string)
	Progress(p runner.Progress)
	Update(f func(*runner.Run))
}

type work func(ctx context.Context, h handle) error

func (r *Restorer) submit(sp runner.Spec, w work, err error) (runner.Run, error) {
	if err != nil {
		return runner.Run{}, err
	}
	sp.Work = func(ctx context.Context, h *runner.Handle) error { return w(ctx, h) }
	return r.o.Runs.Submit(sp)
}

// RestoreFiles queues putting files and folders back as they were on a
// date: where they were, or into folder, each keeping its folders below
// the one they were in.
func (r *Restorer) RestoreFiles(ctx context.Context, in FilesInput) (runner.Run, error) {
	return r.submit(r.files(ctx, in))
}

func (r *Restorer) files(ctx context.Context, in FilesInput) (runner.Spec, work, error) {
	switch in.Existing {
	case KeepBoth, Replace, Skip:
	default:
		return runner.Spec{}, nil, refuse.Invalid("Choose what happens to what is there: keep both, replace or skip.")
	}
	a, err := r.find(ctx, in.DestinationID, in.Snapshot)
	if err != nil {
		return runner.Spec{}, nil, err
	}
	backup, src := tagged(a.snap)
	if kind := kindOf(src); in.Folder == "" && (kind == KindSettings || kind == KindSystem) {
		if in.Existing != Replace {
			return runner.Spec{}, nil, refuse.Invalid("Settings go back over what is there. Choose to replace it.")
		}
		return r.settings(ctx, SettingsInput{DestinationID: in.DestinationID, Snapshot: in.Snapshot, Paths: in.Paths})
	}
	ps, err := items(a.snap, in.Paths)
	if err != nil {
		return runner.Spec{}, nil, err
	}
	info := runner.RestoreInfo{SnapshotTime: a.snap.Time.UTC(), Existing: in.Existing}
	for _, p := range ps {
		n, ok, err := r.node(ctx, a, p)
		if err != nil {
			return runner.Spec{}, nil, err
		}
		if !ok {
			return runner.Spec{}, nil, refuse.Missing(r.o.Folders.Label(p) + " wasn't there on that date.")
		}
		kind := "file"
		if n.Type == "dir" {
			kind = "folder"
		}
		info.Items = append(info.Items, r.o.Folders.Label(p))
		info.ItemKinds = append(info.ItemKinds, kind)
	}
	var plan []part
	if in.Folder == "" {
		plan = r.inPlace(ps)
		if err := r.owners(ps, func(p string) bool { return within(p, volumes) }); err != nil {
			return runner.Spec{}, nil, err
		}
	} else {
		f := path.Clean(in.Folder)
		if err := r.folder(f); err != nil {
			return runner.Spec{}, nil, err
		}
		plan = into(ps, f)
		info.To = r.o.Folders.Label(f)
	}
	if err := r.writable(plan); err != nil {
		return runner.Spec{}, nil, err
	}
	sp := runner.Spec{
		Kind: runner.KindRestore, Trigger: runner.TriggerUser,
		JobID: backup, JobName: r.backupName(a.snap), DestinationID: a.d.ID, Restore: &info,
	}
	return sp, func(ctx context.Context, h handle) error {
		if err := r.ready(h, plan); err != nil {
			return err
		}
		var held []string
		if in.Folder == "" {
			held = r.keepers(ps)
		} else if err := r.makeFor(h, path.Clean(in.Folder), false); err != nil {
			return err
		}
		return r.whileStopped(ctx, h, held, func(ctx context.Context) error {
			return r.putFiles(ctx, h, a, plan, in.Existing, cmp.Or(info.To, few(info.Items)))
		})
	}, nil
}

// few names no more than three of items.
func few(items []string) string {
	if len(items) > 3 {
		items = append(slices.Clone(items[:3]), "more")
	}
	return listWords(items)
}

// putFiles is put for the owner's own files, which nothing puts back as they
// were when it is cut short: what was left half written in where is told of,
// and put right the next time.
func (r *Restorer) putFiles(ctx context.Context, h handle, a found, plan []part, existing, where string) error {
	rec := half{Snapshot: a.snap.ID, Replaced: existing == Replace}
	h.Update(func(x *runner.Run) { rec.RunID = x.ID })
	for _, pt := range plan {
		rec.Paths = append(rec.Paths, pt.writes()...)
	}
	left := "Files being put back in " + where + " may be incomplete. Restore them again to finish."
	err := r.put(ctx, h, a, plan, existing, func() {
		rec.From = time.Now()
		r.writing(rec)
		h.Unfinished(left)
	})
	if rec.From.IsZero() {
		return err
	}
	var short *partial
	r.wrote(rec, (err == nil || ended(err, runner.Warnings)) && !errors.As(err, &short))
	if ctx.Err() == nil {
		h.Unfinished("")
	}
	if e := (*runner.Ended)(nil); errors.As(err, &e) && e.State == runner.Failed {
		return runner.End(runner.Failed, e.Detail+" "+left)
	}
	return err
}

// RestoreApp queues putting an app back as it was on a date: it is
// stopped, its folders set aside as <folder>.before-restore, its folders,
// volumes and template put back, and its container made again and started.
func (r *Restorer) RestoreApp(ctx context.Context, in AppInput) (runner.Run, error) {
	return r.submit(r.appRun(ctx, in))
}

func (r *Restorer) appRun(ctx context.Context, in AppInput) (runner.Spec, work, error) {
	a, err := r.find(ctx, in.DestinationID, in.Snapshot)
	if err != nil {
		return runner.Spec{}, nil, err
	}
	backup, src := tagged(a.snap)
	if in.App == "" || src != jobs.AppTag(in.App) {
		return runner.Spec{}, nil, refuse.Missing("There is no such app in that backup.")
	}
	title := r.o.Apps.Title(in.App)
	if in.Folder != "" {
		sp, w, err := r.files(ctx, FilesInput{DestinationID: in.DestinationID, Snapshot: in.Snapshot, Paths: a.snap.Paths, Folder: in.Folder, Existing: KeepBoth})
		if err == nil {
			sp.Restore.Items, sp.Restore.ItemKinds = []string{title}, []string{"app"}
		}
		return sp, w, err
	}
	if err := r.host(in.App, title); err != nil {
		return runner.Spec{}, nil, err
	}
	if !remakes(a.snap, in.App) {
		return runner.Spec{}, nil, refuse.Conflict("That backup doesn't say how to make " + title + " again. Restore its files into a folder instead.")
	}
	vm := vms.Is(in.App)
	var data, onBoot []string
	for _, p := range a.snap.Paths {
		switch {
		case p != path.Clean(p):
			return runner.Spec{}, nil, refuse.Conflict("That backup names a folder in a way no backup does, so nothing of it is put back.")
		case defines(p):
		case within(p, boot.Root):
			// The rest of the boot device runs as root when the server starts.
			if vm || !apps.OnBoot(p) {
				return runner.Spec{}, nil, refuse.Conflict("That backup of " + title + " holds " + p + ", which isn't an app's to put back. Restore its files into a folder instead.")
			}
			onBoot = append(onBoot, p)
		default:
			if root, _ := r.o.Folders.Root(p); root == folders.User {
				return runner.Spec{}, nil, refuse.Conflict(title + " keeps its data in all of the share " + path.Base(p) + ", which can't be set aside. Restore its files into a folder instead.")
			}
			data = append(data, p)
		}
	}
	def, err := r.definition(ctx, a, in.App, onBoot)
	if err != nil {
		return runner.Spec{}, nil, err
	}
	own := func(p string) bool { return within(p, volumes) }
	if vm {
		uuid := vms.UUID(in.App, def)
		own = func(p string) bool { return vms.Own(p, uuid) }
	}
	if err := r.owners(data, own); err != nil {
		return runner.Spec{}, nil, err
	}
	plan := r.inPlace(data)
	if err := r.writable(plan); err != nil {
		return runner.Spec{}, nil, err
	}
	def.Accepted = in.Accept
	asks, err := r.o.Apps.Asks(in.App, def)
	if err != nil {
		return runner.Spec{}, nil, err
	}
	if len(asks) > 0 && !in.Accept {
		e := problem.NewError(http.StatusConflict, problem.NeedsConsent, "In that backup "+title+" asks for more than it has on this server now.")
		e.Problem.Asks = &asks
		return runner.Spec{}, nil, e
	}
	info := runner.RestoreInfo{Items: []string{title}, ItemKinds: []string{"app"}, SnapshotTime: a.snap.Time.UTC(), Existing: Replace}
	for _, p := range data {
		if r.there(p) {
			info.Aside = append(info.Aside, r.o.Folders.Label(p+aside))
		}
	}
	sp := runner.Spec{
		Kind: runner.KindRestore, Trigger: runner.TriggerUser,
		JobID: backup, JobName: r.backupName(a.snap), DestinationID: a.d.ID, Restore: &info, Key: "restore:" + src,
	}
	return sp, func(ctx context.Context, h handle) error { return r.app(ctx, h, a, in.App, title, def, plan, onBoot) }, nil
}

// bootMost is the most an app's files on the boot device come to.
const bootMost = 8 << 20

// definition is what a says of the app id, onBoot being its paths on the boot
// device.
func (r *Restorer) definition(ctx context.Context, a found, id string, onBoot []string) (apps.Definition, error) {
	def := apps.Definition{Boot: map[string][]byte{}}
	dump := func(p string) ([]byte, error) {
		var b bytes.Buffer
		if err := r.o.Restic.Dump(ctx, a.repo, a.snap.ID, p, &b, ""); err != nil {
			return nil, r.failed(a.d, err)
		}
		return b.Bytes(), nil
	}
	app, inspect := "/app.json", "/inspect.json"
	if vms.Is(id) {
		app, inspect = "/vm.json", "/domain.xml"
	}
	var err error
	if def.App, err = dump(definition(id) + app); err != nil {
		return def, err
	}
	if def.Inspect, err = dump(definition(id) + inspect); err != nil {
		return def, err
	}
	var size uint64
	var read func(n restic.Node) error
	read = func(n restic.Node) error {
		switch n.Type {
		case "dir":
			nodes, err := r.list(ctx, a, a.snap.ID, n.Path)
			if err != nil {
				return err
			}
			for _, c := range nodes {
				if err := read(c); err != nil {
					return err
				}
			}
		case "file":
			if size += n.Size; size > bootMost {
				return refuse.Conflict("That backup holds too much for the boot device. Restore its files into a folder instead.")
			}
			b, err := dump(n.Path)
			if err != nil {
				return err
			}
			def.Boot[n.Path] = b
		}
		return nil
	}
	for _, p := range onBoot {
		n, ok, err := r.node(ctx, a, p)
		if err != nil {
			return def, err
		}
		if ok {
			if err := read(n); err != nil {
				return def, err
			}
		}
	}
	return def, nil
}

func (r *Restorer) app(ctx context.Context, h handle, a found, id, title string, def apps.Definition, plan []part, onBoot []string) error {
	if err := r.host(id, title); err != nil {
		return runner.End(runner.Failed, refuse.Words(err))
	}
	if err := r.ready(h, plan); err != nil {
		return err
	}
	if err := r.room(ctx, h, a, plan); err != nil {
		return err
	}
	u := Unfinished{App: id, Title: title, At: r.o.Now().UTC()}
	h.Update(func(x *runner.Run) { u.RunID = x.ID })
	stopped := false
	// warned is how files that went back with warnings are told of, such as an
	// owner that couldn't be set; the app is made again all the same.
	var warned *runner.Ended
	h.Holding(id)
	err, start := r.o.Apps.Restore(ctx, id, def, logger{h, title + ": "}, func(ctx context.Context) error {
		stopped = true
		if slices.ContainsFunc(r.unfinished(), func(o Unfinished) bool { return o.App == id && !o.Left }) {
			return runner.End(runner.Failed, title+" is still being put right after a restore that was cut short. Try again in a minute.")
		}
		err := r.setAside(h, plan, &u)
		if err == nil {
			err = r.put(ctx, h, a, plan, Replace, nil)
		}
		var short *partial
		if errors.As(err, &short) {
			err = runner.End(runner.Failed, short.why+" "+title+" was left as it was.")
		}
		if ended(err, runner.Warnings) {
			_, err = errors.As(err, &warned), nil
		}
		if err == nil && len(onBoot) > 0 {
			_, err = r.toBoot(ctx, h, a, onBoot, false)
		}
		if err == nil {
			err = r.filesBack(&u, def)
		}
		if err != nil {
			r.putBack(h, &u)
		}
		return err
	})
	if u.Left {
		if err != nil {
			h.Log(refuse.Words(err))
		}
		return runner.End(runner.Failed, title+" is half restored. "+r.Advice(u))
	}
	var not *apps.NotRemade
	if u.Back {
		u.Waits = !errors.As(start, &not) && (errors.Is(start, apps.ErrStays) || errors.Is(start, apps.ErrWaits))
		if !u.Waits {
			r.forget(func(o Unfinished) bool { return o.RunID == u.RunID })
		} else if err := r.note(u); err != nil {
			h.Log(err.Error())
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if start != nil {
		h.Log(title + ": " + start.Error())
	}
	var unread *apps.NotRead
	switch {
	case !stopped && errors.As(err, &unread):
		h.Log(err.Error())
		return runner.End(runner.Failed, unread.Why+". Nothing was put back.")
	case errors.Is(err, apps.ErrNoAnswer):
		h.Log(err.Error())
		return runner.End(runner.Failed, "Docker didn't answer, so nothing was put back. Try again once the Docker page works.")
	case !stopped:
		h.Log(err.Error())
		return runner.End(runner.Failed, title+" couldn't be stopped, so nothing was put back.")
	case ended(err, runner.Failed):
		return err
	case err != nil:
		h.Log(err.Error())
		return runner.End(runner.Failed, title+" couldn't be put back, so it was left as it was. The log says why.")
	}
	var say []string
	if warned != nil {
		say = append(say, warned.Detail)
	}
	switch {
	case not != nil:
		say = append(say, apps.Told(start))
	case errors.Is(start, apps.ErrStays):
		say = append(say, title+" was put back. It starts once the array is started again.")
	case errors.Is(start, apps.ErrNotRemade):
		say = append(say, title+"'s files are back, but its container couldn't be made again. Add it from its template on the Docker page.")
	case start != nil:
		say = append(say, title+" was put back. "+apps.Told(start))
	}
	if len(say) > 0 {
		return runner.End(runner.Warnings, strings.Join(say, " "))
	}
	return nil
}

// logger puts what is written to it in a run's log.
type logger struct {
	h      handle
	prefix string
}

func (l logger) Write(p []byte) (int, error) {
	for line := range strings.Lines(string(p)) {
		if line = strings.TrimSpace(line); line != "" {
			l.h.Log(l.prefix + line)
		}
	}
	return len(p), nil
}

// at is where path is on this machine.
func (r *Restorer) at(path string) string { return r.o.Host.Path(path) }

// setAside renames each folder plan puts back to <folder>.before-restore,
// and says where they went.
func (r *Restorer) setAside(h handle, plan []part, u *Unfinished) error {
	for _, pt := range plan {
		for _, p := range pt.writes() {
			if !r.there(p) {
				u.New = append(u.New, p)
				continue
			}
			u.Moved = append(u.Moved, moved{Path: p, To: r.free(p+aside, ""), Half: r.free(p+halfway, "")})
		}
	}
	if err := r.note(*u); err != nil {
		return err
	}
	var labels []string
	for _, m := range u.Moved {
		if err := r.rename(m.Path, m.To); err != nil {
			return fmt.Errorf("setting %s aside: %w", m.Path, err)
		}
		labels = append(labels, r.o.Folders.Label(m.To))
		h.Log("Set " + r.o.Folders.Label(m.Path) + " aside as " + path.Base(m.To))
	}
	h.Update(func(x *runner.Run) { x.Restore.Aside = labels })
	u.Aside = true
	return r.note(*u)
}

// putBack puts an app's folders back as they were before its restore
// failed.
func (r *Restorer) putBack(h handle, u *Unfinished) {
	for _, m := range u.Moved {
		if err := r.goBack(m); err != nil {
			h.Log(err.Error())
			u.Left = true
		}
	}
	u.Left = u.Left || r.partly(*u)
	if !u.Left {
		r.forget(func(o Unfinished) bool { return o.RunID == u.RunID })
		return
	}
	if err := r.note(*u); err != nil {
		h.Log(err.Error())
	}
}

// ended reports whether err ends a run as state.
func ended(err error, state string) bool {
	var e *runner.Ended
	return errors.As(err, &e) && e.State == state
}

// host refuses an app's restore while Docker, or the VM manager for a virtual
// machine, can't set it up again.
func (r *Restorer) host(id, title string) error {
	what, st := "Docker", r.o.Apps.Docker
	if vms.Is(id) {
		what, st = "The VM manager", r.o.Apps.VMs
	}
	switch st().State {
	case apps.Off:
		return refuse.Conflict(what + " is turned off. Turn it on under Settings to restore " + title + ".")
	case apps.Down:
		return refuse.Conflict(what + " isn't running, so " + title + " can't be restored now.")
	}
	return nil
}

// page is the webGui's for app id.
func page(id string) string {
	if vms.Is(id) {
		return "VMs"
	}
	return "Docker"
}

// backupName is the name of the backup s is of, when this server made it.
func (r *Restorer) backupName(s restic.Snapshot) string {
	id, _ := tagged(s)
	for _, b := range r.o.Jobs.Backups() {
		if b.ID == id && s.Host == r.o.Server {
			return b.Name
		}
	}
	return id
}

// keepers are the apps that keep their state where paths go back, to be
// stopped meanwhile.
func (r *Restorer) keepers(paths []string) []string {
	var out []string
	for _, p := range paths {
		for _, id := range r.o.Apps.Keepers(p) {
			if !slices.Contains(out, id) && r.o.Apps.Live(id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// whileStopped runs f with the apps in names stopped.
func (r *Restorer) whileStopped(ctx context.Context, h handle, names []string, f func(context.Context) error) error {
	if len(names) == 0 {
		return f(ctx)
	}
	title := r.o.Apps.Title(names[0])
	h.Holding(names[0])
	err, start := r.o.Apps.WhileStopped(ctx, names[0], func(ctx context.Context) error {
		h.Log(title + ": stopped while its files are put back")
		return r.whileStopped(ctx, h, names[1:], f)
	})
	switch {
	case errors.Is(start, apps.ErrStays):
		h.Log(title + ": " + start.Error())
	case start != nil:
		h.Log(start.Error())
		var e *runner.Ended
		switch {
		case err == nil:
			return runner.End(runner.Warnings, apps.Told(start))
		case errors.As(err, &e):
			return runner.End(e.State, e.Detail+" "+apps.Told(start))
		}
	}
	if err != nil && !ended(err, runner.Failed) && !ended(err, runner.Warnings) && ctx.Err() == nil {
		h.Log(err.Error())
		return runner.End(runner.Failed, title+" couldn't be stopped, so nothing was put back.")
	}
	return err
}

// part is one restic restore: what is below root in the snapshot, the
// includes relative to it, or all of it but the excludes, written below target.
type part struct {
	root, target       string
	includes, excludes []string
}

// writes are the paths pt writes to, each with what is below it.
func (pt part) writes() []string {
	if len(pt.includes) == 0 {
		return []string{pt.target}
	}
	var out []string
	for _, i := range pt.includes {
		out = append(out, path.Join(pt.target, i))
	}
	return out
}

// inPlace puts each path back where it was: one part per folder they
// were in, so the folders above them are left as they are. The whole of an
// exclusive share is a link where it was, which restic would replace, so what
// is in it goes into it.
func (r *Restorer) inPlace(paths []string) []part {
	var out []part
	for _, p := range paths {
		if r.o.Folders.Reading(p).Exclusive {
			out = append(out, part{root: p, target: p})
			continue
		}
		dir := path.Dir(p)
		i := slices.IndexFunc(out, func(x part) bool { return x.root == dir && x.includes != nil })
		if i < 0 {
			out = append(out, part{root: dir, target: dir})
			i = len(out) - 1
		}
		out[i].includes = append(out[i].includes, "/"+path.Base(p))
	}
	return out
}

// volumes is where Docker keeps its volumes.
const volumes = "/var/lib/docker/volumes"

// restic has restic put pt back, in the target as it is when it is opened, so
// that no link put in its way since is written through.
func (r *Restorer) restic(ctx context.Context, a found, pt part, o restic.RestoreOptions, progress func(restic.Progress)) (restic.RestoreSummary, error) {
	o.Root, o.Excludes = pt.root, pt.excludes
	target := pt.target
	if rd := r.o.Folders.Reading(target); rd.Exclusive {
		target = rd.Behind
	}
	if !o.DryRun {
		if err := r.make(pt.target, within(pt.target, volumes)); err != nil {
			return restic.RestoreSummary{}, err
		}
		dir, err := r.openDir(pt.target)
		if err != nil {
			return restic.RestoreSummary{}, err
		}
		defer func() { _ = dir.Close() }()
		o.Into = dir
	}
	return r.o.Restic.Restore(ctx, a.repo, a.snap.ID, pt.includes, target, o, progress)
}

// into puts paths below folder, each keeping its folders below the one
// they are in.
func into(paths []string, folder string) []part {
	c := below(paths)
	pt := part{root: c, target: folder}
	for _, p := range paths {
		pt.includes = append(pt.includes, strings.TrimPrefix(p, strings.TrimSuffix(c, "/")))
	}
	return []part{pt}
}

func targets(plan []part) []string {
	var out []string
	for _, pt := range plan {
		out = append(out, pt.target)
	}
	return out
}

// writable refuses targets whose disk isn't there, and what isn't among the
// owner's files.
func (r *Restorer) writable(plan []part) error {
	for _, pt := range plan {
		for _, p := range pt.writes() {
			if err := r.straight(p); err != nil {
				return err
			}
		}
		if !r.o.Folders.Available(pt.target) {
			return refuse.Conflict(r.o.Folders.Label(pt.target) + " isn't mounted.")
		}
	}
	return nil
}

// owners refuses paths that were the owner's where that backup was made, but
// are a destination's or the system's here and now, all but an app's own.
func (r *Restorer) owners(paths []string, own func(string) bool) error {
	for _, p := range paths {
		if own(p) {
			continue
		}
		if err := r.o.Folders.Target(p); err != nil {
			return err
		}
	}
	return nil
}

// straight refuses p when the folder it goes in is reached by a link, which
// an app or a user of a share can have put there to have root write
// elsewhere, or is outside the owner's files.
func (r *Restorer) straight(p string) error {
	root, ok := r.o.Folders.Root(p)
	if !ok {
		return refuse.Conflict(r.o.Folders.Label(p) + " isn't in a share, a pool or a disk. Restore it into a folder that is.")
	}
	base, err := filepath.EvalSymlinks(r.at(root))
	if err != nil {
		return refuse.Conflict(r.o.Folders.Label(p) + " isn't there now, so nothing can be put back in it.")
	}
	for dir := path.Dir(p); within(dir, root); dir = path.Dir(dir) {
		if _, err := os.Lstat(r.at(dir)); err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(r.at(dir))
		if err != nil || real != filepath.Join(base, strings.TrimPrefix(dir, root)) {
			return refuse.Conflict(r.o.Folders.Label(dir) + " is a link to another folder now. Restore into a folder that isn't.")
		}
		break
	}
	// restic would put a folder of its own in place of the link, or write
	// where it leads.
	if fi, err := os.Lstat(r.at(p)); err == nil && fi.Mode().Type() == os.ModeSymlink && !r.o.Folders.Reading(p).Exclusive {
		if to, err := os.Stat(r.at(p)); err == nil && to.IsDir() {
			return refuse.Conflict(r.o.Folders.Label(p) + " is a link to another folder now. Restore into a folder that isn't.")
		}
	}
	return nil
}

// ready says where the run writes, so it is stopped when that disk goes,
// and fails it when that isn't there.
func (r *Restorer) ready(h handle, plan []part) error {
	h.Reading(targets(plan)...)
	if err := r.writable(plan); err != nil {
		return runner.End(runner.Failed, refuse.Words(err))
	}
	return nil
}

// inWay is what is there now and restoring pt would replace, by its path.
// restic replaces a file with a folder of its name whatever overwrite says.
func (r *Restorer) inWay(ctx context.Context, a found, pt part, opts restic.RestoreOptions) ([]string, error) {
	var out, asked []string
	folders := map[string]bool{}
	unnamed := false
	opts.DryRun = true
	opts.Updated = func(rel string) {
		p := path.Join(pt.target, rel)
		folders[path.Dir(p)] = true
		fi, err := os.Lstat(r.at(p))
		switch {
		case err == nil && !fi.IsDir():
			out = append(out, p)
		case err != nil && strings.ContainsRune(rel, utf8.RuneError):
			unnamed = true
		}
	}
	opts.Restored = func(rel string, size uint64) {
		p := path.Join(pt.target, rel)
		folders[path.Dir(p)] = true
		fi, err := os.Lstat(r.at(p))
		switch {
		case err != nil || fi.IsDir() && size == 0:
		case size > 0:
			out = append(out, p)
		default:
			asked = append(asked, p)
		}
	}
	// It can't look for what was in a folder that is a file now.
	sum, err := r.restic(ctx, a, pt, opts, nil)
	if err != nil && restic.KindOf(err) != restic.Incomplete {
		return nil, err
	}
	for _, f := range sum.Failed {
		folders[path.Dir(path.Join(pt.target, f.Path))] = true
	}
	if unnamed {
		return nil, runner.End(runner.Failed, "A file whose name isn't plain text is there and different, so both can't be kept. Restore into another folder.")
	}
	// restic puts a folder in place of a link where it needs one, so what is
	// behind it stays as it is.
	out = slices.DeleteFunc(out, func(p string) bool { return r.behindLink(pt.target, p) })
	asked = slices.DeleteFunc(asked, func(p string) bool { return r.behindLink(pt.target, p) })
	// A link, and a file with several names under all but the first, is said
	// to be restored whether it changed or not.
	for _, p := range asked {
		if folders[p] {
			out = append(out, p)
			continue
		}
		fi, err := os.Lstat(r.at(p))
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		n, _, err := r.node(ctx, a, path.Join(pt.root, strings.TrimPrefix(p, pt.target)))
		if err != nil {
			return nil, err
		}
		if n.Type != "file" || uint64(fi.Size()) != n.Size || !fi.ModTime().Equal(n.ModTime) {
			out = append(out, p)
		}
	}
	return out, nil
}

// put restores plan. With keep_both, what is there and different is
// renamed "… (before restore)" first; any whose restore didn't happen get
// their own name back. writing, if any, is called before anything is written.
func (r *Restorer) put(ctx context.Context, h handle, a found, plan []part, existing string, writing func()) error {
	overwrite := map[string]string{KeepBoth: "if-changed", Replace: "if-changed", Skip: "never"}[existing]
	var renamed [][2]string
	defer func() {
		for _, m := range renamed {
			if _, err := os.Lstat(r.at(m[0])); errors.Is(err, os.ErrNotExist) {
				_ = r.rename(m[1], m[0])
			}
		}
	}()
	var halfWritten func(string) (made, half bool)
	if existing != Replace {
		halfWritten = r.halfWritten(plan)
	}
	there := make([][]string, len(plan))
	for i, pt := range plan {
		if existing == Replace {
			break
		}
		var err error
		there[i], err = r.inWay(ctx, a, pt, restic.RestoreOptions{Overwrite: overwrite})
		switch {
		case ended(err, runner.Failed):
			return err
		case err != nil:
			return r.halted(ctx, h, a, err)
		case existing == Skip && len(there[i]) > 0:
			return runner.End(runner.Failed, r.o.Folders.Label(there[i][0])+" was a folder on that date and isn't now, so nothing was put back. Keep both, or restore into another folder.")
		}
	}
	for i, pt := range plan {
		if halfWritten == nil {
			break
		}
		var err error
		if existing == Skip {
			there[i], err = r.inWay(ctx, a, pt, restic.RestoreOptions{Overwrite: "if-changed"})
		}
		if err == nil {
			there[i], err = r.clear(h, there[i], halfWritten, existing == Skip)
		}
		if err != nil {
			return r.halted(ctx, h, a, err)
		}
	}
	if writing != nil {
		writing()
	}
	var sum restic.RestoreSummary
	partly := false
	for i, pt := range plan {
		opts := restic.RestoreOptions{Overwrite: overwrite}
		for _, p := range there[i] {
			to := r.beside(p)
			if err := r.rename(p, to); err != nil {
				h.Log(err.Error())
				return runner.End(runner.Failed, r.o.Folders.Label(p)+" couldn't be renamed, so nothing more was put back.")
			}
			renamed = append(renamed, [2]string{p, to})
		}
		s, err := r.restic(ctx, a, pt, opts, func(p restic.Progress) {
			h.Progress(runner.Progress{
				Permille: int((float64(i) + p.Fraction) / float64(len(plan)) * 1000), SecondsLeft: int(p.SecondsLeft),
				FilesDone: int64(p.FilesDone), FilesTotal: int64(p.FilesTotal), BytesDone: int64(p.BytesDone), BytesTotal: int64(p.BytesTotal),
				Reading: r.o.Folders.Label(pt.target),
			})
		})
		sum.FilesRestored += s.FilesRestored
		sum.BytesRestored += s.BytesRestored
		sum.FilesSkipped += s.FilesSkipped
		sum.BytesSkipped += s.BytesSkipped
		sum.FailedCount += s.FailedCount
		sum.Failed = append(sum.Failed, s.Failed...)
		for _, f := range s.Failed {
			h.Log("Couldn't put back " + r.o.Folders.Label(filepath.Join(pt.target, f.Path)) + ": " + f.Message)
		}
		switch {
		case err == nil:
		case restic.KindOf(err) != restic.Incomplete:
			return r.halted(ctx, h, a, err)
		default:
			partly = true
			h.Log(err.Error())
		}
	}
	// restic counts the files it found as they were as skipped; with skip,
	// also the ones it left as they are.
	files, size := sum.FilesRestored+sum.FilesSkipped, sum.BytesRestored+sum.BytesSkipped
	if existing == Skip {
		files, size = sum.FilesRestored, sum.BytesRestored
	}
	h.Update(func(x *runner.Run) {
		x.Restore.Files, x.Restore.Size, x.Restore.Renamed = int64(files), int64(size), len(renamed)
	})
	h.Log(fmt.Sprintf("Finished: %s put back", plural(int(files), "file")))
	if sum.FailedCount > 0 {
		end := runner.End(runner.Warnings, plural(sum.FailedCount, "file")+" couldn't be put back; the log says which.")
		failed := func(as func(message string) bool) bool {
			return slices.ContainsFunc(sum.Failed, func(f restic.FileError) bool { return as(f.Message) })
		}
		switch {
		case failed(restic.Missing):
			return &partial{runner.End(runner.Warnings, plural(sum.FailedCount, "file")+" couldn't be put back, as "+a.d.Name+" doesn't hold all of them any more. Restore again: another server may have changed what is there meanwhile."),
				"Not all of it is on " + a.d.Name + " any more. Restore again: another server may have changed what is there meanwhile."}
		case failed(func(m string) bool { return strings.Contains(m, syscall.ENOSPC.Error()) }):
			return &partial{end, "The disk is full, so not all files could be put back."}
		case sum.FailedCount > len(sum.Failed), failed(func(m string) bool { return !attribute.MatchString(m) }):
			return &partial{end, plural(sum.FailedCount, "file") + " couldn't be put back; the log says which."}
		}
		return end
	}
	if partly {
		return &partial{runner.End(runner.Warnings, "Some of it may not have been put back; the log says why."), "Not all files could be put back; the log says why."}
	}
	return nil
}

// partial is the end of a restore that lacks files, and why. One whose files
// lack only an owner or a date isn't.
type partial struct {
	error
	why string
}

func (p *partial) Unwrap() error { return p.error }

// attribute is how restic begins to say that it couldn't set one of a file's
// that it wrote.
var attribute = regexp.MustCompile(`(?i)^(lchown|chown|chmod|lchmod|utimes|utimensat|xattr)`)

// room refuses a restore for which the disk has no room beside what is there,
// which is kept until the owner throws it away.
func (r *Restorer) room(ctx context.Context, h handle, a found, plan []part) error {
	need := map[any]uint64{}
	for _, pt := range plan {
		sum, err := r.restic(ctx, a, pt, restic.RestoreOptions{Overwrite: "always", DryRun: true}, nil)
		if err != nil && restic.KindOf(err) != restic.Incomplete {
			return r.halted(ctx, h, a, err)
		}
		dir := pt.target
		for !r.there(dir) && dir != "/" {
			dir = path.Dir(dir)
		}
		fi, err := os.Stat(r.at(dir))
		if err != nil {
			continue
		}
		on := fi.Sys().(*syscall.Stat_t).Dev
		need[on] += sum.TotalBytes
		if _, free, err := r.o.Host.Room(dir); err == nil && need[on] > uint64(max(free, 0)) {
			gb := func(n uint64) string { return strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64) + " GB" }
			return runner.End(runner.Failed, fmt.Sprintf("There isn't enough room: %s come back beside what is there now, and %s has %s free. Nothing was changed.",
				gb(need[on]), r.o.Folders.Label(dir), gb(uint64(max(free, 0)))))
		}
	}
	return nil
}

// halted ends a restore restic couldn't finish.
func (r *Restorer) halted(ctx context.Context, h handle, a found, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var re *restic.Error
	if errors.As(err, &re) && re.Stderr != "" {
		for _, l := range strings.Split(re.Stderr, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				h.Log(l)
			}
		}
	} else {
		h.Log(refuse.Words(err))
	}
	return runner.End(runner.Failed, refuse.Words(r.failed(a.d, err))+" The log says what happened.")
}

// beside is the name a file there and different is kept by, numbered
// when that is taken: "letter (before restore).pdf".
func (r *Restorer) beside(p string) string {
	dir, base := filepath.Split(p)
	ext := filepath.Ext(base)
	if ext == base {
		ext = ""
	}
	return r.free(dir+strings.TrimSuffix(base, ext)+" (before restore)", ext)
}

// free is stem+ext, or with a number before ext when that is taken.
func (r *Restorer) free(stem, ext string) string {
	for n, p := 2, stem+ext; ; n++ {
		if _, err := os.Lstat(r.at(p)); errors.Is(err, os.ErrNotExist) {
			return p
		}
		p = stem + " " + strconv.Itoa(n) + ext
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}
