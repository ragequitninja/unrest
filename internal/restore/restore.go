// Package restore gets things back: what can be restored and from where,
// the dates each holds, a folder as it was on one, finding a file by name,
// downloads, and putting files and apps back as runs in the runner's
// queue. Everything it reads of a destination comes through restic.Engine.
package restore

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/problem"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/vms"
)

// Destinations are where backups are kept; *dest.Store is one.
type Destinations interface {
	List() []dest.Destination
	Get(id string) (dest.Destination, error)
	Repo(id string) (restic.Repo, error)
	// Reach records how the last attempt to reach a destination went.
	Reach(id string, err error)
}

// Jobs are the backups and copies; *jobs.Store is one.
type Jobs interface {
	Backups() []jobs.Backup
	Copies() []jobs.Copy
}

// Runs is the runner's queue and what it knows destinations hold;
// *runner.Runner is one.
type Runs interface {
	Submit(s runner.Spec) (runner.Run, error)
	// Listed is what a destination was last seen to hold, and when, zero for
	// never.
	Listed(destID string) ([]restic.Snapshot, time.Time)
	List(ctx context.Context, destID string) ([]restic.Snapshot, error)
	Stored(backupID, destID string) bool
	// Amend adds to what a finished run says, and gives it state if any.
	Amend(id, state, detail string)
}

// Folders are this server's folders; *folders.Folders is one.
type Folders interface {
	Label(path string) string
	Available(path string) bool
	Reading(path string) folders.Reading
	// Root is the folder of the owner's files that path is in, false when
	// it is in none.
	Root(path string) (string, bool)
	// Target refuses a folder files can't be restored into.
	Target(path string) error
}

// Apps are Docker's apps and libvirt's virtual machines, by their ids.
type Apps interface {
	Docker() apps.Docker
	// VMs is the VM manager's state.
	VMs() apps.Docker
	Title(id string) string
	Live(id string) bool
	Asks(id string, d apps.Definition) ([]string, error)
	Keepers(path string) []string
	WhileStopped(ctx context.Context, id string, back func(context.Context) error) (err, start error)
	Holds(id string) bool
	Container(id string) (string, error)
	Idle(id string) bool
	Restore(ctx context.Context, id string, def apps.Definition, out io.Writer, back func(context.Context) error) (err, start error)
}

// Boot puts files back on the boot device; *boot.Boot is one.
type Boot interface {
	Put(ctx context.Context, from string, paths []string, log func(path string)) error
}

// Options are what a Restorer works with; all but Host, Now and Zone are
// needed.
type Options struct {
	Restic  restic.Engine
	Dest    Destinations
	Jobs    Jobs
	Runs    Runs
	Folders Folders
	Apps    Apps
	Boot    Boot
	// Server is this server's id, the host of its backups.
	Server string
	// Temp is where what goes to the boot device is first restored to.
	Temp string
	// Repo keeps the restores of apps going, for the next start.
	Repo *repository.Repository
	// Host is where files are put back; nil is this machine.
	Host folders.Host
	// Now is the clock, and Zone the server's time zone; nil is the system's.
	Now  func() time.Time
	Zone func() *time.Location
}

// Restorer answers the Restore tab.
type Restorer struct {
	o Options

	mu sync.Mutex
	ls map[lsKey]lsEntry

	// keeping is held while the restores kept change.
	keeping sync.Mutex
	// cut are the runs of those that a daemon before this one left.
	cut []string
}

func New(o Options) *Restorer {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Zone == nil {
		o.Zone = func() *time.Location { return time.Local }
	}
	if o.Host == nil {
		o.Host = folders.System{}
	}
	r := &Restorer{o: o, ls: map[lsKey]lsEntry{}}
	for _, u := range r.unfinished() {
		r.cut = append(r.cut, u.RunID)
	}
	r.died()
	return r
}

const settingsLabel = "This server's settings"

// Source kinds.
const (
	KindFolder   = "folder"
	KindApp      = "app"
	KindVM       = "vm"
	KindSettings = "settings"
	// KindSystem is another kind of system's settings, only to be looked at.
	KindSystem = "system"
)

// tagged is a snapshot's backup and source, from its tags. A server's settings
// and a virtual machine have the tag of a folder of theirs as well.
func tagged(s restic.Snapshot) (backup, source string) {
	for _, t := range s.Tags {
		switch {
		case strings.HasPrefix(t, "backup:"):
			backup = strings.TrimPrefix(t, "backup:")
		case t == jobs.SettingsTag, vms.Is(t):
			source = t
		case source == jobs.SettingsTag, vms.Is(source):
		case t == jobs.SystemTag, strings.HasPrefix(t, "app:"), strings.HasPrefix(t, "folder:"):
			source = t
		}
	}
	return backup, source
}

func kindOf(source string) string {
	switch {
	case source == jobs.SettingsTag:
		return KindSettings
	case source == jobs.SystemTag:
		return KindSystem
	case strings.HasPrefix(source, "app:"):
		return KindApp
	case vms.Is(source):
		return KindVM
	}
	return KindFolder
}

// away reports whether a destination can't be reached now: a disk not
// there, or one that failed the last time it was tried.
func away(d dest.Destination) bool { return d.State == dest.Away || d.State == dest.Unreachable }

// order is the destinations backups can come from, quickest first: disks
// on this server, then the rest as they were added.
func (r *Restorer) order() []dest.Destination {
	ds := slices.DeleteFunc(r.o.Dest.List(), func(d dest.Destination) bool { return d.State == dest.NotConfirmed })
	slices.SortStableFunc(ds, func(a, b dest.Destination) int {
		return cmp.Compare(rank(a), rank(b))
	})
	return ds
}

func rank(d dest.Destination) int {
	if d.Kind == dest.Disk {
		return 0
	}
	return 1
}

// fresh is how long a listing is taken to hold: another server can add to a
// destination, or tidy it up, at any time.
const fresh = time.Minute

// listing is what d holds, listed again when that was a while ago; what is
// known when it can't be. ok is false when nothing is.
func (r *Restorer) listing(ctx context.Context, d dest.Destination) ([]restic.Snapshot, bool, error) {
	known, at := r.o.Runs.Listed(d.ID)
	if ok := !at.IsZero(); ok && r.o.Now().Sub(at) < fresh || away(d) {
		return known, ok, nil
	}
	snaps, err := r.o.Runs.List(ctx, d.ID)
	if err != nil {
		if err = r.failed(d, err); at.IsZero() || ctx.Err() != nil {
			return nil, false, err
		}
		return known, true, nil
	}
	return snaps, true, nil
}

// found is a snapshot at a destination, with how to reach it and what
// else is there.
type found struct {
	d     dest.Destination
	repo  restic.Repo
	snap  restic.Snapshot
	snaps []restic.Snapshot
}

func (r *Restorer) find(ctx context.Context, destID, id string) (found, error) {
	if destID == "" || id == "" {
		return found{}, refuse.Invalid("Give the destination and the date.")
	}
	d, err := r.open(destID)
	if err != nil {
		return found{}, err
	}
	is := func(s restic.Snapshot) bool { return s.ID == id }
	snaps, _ := r.o.Runs.Listed(d.ID)
	if !slices.ContainsFunc(snaps, is) {
		if snaps, _, err = r.listing(ctx, d); err != nil {
			return found{}, err
		}
	}
	i := slices.IndexFunc(snaps, is)
	if i < 0 {
		return found{}, refuse.Missing("That date isn't kept on " + d.Name + " any more.")
	}
	repo, err := r.o.Dest.Repo(d.ID)
	if err != nil {
		return found{}, err
	}
	return found{d: d, repo: repo, snap: snaps[i], snaps: snaps}, nil
}

// open is a destination that can be read now.
func (r *Restorer) open(id string) (dest.Destination, error) {
	d, err := r.o.Dest.Get(id)
	if err != nil {
		return d, err
	}
	switch {
	case d.State == dest.NotConfirmed:
		return d, refuse.Conflict(d.Name + "'s recovery key isn't confirmed saved yet, so nothing uses it.")
	case d.State == dest.Away && d.Problem == dest.ArrayStopped:
		return d, refuse.Conflict("The array is stopped, so " + d.Name + " can't be read.")
	case d.State == dest.Away:
		return d, refuse.Conflict(d.Name + " isn't mounted.")
	}
	return d, nil
}

// failed is what the owner reads when restic couldn't read d.
func (r *Restorer) failed(d dest.Destination, err error) error {
	if _, ok := problem.From(err); ok {
		return err
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	switch restic.KindOf(err) {
	case restic.Unreachable, restic.NoRepository, restic.WrongPassword:
		r.o.Dest.Reach(d.ID, err)
		return refuse.Unavailable("Couldn't connect to " + d.Name + ".")
	case restic.Moved:
		return refuse.Conflict("Another server changed what " + d.Name + " holds while it was read. Try again.")
	}
	slog.Warn("reading a destination", "destination", d.ID, "err", err)
	return problem.NewError(http.StatusInternalServerError, problem.Internal, d.Name+" couldn't be read just now.")
}

type lsKey struct{ dest, snap, dir string }

type lsEntry struct {
	nodes []restic.Node
	at    time.Time
}

// What a snapshot holds never changes, so a folder listed is kept a while
// for going back up and for the restore or download that follows.
const (
	lsKeep = 10 * time.Minute
	lsMax  = 256
)

func (r *Restorer) list(ctx context.Context, a found, snap, dir string) ([]restic.Node, error) {
	key := lsKey{a.d.ID, snap, dir}
	now := r.o.Now()
	r.mu.Lock()
	e, ok := r.ls[key]
	r.mu.Unlock()
	if ok && now.Sub(e.at) < lsKeep {
		return e.nodes, nil
	}
	nodes, err := r.o.Restic.Ls(ctx, a.repo, snap, dir)
	if err != nil {
		return nil, r.failed(a.d, err)
	}
	r.mu.Lock()
	for k, e := range r.ls {
		if now.Sub(e.at) >= lsKeep {
			delete(r.ls, k)
		}
	}
	if len(r.ls) >= lsMax {
		clear(r.ls)
	}
	r.ls[key] = lsEntry{nodes, now}
	r.mu.Unlock()
	return nodes, nil
}

// node is what path was on the snapshot, false when it wasn't there.
func (r *Restorer) node(ctx context.Context, a found, p string) (restic.Node, bool, error) {
	nodes, err := r.list(ctx, a, a.snap.ID, path.Dir(p))
	if err != nil {
		return restic.Node{}, false, err
	}
	i := slices.IndexFunc(nodes, func(n restic.Node) bool { return n.Path == p })
	if i < 0 {
		return restic.Node{}, false, nil
	}
	return nodes[i], true, nil
}

// root is the deepest folder holding every path the snapshot read.
func root(s restic.Snapshot) string {
	if len(s.Paths) == 0 {
		return "/"
	}
	return common(s.Paths)
}

// common is the deepest folder holding every one of paths, or the one
// path itself.
func common(paths []string) string {
	c := path.Clean(paths[0])
	for _, p := range paths[1:] {
		for !within(path.Clean(p), c) {
			c = path.Dir(c)
		}
	}
	return c
}

// below is the folder paths are in: the deepest holding them all.
func below(paths []string) string {
	c := common(paths)
	if len(paths) == 1 {
		return path.Dir(c)
	}
	return c
}

// within reports whether p is dir or below it.
func within(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/")
}

// items are paths cleaned, each once, those inside another left out, and
// all of them in what snapshot s read.
func items(s restic.Snapshot, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, refuse.Invalid("Choose what to restore.")
	}
	var out []string
	for _, p := range paths {
		p = path.Clean(p)
		if !path.IsAbs(p) || !slices.ContainsFunc(s.Paths, func(r string) bool { return within(p, r) }) {
			return nil, refuse.Missing("What was chosen isn't in that backup.")
		}
		out = append(out, p)
	}
	slices.Sort(out)
	var top []string
	for _, p := range slices.Compact(out) {
		// Sorted, a folder comes before what is in it.
		if !slices.ContainsFunc(top, func(t string) bool { return within(p, t) }) {
			top = append(top, p)
		}
	}
	return top, nil
}

// listWords joins names as a sentence does: "A, B and C".
func listWords(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

var (
	_ Destinations = (*dest.Store)(nil)
	_ Jobs         = (*jobs.Store)(nil)
	_ Runs         = (*runner.Runner)(nil)
	_ Folders      = (*folders.Folders)(nil)
	_ Boot         = (*boot.Boot)(nil)
)
