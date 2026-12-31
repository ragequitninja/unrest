// Package jobs keeps the backups and copies as the owner defined them, and
// works out what follows from them:
// when they run next, what restic keeps, what they come to. Running them
// is the runner's.
package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/feed"
)

// Job kinds, as events and the runner name them.
const (
	KindBackup = "backup"
	KindCopy   = "copy"
)

// Destinations is what jobs knows of the destinations.
type Destinations interface {
	// Destination returns its name and whether its recovery key is
	// confirmed saved; ok is false when there is none.
	Destination(id string) (name string, confirmed, ok bool)
}

// Folders is what jobs knows of the folders a backup includes.
type Folders interface {
	// Size is what was last measured under path; ok false when never measured.
	Size(path string) (bytes, files int64, measured time.Time, ok bool)
	// Want asks for paths to be measured in the background, again if stale.
	Want(paths ...string)
	// Describe is the folder as the owner knows it, its size left out.
	Describe(path string) Folder
	// Pickable refuses a folder that can't be added to a backup.
	Pickable(path string) error
}

// Apps is what jobs knows of the apps a backup includes.
type Apps interface {
	// Size is what the app's data came to when last measured, without
	// the folders in skip.
	Size(id string, skip []string) (bytes, files int64, ok bool)
	// First is the app's first container to start, "" when it isn't known.
	First(id string) string
}

// System is what this server's settings come to.
type System interface {
	Size() (bytes, files int64, ok bool)
}

// Runs is what the runner knows of the jobs.
type Runs interface {
	// Stored reports whether the backup has stored anything at the
	// destination.
	Stored(backupID, destinationID string) bool
	// LastRun is the job's last run as the contract's Run; untyped nil for
	// none.
	LastRun(kind, id string) any
	CopyState(id string) CopyState
	// Discard has what a removed backup stored deleted at the next tidy-up.
	Discard(backupID string) error
	// LastSize is what the backup's newest run at the destination read;
	// ok is false when it isn't known.
	LastSize(backupID, destinationID string) (bytes int64, ok bool)
}

// CopyState is what only the runner knows of a copy. An empty State is
// a copy it knows nothing of.
type CopyState struct {
	State       string
	Waiting     int
	WaitingSize int64
	Problem     string
	WaitingFor  string
	UpTo        time.Time
}

// Store holds the jobs. Its interfaces are set by the wiring; one left nil
// is not known.
type Store struct {
	// Zone is the server's time zone, in which schedules are kept.
	Zone         func() *time.Location
	Destinations Destinations
	Folders      Folders
	Apps         Apps
	System       System
	Runs         Runs
	// Suffix makes the random end of an id; tests set it.
	Suffix func() string

	conf *config.Store
	feed *feed.Feed
	now  func() time.Time

	mu      sync.Mutex
	data    file
	rev     int
	changed []func()
}

type file struct {
	Backups []Backup
	Copies  []Copy
	// Used is every backup id ever given, or found at a destination: what
	// was stored under it may still be there.
	Used []string
}

func (f file) clone() file {
	c := file{Used: slices.Clone(f.Used)}
	for _, b := range f.Backups {
		c.Backups = append(c.Backups, b.clone())
	}
	for _, x := range f.Copies {
		c.Copies = append(c.Copies, x.clone())
	}
	return c
}

// Open reads the jobs from conf.
func Open(conf *config.Store, out *feed.Feed) (*Store, error) {
	s := &Store{Suffix: suffix, conf: conf, feed: out, now: time.Now, Zone: func() *time.Location { return time.Local }}
	var err error
	if s.data, err = load(conf); err != nil {
		return nil, err
	}
	return s, nil
}

// Backups returns the backups in the order they were made.
func (s *Store) Backups() []Backup { return s.snapshot().Backups }

// Backup returns the backup with id.
func (s *Store) Backup(id string) (Backup, bool) {
	bs := s.Backups()
	i := slices.IndexFunc(bs, func(b Backup) bool { return b.ID == id })
	if i < 0 {
		return Backup{}, false
	}
	return bs[i], true
}

// Copies returns the copies in the order they were made.
func (s *Store) Copies() []Copy { return s.snapshot().Copies }

// Copy returns the copy with id.
func (s *Store) Copy(id string) (Copy, bool) {
	cs := s.Copies()
	i := slices.IndexFunc(cs, func(c Copy) bool { return c.ID == id })
	if i < 0 {
		return Copy{}, false
	}
	return cs[i], true
}

// Detach leaves the backups that go to the destination with none, so they
// stop running, and removes the copies from or to it.
func (s *Store) Detach(destinationID string) error {
	return s.edit(func(d *file) ([]change, error) {
		var ch []change
		for i, b := range d.Backups {
			if b.DestinationID == destinationID {
				d.Backups[i].DestinationID = ""
				ch = append(ch, change{KindBackup, b.ID, false})
			}
		}
		d.Copies = slices.DeleteFunc(d.Copies, func(c Copy) bool {
			gone := c.FromID == destinationID || c.ToID == destinationID
			if gone {
				ch = append(ch, change{KindCopy, c.ID, true})
			}
			return gone
		})
		return ch, nil
	})
}

// Used records backup ids found at a destination, so that a backup made here
// is never given one: its keep rule would remove the other's backups.
func (s *Store) Used(ids []string) error {
	return s.edit(func(d *file) ([]change, error) {
		for _, id := range ids {
			if !slices.Contains(d.Used, id) {
				d.Used = append(d.Used, id)
			}
		}
		return nil, nil
	})
}

// Touch publishes that what a job computes changed: its size, last run or
// state.
func (s *Store) Touch(kind, id string) { s.publish([]change{{kind, id, false}}) }

// FolderMeasured touches the backups that include path.
func (s *Store) FolderMeasured(path string) {
	var ch []change
	for _, b := range s.Backups() {
		if slices.Contains(b.Folders, path) {
			ch = append(ch, change{KindBackup, b.ID, false})
		}
	}
	s.publish(ch)
}

const (
	// SettingsTag marks this server's settings, beside the tag of the folder
	// they are of.
	SettingsTag = "unraid:settings"
	// SystemTag marks the settings of another kind of system.
	SystemTag = "system"
)

// AppTag is the tag of an app's or a virtual machine's backups.
func AppTag(id string) string {
	if strings.HasPrefix(id, VMPrefix) {
		return id
	}
	return "app:" + id
}

// BackupTag is the tag every snapshot of the backup carries.
func BackupTag(id string) string { return "backup:" + id }

// FolderKey stands for a folder in its tag, folder:<key>, since a path
// isn't safe in one.
func FolderKey(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return hex.EncodeToString(sum[:8])
}

func (s *Store) snapshot() file {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.clone()
}

type change struct {
	kind, id string
	removed  bool
}

// edit applies f to a copy of the jobs and saves the result. f may call the
// interfaces, which may call back here, so it runs without the lock, and
// again when another edit saved first.
func (s *Store) edit(f func(*file) ([]change, error)) error {
	for {
		s.mu.Lock()
		d, rev := s.data.clone(), s.rev
		s.mu.Unlock()
		ch, err := f(&d)
		if err != nil {
			return err
		}
		s.mu.Lock()
		if s.rev != rev {
			s.mu.Unlock()
			continue
		}
		if err := save(s.conf, d); err != nil {
			s.mu.Unlock()
			return err
		}
		s.data, s.rev = d, rev+1
		changed := slices.Clone(s.changed)
		s.mu.Unlock()
		s.publish(ch)
		for _, c := range changed {
			c()
		}
		return nil
	}
}

// OnChange calls f after every change to the jobs.
func (s *Store) OnChange(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changed = append(s.changed, f)
}

func (s *Store) publish(ch []change) {
	for _, c := range ch {
		typ := "job.changed"
		if c.removed {
			typ = "job.removed"
		}
		s.feed.Publish(typ, c.id, map[string]string{"kind": c.kind, "id": c.id})
	}
}

// destName is the destination's name for a sentence, its id when not known.
func (s *Store) destName(id string) string {
	if s.Destinations != nil {
		if name, _, ok := s.Destinations.Destination(id); ok {
			return name
		}
	}
	return id
}
