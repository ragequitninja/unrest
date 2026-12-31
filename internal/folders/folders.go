// Package folders is what the daemon knows of this server's folders: the
// shares, pools and disks they are in, which of them a backup, a restore or
// the data folder can use, how each has to be read, how big they are, and
// whether what they are on is there. It reads the mount table and the folders
// under /mnt itself, so its answers are never older than the call.
package folders

import (
	"context"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/repository"
)

// Array says what the array is doing; array.Array is one.
type Array interface {
	Status() array.Status
	Unmountable() []string
}

// Backups gives the folders a backup includes.
type Backups interface {
	BackupFolders(id string) []string
}

// Destinations gives the folders on this server that destinations keep
// their backups in.
type Destinations interface {
	DestinationFolders() []string
}

// Apps gives what apps keep on this server.
type Apps interface {
	// StateFolders are the folders apps keep their state in or write to.
	StateFolders() []AppFolder
	// Never are Docker's own image or folder, and where its volumes are.
	Never() []string
}

// AppFolder is a folder an app writes to. App is its name as the owner knows
// it.
type AppFolder struct {
	Path string
	App  string
}

// Folders is this server's folders as backups see them. The wiring sets the
// interfaces before using it; each left nil knows nothing.
type Folders struct {
	Backups      Backups
	Destinations Destinations
	Apps         Apps
	// Own are the plugin's folders on a pool: its data folder.
	Own []string
	// Measured is told of each folder measured in the background.
	Measured func(path string)
	// On is told of each change Watch sees, and must return soon.
	On func(Event)

	host  Host
	array Array
	repo  *repository.Repository

	mu    sync.Mutex
	sizes map[string]size
	// failed is when a folder last couldn't be measured.
	failed map[string]time.Time
	queue  []string
	busy   bool
	walk   string
	cancel context.CancelFunc
	closed bool
}

// New reads what repo keeps of earlier sizes.
func New(repo *repository.Repository, host Host, arr Array) (*Folders, error) {
	f := &Folders{host: host, array: arr, repo: repo, sizes: map[string]size{}, failed: map[string]time.Time{}}
	rows, err := repo.Q().ListFolderSizes(context.Background())
	if err != nil {
		return nil, fmt.Errorf("reading folders' sizes: %w", err)
	}
	for _, row := range rows {
		at, err := repository.ParseTime(row.Measured)
		if err != nil {
			return nil, err
		}
		f.sizes[row.Path] = size{Bytes: row.Bytes, Files: row.Files, Measured: at}
	}
	return f, nil
}

func (f *Folders) mounts() table {
	text, _ := f.host.Mounts()
	return parseMounts(text)
}

// Places are where folders are, the contract's Places but for its settings.
type Places struct {
	Shares  []Place `json:"shares"`
	Pools   []Place `json:"pools"`
	Disks   []Place `json:"disks"`
	Devices []Place `json:"devices"`
}

// Place is the contract's Place.
type Place struct {
	Name       string     `json:"name"`
	Label      string     `json:"label"`
	Path       string     `json:"path"`
	Size       int64      `json:"size,omitempty"`
	Files      int64      `json:"files,omitempty"`
	Measured   *time.Time `json:"measured,omitempty"`
	Free       int64      `json:"free,omitempty"`
	FileSystem string     `json:"file_system,omitempty"`
	USB        bool       `json:"usb,omitempty"`
	Exclusive  bool       `json:"exclusive,omitempty"`
}

// listed is how old the size of a share in the list of places can be. Only
// the shares in a backup are worth waking the array's disks for each day.
const listed = 30 * 24 * time.Hour

// Places lists the places there now, each kind in the order of their names,
// and has the shares measured again where their sizes are stale. With the
// array stopped, only what Unassigned Devices mounted is left.
func (f *Folders) Places() Places {
	t := f.mounts()
	out := Places{Shares: []Place{}, Pools: []Place{}, Disks: []Place{}, Devices: []Place{}}
	if _, ok := t.at(User); ok {
		var want []string
		for _, name := range f.shares() {
			p := path.Join(User, name)
			if !f.available(t, p) {
				continue
			}
			pl := Place{Name: name, Label: name, Path: p}
			_, pl.Exclusive = f.exclusive(name)
			if b, n, at, ok := f.Size(p); ok {
				pl.Size, pl.Files, pl.Measured = b, n, &at
			}
			_, pl.Free, _ = f.host.Room(p)
			out.Shares = append(out.Shares, pl)
			want = append(want, p)
		}
		f.want(listed, want)
	}
	seen := map[string]bool{}
	for _, m := range t {
		if m, ok := t.at(m.dir); ok && !seen[m.dir] {
			seen[m.dir] = true
			pl, kind := f.place(m)
			if kind == "" {
				continue
			}
			pl.Size, pl.Free, _ = f.host.Room(m.dir)
			switch kind {
			case kindPool:
				out.Pools = append(out.Pools, pl)
			case kindArray:
				out.Disks = append(out.Disks, pl)
			case kindDevice:
				out.Devices = append(out.Devices, pl)
			}
		}
	}
	for _, l := range [][]Place{out.Shares, out.Pools, out.Disks, out.Devices} {
		slices.SortFunc(l, func(a, b Place) int { return natural(a.Name, b.Name) })
	}
	return out
}

// place is the pool or disk mounted as m, its room left out, and its kind; ""
// when m is neither.
func (f *Folders) place(m mount) (Place, string) {
	w := locate(m.dir)
	if w.rest != "" || w.kind != kindPool && w.kind != kindArray && w.kind != kindDevice {
		return Place{}, ""
	}
	pl := Place{Name: w.name, Label: f.placeLabel(w), Path: m.dir, FileSystem: m.fstype}
	if w.kind == kindDevice {
		pl.USB = f.device(m.dev).usb
	}
	return pl, w.kind
}

// PlaceAt is the pool, array disk or Unassigned Devices disk mounted at p,
// its room left out; false when nothing is mounted there now, so that nothing
// is written into memory under an empty mount point.
func (f *Folders) PlaceAt(p string) (Place, bool) {
	m, ok := f.mounts().at(path.Clean(p))
	if !ok {
		return Place{}, false
	}
	pl, kind := f.place(m)
	return pl, kind != ""
}

// About is a folder in a backup, as the contract's BackupFolder has it.
type About struct {
	// Kind is share for a whole share, folder for any other.
	Kind, Label string
	// Apps write here.
	Apps []string
	// Machines are the running virtual machines whose disks are here.
	Machines []string
	// PartOfShare is, for a pool's or a disk's folder, the share it is part
	// of.
	PartOfShare string
	Missing     bool
}

// Describe is the folder p as the owner knows it. With the array stopped it
// is only what the path tells.
func (f *Folders) Describe(p string) About {
	p = path.Clean(p)
	a := About{Kind: "folder", Label: f.Label(p)}
	w := locate(p)
	if w.kind == kindShare && w.rest == "" {
		a.Kind = "share"
	}
	t := f.mounts()
	if !f.available(t, p) {
		return a
	}
	to := f.follow(p)
	if !to.there || !f.available(t, to.path) {
		a.Missing = true
		return a
	}
	name, part := f.name(t, to.path)
	if part {
		a.PartOfShare = shareOf(name)
	}
	a.Apps = among(f.writers(t), name)
	a.Machines = among(f.machines(t), name)
	return a
}

// shareOf is the share that name, a path in /mnt/user, is in.
func shareOf(name string) string { return locate(name).name }

// user is who writes in a folder: an app or a virtual machine.
type user struct{ folder, who string }

// writers are the folders apps write in, by the names they go by.
func (f *Folders) writers(t table) []user {
	if f.Apps == nil {
		return nil
	}
	var out []user
	for _, a := range f.Apps.StateFolders() {
		n, _ := f.resolve(t, a.Path)
		out = append(out, user{n, a.App})
	}
	return out
}

// among are those of users that write in the folder that goes by name, above
// it or below it.
func among(users []user, name string) []string {
	var out []string
	for _, u := range users {
		if within(u.folder, name) || within(name, u.folder) {
			out = append(out, u.who)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// shares are the folders in /mnt/user and the exclusive shares' links. Any
// other link there isn't a share.
func (f *Folders) shares() []string {
	entries, err := os.ReadDir(f.host.Path(User))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, ok := f.exclusive(e.Name()); ok || e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// exclusive is the pool folder that is the whole of a share: its entry in
// /mnt/user is a link to it.
func (f *Folders) exclusive(share string) (string, bool) {
	to, err := os.Readlink(f.host.Path(path.Join(User, share)))
	if err != nil || !shareLink(share, to) {
		return "", false
	}
	if !path.IsAbs(to) {
		to = path.Join(User, to)
	}
	return path.Clean(to), true
}

// Reading is how a folder has to be read.
type Reading struct {
	// Fuse is through shfs, whose inode numbers don't stay the same.
	Fuse bool
	// Behind is set for a folder that is itself a link, as the root of an
	// exclusive share is: the folder it leads to, which restic is shown in its
	// place. It is empty for a link to where no backup may read, or to what
	// isn't there now.
	Behind string
	// Exclusive is set when Behind is an exclusive share's own folder, by the
	// link Unraid made. A restore writes through no other link.
	Exclusive bool
}

// Reading says how p, an absolute path a backup reads, has to be read now.
func (f *Folders) Reading(p string) Reading {
	p = path.Clean(p)
	to := f.follow(p)
	r := Reading{Fuse: locate(to.path).kind == kindShare}
	if to.self && to.there && locate(to.path).kind != "" && f.available(f.mounts(), to.path) {
		r.Behind, r.Exclusive = to.path, !to.linked
	}
	return r
}

// Resolve returns the name path's files go by, with links followed. A share is
// made of its folder on each disk and pool that has one, so /mnt/cache/photos
// is part of /mnt/user/photos: its name is the share's, and part says it holds
// only some of that folder's files. An exclusive share's folder is all of it.
func (f *Folders) Resolve(p string) (name string, part bool) {
	return f.resolve(f.mounts(), p)
}

func (f *Folders) resolve(t table, p string) (string, bool) {
	p = path.Clean(p)
	if to := f.follow(p); to.err == nil {
		p = to.path
	}
	return f.name(t, p)
}

// name is resolve for a path without links in it.
func (f *Folders) name(t table, p string) (string, bool) {
	w := locate(p)
	if w.kind != kindPool && w.kind != kindArray || w.rest == "" {
		return p, false
	}
	if _, ok := t.at(User); !ok {
		return p, false
	}
	top, _, _ := strings.Cut(w.rest, "/")
	if to, ok := f.exclusive(top); ok {
		if within(p, to) {
			return path.Join(User, w.rest), false
		}
		return p, false
	}
	if fi, err := os.Lstat(f.host.Path(path.Join(User, top))); err != nil || !fi.IsDir() {
		return p, false
	}
	return path.Join(User, w.rest), true
}

// Never are the paths no backup reads unless one of them, or a folder in it, is
// what was chosen: the system's own, and Others.
func (f *Folders) Never() []string { return append(f.system(), f.Others()...) }

// Others are where other servers' storage, and any that isn't this server's own
// disks, is mounted inside a share, a pool or a disk, which could be many times
// the size of it.
func (f *Folders) Others() []string {
	var out []string
	for _, m := range f.mounts() {
		if w := locate(m.dir); w.kind != "" && w.kind != kindRemote && w.rest != "" && m.remote() {
			out = append(out, m.dir)
		}
	}
	return out
}

// Pools are the pools that keep part of p, a folder in a share, by name.
func (f *Folders) Pools(p string) []string {
	if !f.Reading(p).Fuse {
		return nil
	}
	name, _ := f.Resolve(p)
	var out []string
	for _, dir := range f.mounted() {
		w := locate(dir)
		if w.kind != kindPool {
			continue
		}
		if _, err := os.Lstat(f.host.Path(path.Join(dir, strings.TrimPrefix(name, User)))); err == nil {
			out = append(out, w.name)
		}
	}
	return out
}

// Without are the disks and pools, as the owner knows them, that p may be partly
// on and that aren't there: those Unraid couldn't mount, and those of had, which
// kept part of it before, that Unraid still has settings of. A share is there
// without them, and looks as if what they keep was deleted.
func (f *Folders) Without(p string, had []string) []string {
	if !f.Reading(p).Fuse {
		return nil
	}
	gone := f.array.Unmountable()
	t := f.mounts()
	for _, name := range had {
		if _, ok := t.at(path.Join(Mnt, name)); ok || slices.Contains(gone, name) {
			continue
		}
		if _, err := os.Stat(f.host.Path("/boot/config/pools/" + name + ".cfg")); err == nil {
			gone = append(gone, name)
		}
	}
	for i, name := range gone {
		gone[i] = f.placeLabel(locate(path.Join(Mnt, name)))
	}
	return gone
}

// system are the paths no backup reads, whatever is chosen: Docker's own data,
// the destinations' folders, libvirt's image and the plugin's data folder.
func (f *Folders) system() []string {
	out := slices.Clone(f.Own)
	if p := f.libvirt(); p != "" {
		out = append(out, p)
	}
	if f.Apps != nil {
		out = append(out, f.Apps.Never()...)
	}
	if f.Destinations != nil {
		out = append(out, f.Destinations.DestinationFolders()...)
	}
	return out
}

// State is what the array is doing.
func (f *Folders) State() array.State { return f.array.Status().State }

// Available reports whether what p is on is mounted: /mnt/user for a share,
// and an exclusive one's pool too; its pool or its disk otherwise. A path
// outside /mnt always is. The folder itself may still not be there.
func (f *Folders) Available(p string) bool {
	return f.available(f.mounts(), path.Clean(p))
}

func (f *Folders) available(t table, p string) bool {
	w := locate(p)
	root := w.root
	switch w.kind {
	case kindShare:
		if to, ok := f.exclusive(w.name); ok && !f.available(t, to) {
			return false
		}
		root = User
	case "":
		return !within(p, Mnt)
	}
	_, ok := t.at(root)
	return ok
}

// There reports whether every one of paths is on something mounted.
func (f *Folders) There(paths []string) bool {
	return !slices.ContainsFunc(paths, func(p string) bool { return !f.Available(p) })
}

// Suggest is the pool that holds the system share, or a disk when no pool
// does, as the place for the data folder; "" when none does. One the mover
// takes the share's files from isn't suggested.
func (f *Folders) Suggest() string {
	t := f.mounts()
	var pools, disks []string
	for _, p := range f.mounted() {
		at := path.Join(p, systemShare)
		if to := f.follow(at); !to.there || to.linked || f.unfit(t, at) != "" {
			continue
		}
		switch locate(p).kind {
		case kindPool:
			pools = append(pools, p)
		case kindArray:
			disks = append(disks, p)
		}
	}
	all := append(pools, disks...)
	if len(all) == 0 {
		return ""
	}
	return all[0]
}

// EventKind is what happened to a disk or a pool.
type EventKind string

const (
	Mounted   EventKind = "mounted"
	Unmounted EventKind = "unmounted"
)

// Event is one change to what is mounted. Paths are the mount points.
type Event struct {
	Kind  EventKind
	Paths []string
}

// watchEvery is how often Watch looks.
var watchEvery = 5 * time.Second

// Watch tells On of the pools and disks that come and go, as an Unassigned
// Devices disk does while the array is started, until ctx ends. The first
// look only learns how things are.
func (f *Folders) Watch(ctx context.Context) {
	was := f.mounted()
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := f.mounted()
		minus := func(a, b []string) []string {
			return slices.DeleteFunc(slices.Clone(a), func(p string) bool { return slices.Contains(b, p) })
		}
		if gone := minus(was, now); len(gone) > 0 {
			f.On(Event{Unmounted, gone})
		}
		if come := minus(now, was); len(come) > 0 {
			f.On(Event{Mounted, come})
		}
		was = now
	}
}

// mounted are the places' mount points.
func (f *Folders) mounted() []string {
	var out []string
	t := f.mounts()
	for _, m := range t {
		if _, ok := t.at(m.dir); !ok {
			continue
		}
		if w := locate(m.dir); w.kind != "" && w.rest == "" {
			out = append(out, m.dir)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Close stops measuring, so that nothing under /mnt is held open once it
// returns.
func (f *Folders) Close() {
	f.mu.Lock()
	f.closed, f.queue = true, nil
	if f.cancel != nil {
		f.cancel()
	}
	f.mu.Unlock()
	for {
		f.mu.Lock()
		busy := f.busy
		f.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
