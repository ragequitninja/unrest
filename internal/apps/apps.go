// Package apps is Docker's containers and compose stacks as things to back up
// and put back: what each brings, stopping them and starting them again
// around their backup, and making them again after a restore.
package apps

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository"
)

// Definitions is where an app's app.json and inspect.json are in every
// backup, in a folder of the app's name. It is part of the format the backups
// are in, so it doesn't follow the plugin's name.
const Definitions = "/var/lib/unrest/apps"

// Volumes is where Docker keeps its volumes.
const Volumes = "/var/lib/docker/volumes"

// Docker's states.
const (
	On   = "on"
	Down = "down"
	Off  = "off"
)

// How an app is backed up.
const (
	Stop = "stop"
	Keep = "keep"
)

// Part kinds.
const (
	PartTemplate    = "template"
	PartProject     = "project"
	PartFolder      = "folder"
	PartVolume      = "volume"
	PartFiles       = "files"
	PartReads       = "reads"
	PartUnsupported = "unsupported"
)

// Docker is Docker's part in backups.
type Docker struct {
	State string `json:"state"`
	// Reason is, while Down, array or stopped.
	Reason string `json:"reason,omitempty"`
	// Starting is Down, but not for long: the array has just started, or
	// Docker has. A backup with apps waits for it.
	Starting bool `json:"-"`
}

// List is the contract's AppList.
type List struct {
	Docker Docker `json:"docker"`
	// VMs is Unraid's VM manager, whose machines are among Apps.
	VMs  Docker `json:"vms"`
	Apps []App  `json:"apps"`
}

// App is an app or a virtual machine a backup can hold: container:<name>, a
// stack's name, or vm:<name>.
type App struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Icon       bool     `json:"icon"`
	Installed  bool     `json:"installed"`
	Running    bool     `json:"running"`
	Containers []string `json:"containers"`
	// Images are what its containers were made from, by their names.
	Images    map[string]string `json:"images,omitempty"`
	Size      *int64            `json:"size,omitempty"`
	Files     *int64            `json:"files,omitempty"`
	Measured  *time.Time        `json:"measured,omitempty"`
	Parts     []Part            `json:"parts"`
	BackupIDs []string          `json:"backup_ids"`
}

// Part is something an app keeps, brought to a backup or not.
type Part struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Path   string `json:"path,omitempty"`
	Share  string `json:"share,omitempty"`
	Size   *int64 `json:"size,omitempty"`
	Files  *int64 `json:"files,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Mounts are where it is in the app's containers, first in the one it is of.
	Mounts []Mount `json:"mounts,omitempty"`
}

// Mount is a container that has a part.
type Mount struct {
	Container string `json:"container"`
	// Path is the folder it has, when that is only one inside the part.
	Path     string `json:"path,omitempty"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// Holders says which backups hold which apps.
type Holders interface {
	// AppBackups are the ids of the backups holding each app, by its id.
	AppBackups() map[string][]string
}

// Folders is what apps ask of this server's folders; folders.Folders is one.
type Folders interface {
	Label(path string) string
	Resolve(path string) (name string, part bool)
	Size(path string) (bytes, files int64, measured time.Time, ok bool)
	Want(paths ...string)
}

// How is how one backup reads an app.
type How struct {
	// Mode is Stop or Keep.
	Mode string
	// Commands are run with sh -c in the containers they are by, in the order
	// those start, before the app is read, or stopped to be read. The one by ""
	// is for the first container.
	Commands map[string]string
}

// Source is what a backup of an app reads.
type Source struct {
	// Title is its name as the owner knows it.
	Title string
	// Paths are what it brings, less what was asked to be left out, absolute
	// on this server, its folder in Definitions last. With Docker down they are
	// as they last were, and may not all be there.
	Paths []string
	// Live is whether Docker has it now, so Hold can stop it.
	Live bool
	// Unreadable are the parts it would bring and can't, with why.
	Unreadable []Part
	// Partial is whether one of those is only out of reach while Docker is
	// down.
	Partial bool
}

// ErrNoAnswer is Hold's and Restore's answer when Docker runs, or its
// containers do, and doesn't say what they do. Nothing was read or put back.
var ErrNoAnswer = errors.New("Docker didn't answer")

// NotRead is Hold's answer when it didn't call back, as nothing it could have
// read would do. Why is without a full stop.
type NotRead struct {
	Why string
	Err error
}

func (e *NotRead) Error() string {
	if e.Err == nil {
		return e.Why
	}
	return e.Why + ": " + e.Err.Error()
}

func (e *NotRead) Unwrap() error { return e.Err }

// ErrWaits is in start's answer while Docker doesn't run.
var ErrWaits = errors.New("it is started once Docker runs again")

// Told is a start error in whole sentences, with what the owner does about it.
func Told(start error) string {
	var said []string
	for line := range strings.Lines(start.Error()) {
		if line = strings.TrimSuffix(strings.TrimSpace(line), "."); line != "" {
			said = append(said, line)
		}
	}
	s := strings.Join(said, ". ") + "."
	if errors.Is(start, ErrWaits) || errors.Is(start, ErrNotRemade) || errors.Is(start, ErrStays) {
		return s
	}
	next := "Start it on the Docker page."
	if says := (interface{ Next() string })(nil); errors.As(start, &says) {
		next = says.Next()
	}
	return s + " " + next
}

// ErrStays is start's answer for an app that isn't to be started now, as the
// array or the daemon is stopping. What is held is written down, and Watch
// starts it once it can be.
var ErrStays = errors.New("it stays stopped until the array is started again")

// Options are what Apps works with. Holders and Folders are set before it is
// used.
type Options struct {
	Engine  docker.Engine
	Repo    *repository.Repository
	Feed    *feed.Feed
	Holders Holders
	Folders Folders
	// Host is where the server's paths are.
	Host folders.Host
	// Held is the file, in memory, of what a run has stopped. It outlives the
	// daemon and not the server, whose own autostart decides after that.
	Held string
}

// Apps is Docker's apps for backups. Its methods can be called from any
// goroutine, with Docker up or down. The hooks are set before Watch, and each
// may be nil.
type Apps struct {
	Options
	// Stays reports whether apps are to stay stopped for now.
	Stays func() bool
	// Mend puts right the restores of apps that were cut short, before any app
	// a run left stopped is started; held is whether one has stayed stopped
	// since. While it answers false nothing is started, and it is asked again.
	Mend func(held func(id string) bool) bool
	// Settled is told, for each app a run that is over left stopped, once it
	// was tried again, why it doesn't run, if it doesn't.
	Settled func(id string, start error)

	server *array.Array
	// opened is when the array was found started.
	opened time.Time

	// letting is held while apps are started again, or found and stopped.
	letting sync.Mutex
	mended  bool

	// holding is held to use held and mine.
	holding sync.Mutex
	held    map[string]hold
	// mine are the apps the runs of now hold.
	mine map[string]bool

	// asking is held while Docker is asked, so that a later answer isn't
	// replaced by an earlier one.
	asking sync.Mutex
	mu     sync.Mutex
	// cur is what Docker has, while it is followed.
	cur      *view
	followed bool
	kept     map[string]kept
}

// New returns the apps o's Docker has.
func New(o Options) *Apps {
	a := &Apps{Options: o, server: array.New(o.Host.Path("/")), opened: time.Now(), held: map[string]hold{}, mine: map[string]bool{}}
	a.readHeld()
	return a
}

// startsWithin is how long after the array has started Docker may still be on
// its way.
const startsWithin = 2 * time.Minute

// Docker is Docker's state. Off is turned off in Unraid's settings, for
// which nothing waits.
func (a *Apps) Docker() Docker {
	if a.look().up {
		return Docker{State: On}
	}
	switch st := a.server.Status().State; {
	case st != array.Started:
		return Docker{State: Down, Reason: "array", Starting: st == array.Starting}
	case a.settings()["DOCKER_ENABLED"] != "yes":
		return Docker{State: Off}
	}
	return Docker{State: Down, Reason: "stopped", Starting: time.Since(a.opened) < startsWithin || a.dockerStarting()}
}

// all are the apps Docker has, and those a backup holds that it had when last
// asked, by name.
func (a *Apps) all() (*view, []App) {
	v := a.look()
	held := a.Holders.AppBackups()
	var out []App
	for _, f := range v.apps {
		out = append(out, f.App)
	}
	for id, k := range a.keptApps() {
		if len(held[id]) > 0 && v.apps[id] == nil {
			out = append(out, a.offline(v, k).App)
		}
	}
	for i := range out {
		out[i].BackupIDs = append([]string{}, held[out[i].ID]...)
	}
	slices.SortFunc(out, func(x, y App) int {
		return cmp.Or(cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), cmp.Compare(x.ID, y.ID))
	})
	return v, out
}

// brings reports whether a part is backed up with its app.
func brings(kind string) bool {
	return slices.Contains([]string{PartTemplate, PartProject, PartFolder, PartVolume}, kind)
}

// app is one app in v, or as it was kept.
func (a *Apps) app(v *view, id string) (found, bool) {
	if f := v.apps[id]; f != nil {
		return *f, true
	}
	k, ok := a.keptApps()[id]
	if !ok || len(a.Holders.AppBackups()[id]) == 0 {
		return found{}, false
	}
	return a.offline(v, k), true
}

// List is the apps a backup can hold, by name; it asks for their parts to be
// measured.
func (a *Apps) List() List {
	_, all := a.all()
	out := List{Docker: a.Docker(), Apps: []App{}}
	for _, p := range all {
		var size, files int64
		var oldest time.Time
		sized := true
		p.Parts = slices.Clone(p.Parts)
		for i := range p.Parts {
			q := &p.Parts[i]
			if !brings(q.Kind) {
				continue
			}
			a.Folders.Want(q.Path)
			b, n, at, ok := a.Folders.Size(q.Path)
			if sized = sized && ok; ok {
				q.Size, q.Files = &b, &n
				size, files = size+b, files+n
				if oldest.IsZero() || at.Before(oldest) {
					oldest = at
				}
			}
		}
		if sized && !oldest.IsZero() {
			p.Size, p.Files, p.Measured = &size, &files, &oldest
		}
		out.Apps = append(out.Apps, p)
	}
	return out
}

func name(id string) string { return strings.TrimPrefix(id, "container:") }

// Title is an app's name, whether or not anything knows it.
func (a *Apps) Title(id string) string { return name(id) }

// Source is what a backup of an app reads, less the parts whose paths are in
// skip, asked just before it is read. The app's folder in Definitions is
// written afresh, with included false for what is skipped. An app Docker
// doesn't have is as it was last listed; one never listed is not found.
func (a *Apps) Source(id string, skip []string) (Source, error) {
	v := a.fresh()
	p, ok := a.app(v, id)
	if !ok {
		return Source{}, refuse.Missing("There is no app called " + name(id) + ".")
	}
	s := Source{Title: p.Name, Live: v.apps[id] != nil}
	for _, q := range p.Parts {
		switch {
		case brings(q.Kind) && !slices.Contains(skip, q.Path):
			s.Paths = append(s.Paths, q.Path)
		case q.Kind == PartUnsupported && q.Reason == inDocker:
			s.Partial = true
			s.Unreadable = append(s.Unreadable, q)
		case q.Kind == PartUnsupported && q.Reason != nameless:
			s.Unreadable = append(s.Unreadable, q)
		}
	}
	def := p.def
	def.Parts = slices.Clone(def.Parts)
	for i := range def.Parts {
		q := &def.Parts[i]
		q.Included = slices.ContainsFunc(s.Paths, func(p string) bool { return within(q.Path, p) })
	}
	inspect := p.inspect
	if s.Live {
		ctx, cancel := context.WithTimeout(context.Background(), askLimit)
		defer cancel()
		b, err := a.Engine.Inspect(ctx, p.Containers)
		if err != nil {
			return Source{}, err
		}
		inspect = b
		a.keepInspect(id, b)
	}
	dir := filepath.Join(Definitions, p.Name)
	if err := a.define(dir, def, inspect); err != nil {
		return Source{}, err
	}
	s.Paths = append(s.Paths, dir)
	return s, nil
}

// define writes app.json and inspect.json. They hold the apps' passwords.
func (a *Apps) define(dir string, def defined, inspect []byte) error {
	dir = a.Host.Path(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	app, err := json.MarshalIndent(def, "", "  ")
	if err != nil {
		return err
	}
	if len(inspect) == 0 {
		inspect = []byte("[]")
	}
	return errors.Join(os.WriteFile(filepath.Join(dir, "app.json"), append(app, '\n'), 0o600),
		os.WriteFile(filepath.Join(dir, "inspect.json"), inspect, 0o600))
}

// Live reports whether Docker has an app now, running or not.
func (a *Apps) Live(id string) bool { return a.look().apps[id] != nil }

// Keepers are the ids of the apps that keep their state in the folder at path,
// above it or below it, not of those that only write to a share there.
func (a *Apps) Keepers(path string) []string {
	path, _ = a.Folders.Resolve(path)
	_, all := a.all()
	var out []string
	for _, p := range all {
		if slices.ContainsFunc(p.Parts, func(q Part) bool {
			n, _ := a.Folders.Resolve(q.Path)
			return brings(q.Kind) && (within(n, path) || within(path, n))
		}) {
			out = append(out, p.ID)
		}
	}
	return out
}

func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// StateFolders are the folders apps write to, for the folder picker.
func (a *Apps) StateFolders() []folders.AppFolder {
	_, all := a.all()
	var out []folders.AppFolder
	for _, p := range all {
		for _, q := range p.Parts {
			if q.Kind == PartFolder || q.Kind == PartFiles {
				out = append(out, folders.AppFolder{Path: q.Path, App: p.Name})
			}
		}
	}
	return out
}

// First is the first container of an app to start, "" when it isn't known.
func (a *Apps) First(id string) string {
	if own, ok := strings.CutPrefix(id, "container:"); ok {
		return own
	}
	if p, ok := a.app(a.look(), id); ok && len(p.Containers) > 0 {
		return p.Containers[0]
	}
	return ""
}

// Size is what an app's parts but those in skip came to when last measured,
// ok only when all of them were; stale ones are measured again.
func (a *Apps) Size(id string, skip []string) (bytes, files int64, ok bool) {
	p, ok := a.app(a.look(), id)
	if !ok {
		return 0, 0, false
	}
	for _, q := range p.Parts {
		if brings(q.Kind) && !slices.Contains(skip, q.Path) {
			a.Folders.Want(q.Path)
			b, n, _, measured := a.Folders.Size(q.Path)
			bytes, files, ok = bytes+b, files+n, ok && measured
		}
	}
	return bytes, files, ok
}

// Never are Docker's own data on this server's pools and disks, its image or
// its folder, which no backup walks into.
func (a *Apps) Never() []string {
	if p := a.settings()["DOCKER_IMAGE_FILE"]; strings.HasPrefix(p, folders.Mnt+"/") {
		return []string{filepath.Clean(p)}
	}
	return nil
}
