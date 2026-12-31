package jobs

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
)

// How an app or a virtual machine is read. Keep is only for apps, Pause and
// Snapshot only for machines.
const (
	ModeStop     = "stop"
	ModeKeep     = "keep"
	ModePause    = "pause"
	ModeSnapshot = "snapshot"
)

// VMPrefix begins a virtual machine's id, and its tag.
const VMPrefix = "vm:"

// App is an app or a virtual machine a backup includes, and what is done with
// it while its data is read.
type App struct {
	// ID is container:<name>, a stack's name, or vm:<name>.
	ID   string `json:"id"`
	Mode string `json:"mode"`
	// Skip are the folders and volumes of its own the owner left out, by
	// their paths on this server. One it no longer has leaves out nothing.
	Skip []string `json:"skip,omitempty"`
	// Commands are run with sh -c in the containers they are by before it is
	// read. The one by "" is for the first container to start.
	Commands map[string]string `json:"commands,omitempty"`
}

// UnmarshalJSON also reads an app of a release that had one command for all of
// it, in the first container when it named none.
func (a *App) UnmarshalJSON(b []byte) error {
	type app App
	var was struct{ Command, Container string }
	if err := errors.Join(json.Unmarshal(b, (*app)(a)), json.Unmarshal(b, &was)); err != nil {
		return err
	}
	if was.Command != "" && a.Commands == nil {
		a.Commands = map[string]string{was.Container: was.Command}
	}
	return nil
}

// Backup is a backup as the owner defined it.
type Backup struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Settings bool   `json:"settings"`
	Apps     []App  `json:"apps"`
	// Folders are absolute and clean.
	Folders []string `json:"folders"`
	Exclude []string `json:"exclude"`
	// DestinationID is empty for a backup that goes nowhere yet.
	DestinationID string   `json:"destination_id,omitempty"`
	Schedule      Schedule `json:"schedule"`
	Keep          Keep     `json:"keep"`
	// ExtraOptions are added to each restic backup it runs.
	ExtraOptions string `json:"extra_options"`
	// Since is when it could first run: when it was made, or last given a
	// destination or something to back up.
	Since time.Time `json:"-"`
}

// Runs reports whether it has somewhere to go and something to back up.
func (b Backup) Runs() bool {
	return b.DestinationID != "" && (b.Settings || len(b.Apps) > 0 || len(b.Folders) > 0)
}

func (b Backup) clone() Backup {
	b.Apps, b.Folders, b.Exclude = slices.Clone(b.Apps), slices.Clone(b.Folders), slices.Clone(b.Exclude)
	return b
}

// BackupInput is the contract's BackupInput; what is nil is left as it is.
type BackupInput struct {
	Name          *string   `json:"name"`
	Settings      *bool     `json:"settings"`
	Apps          *[]App    `json:"apps"`
	Folders       *[]string `json:"folders"`
	Exclude       *[]string `json:"exclude"`
	DestinationID *string   `json:"destination_id"`
	// Schedule's fields left out stay as they are.
	Schedule     *Schedule `json:"schedule"`
	Keep         *Keep     `json:"keep"`
	ExtraOptions *string   `json:"extra_options"`
}

// Folder is a folder of a backup as the contract's BackupFolder has it.
type Folder struct {
	Path     string     `json:"path"`
	Kind     string     `json:"kind"`
	Label    string     `json:"label"`
	Size     *int64     `json:"size,omitempty"`
	Files    *int64     `json:"files,omitempty"`
	Measured *time.Time `json:"measured,omitempty"`
	// Apps write here, and it is read while they run.
	Apps []string `json:"apps,omitempty"`
	// Machines are the running virtual machines whose disks are here.
	Machines []string `json:"machines,omitempty"`
	// PartOfShare is the share a pool's or a disk's folder is part of.
	PartOfShare string `json:"part_of_share,omitempty"`
	Missing     bool   `json:"missing,omitempty"`
}

// BackupView is the contract's Backup: the definition and what follows
// from it.
type BackupView struct {
	Backup
	Folders    []Folder   `json:"folders"`
	Size       int64      `json:"size"`
	Files      int64      `json:"files"`
	LastSize   *int64     `json:"last_size,omitempty"`
	NotRunning string     `json:"not_running,omitempty"`
	NextRun    *time.Time `json:"next_run,omitempty"`
	LastRun    any        `json:"last_run,omitempty"`
}

const (
	maxName    = 60
	maxCommand = 2000
	maxOptions = 1000
)

func newBackup() Backup {
	return Backup{
		Apps: []App{}, Folders: []string{}, Exclude: []string{"*.tmp", ".Trash-*", "Thumbs.db", ".DS_Store"},
		Schedule: Schedule{Frequency: Daily, Every: 4, Time: "03:00", Day: "sunday"},
		Keep:     presets[Recommended],
	}
}

// ShowBackups returns the backups as the contract has them.
func (s *Store) ShowBackups() []BackupView {
	out := []BackupView{}
	for _, b := range s.Backups() {
		out = append(out, s.show(b))
	}
	return out
}

// ShowBackup returns the backup with id as the contract has it.
func (s *Store) ShowBackup(id string) (BackupView, error) {
	b, ok := s.Backup(id)
	if !ok {
		return BackupView{}, noBackup(id)
	}
	return s.show(b), nil
}

// CreateBackup makes a backup of in, with defaults for what it leaves out.
func (s *Store) CreateBackup(in BackupInput) (BackupView, error) {
	if in.Name == nil {
		return BackupView{}, refuse.Invalid("Give the backup a name.")
	}
	var made Backup
	err := s.edit(func(d *file) ([]change, error) {
		b := newBackup()
		if err := s.apply(d, &b, in); err != nil {
			return nil, err
		}
		b.ID, b.Since = s.newID(b.Name, d.Used), s.now().UTC()
		d.Backups = append(d.Backups, b)
		d.Used = append(d.Used, b.ID)
		made = b
		return []change{{KindBackup, b.ID, false}}, nil
	})
	if err != nil {
		return BackupView{}, err
	}
	return s.show(made), nil
}

// UpdateBackup changes the fields in gives. A new destination for a backup
// that has stored something at its own is refused unless changeDestination
// says the owner agreed to leave that behind.
func (s *Store) UpdateBackup(id string, in BackupInput, changeDestination bool) (BackupView, error) {
	var changed Backup
	err := s.edit(func(d *file) ([]change, error) {
		i := slices.IndexFunc(d.Backups, func(b Backup) bool { return b.ID == id })
		if i < 0 {
			return nil, noBackup(id)
		}
		b := d.Backups[i].clone()
		from, ran := b.DestinationID, b.Runs()
		if err := s.apply(d, &b, in); err != nil {
			return nil, err
		}
		if !ran && b.Runs() {
			b.Since = s.now().UTC()
		}
		ch := []change{{KindBackup, id, false}}
		if b.DestinationID != from && from != "" {
			// Going nowhere for now leaves nothing behind: going back carries on.
			if b.DestinationID != "" && !changeDestination && s.Runs != nil && s.Runs.Stored(id, from) {
				return nil, refuse.Conflict(fmt.Sprintf("%s's backups so far stay on %s, and it starts again on %s. Confirm the change first.",
					b.Name, s.destName(from), s.destName(b.DestinationID)))
			}
			// A copy takes only backups made to its From.
			for j, c := range d.Copies {
				if c.FromID == from && slices.Contains(c.BackupIDs, id) {
					d.Copies[j].BackupIDs = slices.DeleteFunc(c.BackupIDs, func(x string) bool { return x == id })
					ch = append(ch, change{KindCopy, c.ID, false})
				}
			}
		}
		d.Backups[i] = b
		changed = b
		return ch, nil
	})
	if err != nil {
		return BackupView{}, err
	}
	return s.show(changed), nil
}

// RemoveBackup removes the backup. What it stored stays, kept by its rules,
// unless deleteStored, when the runner is told to delete it.
func (s *Store) RemoveBackup(id string, deleteStored bool) error {
	err := s.edit(func(d *file) ([]change, error) {
		i := slices.IndexFunc(d.Backups, func(b Backup) bool { return b.ID == id })
		if i < 0 {
			return nil, noBackup(id)
		}
		d.Backups = slices.Delete(d.Backups, i, i+1)
		ch := []change{{KindBackup, id, true}}
		for j, c := range d.Copies {
			if slices.Contains(c.BackupIDs, id) {
				d.Copies[j].BackupIDs = slices.DeleteFunc(c.BackupIDs, func(x string) bool { return x == id })
				ch = append(ch, change{KindCopy, c.ID, false})
			}
		}
		return ch, nil
	})
	if err != nil || !deleteStored || s.Runs == nil {
		return err
	}
	if err := s.Runs.Discard(id); err != nil {
		return fmt.Errorf("having what %s stored deleted: %w", id, err)
	}
	return nil
}

// apply sets in's fields on b and checks the result against the other
// backups in d.
func (s *Store) apply(d *file, b *Backup, in BackupInput) error {
	if in.Name != nil {
		b.Name = strings.TrimSpace(*in.Name)
		switch {
		case b.Name == "":
			return refuse.Invalid("Give the backup a name.")
		case utf8.RuneCountInString(b.Name) > maxName:
			return refuse.Invalid("A backup's name is at most 60 characters.")
		case slices.ContainsFunc(d.Backups, func(o Backup) bool { return o.ID != b.ID && strings.EqualFold(o.Name, b.Name) }):
			return refuse.Invalid(fmt.Sprintf("There is already a backup called %s.", b.Name))
		}
	}
	if in.Settings != nil {
		b.Settings = *in.Settings
	}
	if in.Apps != nil {
		b.Apps = slices.Clone(*in.Apps)
		for i, a := range b.Apps {
			name, vm := strings.CutPrefix(a.ID, VMPrefix)
			switch {
			case a.ID == "" || vm && name == "":
				return refuse.Invalid("Each app needs its name.")
			case vm && (strings.ContainsAny(name, "/,") || name == "." || name == ".."):
				return refuse.Invalid(fmt.Sprintf("%s has a character in its name that a backup can't be found by. Rename the virtual machine without it.", name))
			case vm && a.Mode != ModeStop && a.Mode != ModePause && a.Mode != ModeSnapshot:
				return refuse.Invalid(fmt.Sprintf("%s is shut down, paused or read from a snapshot while it is backed up.", name))
			case vm && len(a.Commands) > 0:
				return refuse.Invalid(fmt.Sprintf("No command can be run in %s, as it is a virtual machine.", name))
			case !vm && a.Mode != ModeStop && a.Mode != ModeKeep:
				return refuse.Invalid(fmt.Sprintf("%s is either stopped while it is backed up or kept running.", a.ID))
			case slices.ContainsFunc(b.Apps[:i], func(o App) bool { return o.ID == a.ID }):
				return refuse.Invalid(fmt.Sprintf("%s is in this backup twice.", a.ID))
			case slices.ContainsFunc(a.Skip, func(p string) bool { return !path.IsAbs(p) || path.Clean(p) != p }):
				return refuse.Invalid(fmt.Sprintf("What %s leaves out is named by its folder on this server.", a.ID))
			}
			for in, c := range a.Commands {
				if utf8.RuneCountInString(c) > maxCommand || strings.Contains(c, "\x00") {
					return refuse.Invalid(fmt.Sprintf("The command before %s's backup is at most 2,000 characters.", cmp.Or(in, a.ID)))
				}
			}
			b.Apps[i].Commands = maps.Clone(a.Commands)
			maps.DeleteFunc(b.Apps[i].Commands, func(_, c string) bool { return strings.TrimSpace(c) == "" })
			skip := slices.Clone(a.Skip)
			slices.Sort(skip)
			b.Apps[i].Skip = slices.Compact(skip)
		}
	}
	if in.Folders != nil {
		if err := s.setFolders(b, *in.Folders); err != nil {
			return err
		}
	}
	if in.Exclude != nil {
		b.Exclude = slices.Clone(*in.Exclude)
		for i, e := range b.Exclude {
			switch {
			case strings.TrimSpace(e) == "":
				return refuse.Invalid("An exclusion can't be empty.")
			case strings.ContainsFunc(e, unicode.IsControl):
				return refuse.Invalid("An exclusion is one line of text.")
			case slices.Contains(b.Exclude[:i], e):
				return refuse.Invalid(fmt.Sprintf("%s is excluded twice.", e))
			}
		}
	}
	if in.DestinationID != nil && *in.DestinationID != b.DestinationID {
		if err := s.usable(*in.DestinationID); *in.DestinationID != "" && err != nil {
			return err
		}
		b.DestinationID = *in.DestinationID
	}
	if in.Schedule != nil {
		b.Schedule = in.Schedule.over(b.Schedule)
		if err := b.Schedule.validate(); err != nil {
			return err
		}
	}
	if in.Keep != nil {
		k, err := in.Keep.set(false)
		if err != nil {
			return err
		}
		b.Keep = k
	}
	if in.ExtraOptions != nil {
		o, err := extraOptions(*in.ExtraOptions, restic.SplitBackupOptions, "backup")
		if err != nil {
			return err
		}
		b.ExtraOptions = o
	}
	return nil
}

// extraOptions checks a job's extra options with split, which knows what
// restic takes for what the job runs.
func extraOptions(s string, split func(string) ([]string, error), job string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxOptions {
		return "", refuse.Invalid("The extra options are too long: 1,000 characters at most.")
	}
	if _, err := split(s); err != nil {
		var oe *restic.OptionError
		if !errors.As(err, &oe) {
			return "", refuse.Invalid(err.Error())
		}
		if oe.Taken {
			return "", refuse.Invalid(oe.Option + " is set by this server itself, so it can't be an extra option.")
		}
		return "", refuse.Invalid(fmt.Sprintf("%s isn't an option a %s can have.", oe.Option, job))
	}
	return s, nil
}

func (s *Store) setFolders(b *Backup, paths []string) error {
	label := func(p string) string {
		if s.Folders == nil {
			return p
		}
		return s.Folders.Describe(p).Label
	}
	had := b.Folders
	b.Folders = make([]string, 0, len(paths))
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return refuse.Invalid(fmt.Sprintf("%s isn't a full path, from /.", p))
		}
		p = filepath.Clean(p)
		for _, o := range b.Folders {
			switch {
			case o == p:
				return refuse.Invalid(fmt.Sprintf("%s is in this backup twice.", label(p)))
			case inside(p, o):
				return refuse.Invalid(fmt.Sprintf("%s is already in this backup, with everything in it.", label(o)))
			case inside(o, p):
				return refuse.Invalid(fmt.Sprintf("%s is inside %s, which is backed up with everything in it.", label(o), label(p)))
			}
		}
		if s.Folders != nil && !slices.Contains(had, p) {
			if err := s.Folders.Pickable(p); err != nil {
				return err
			}
		}
		b.Folders = append(b.Folders, p)
	}
	return nil
}

// inside reports whether path is below dir.
func inside(path, dir string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// usable refuses a destination there isn't, or whose recovery key isn't
// saved yet.
func (s *Store) usable(id string) error {
	if s.Destinations == nil {
		return nil
	}
	name, confirmed, ok := s.Destinations.Destination(id)
	switch {
	case !ok:
		return refuse.Invalid(fmt.Sprintf("There is no destination %s.", id))
	case !confirmed:
		return refuse.Conflict(fmt.Sprintf("%s can't be used until you confirm its recovery key is saved.", name))
	}
	return nil
}

// newID makes an id from name, safe in a tag and a path, that was never
// given before. Its end is random, so that two servers sharing a destination
// don't both have a backup called nightly there.
func (s *Store) newID(name string, used []string) string {
	base := Slug(name)
	if base == "" {
		base = "backup"
	}
	for {
		id := base
		if end := s.Suffix(); end != "" {
			id += "-" + end
		}
		if !slices.Contains(used, id) {
			return id
		}
	}
}

func suffix() string { return strings.ToLower(rand.Text()[:4]) }

// ServerID makes the id every backup of the server called name carries as its
// host.
func ServerID(name string) string {
	base := Slug(name)
	if base == "" {
		base = "server"
	}
	return base + "-" + suffix()
}

// Slug is name in a-z, 0-9 and dashes.
func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	return b.String()
}

func noBackup(id string) error { return refuse.Missing(fmt.Sprintf("There is no backup %s.", id)) }

// named are a's commands, that of its first container by its name when that is
// known.
func (s *Store) named(a App) map[string]string {
	c, ok := a.Commands[""]
	if !ok {
		return a.Commands
	}
	first := s.Apps.First(a.ID)
	if first == "" || a.Commands[first] != "" {
		return a.Commands
	}
	out := maps.Clone(a.Commands)
	delete(out, "")
	out[first] = c
	return out
}

// show adds what b comes to, when it runs next and how it last ran.
func (s *Store) show(b Backup) BackupView {
	v := BackupView{Backup: b, Folders: []Folder{}}
	for _, p := range b.Folders {
		f := Folder{Path: p, Kind: "folder", Label: p}
		if s.Folders != nil {
			f = s.Folders.Describe(p)
			if n, files, at, ok := s.Folders.Size(p); ok {
				at = at.UTC()
				f.Size, f.Files, f.Measured = &n, &files, &at
				v.Size += n
				v.Files += files
			}
		}
		v.Folders = append(v.Folders, f)
	}
	if s.Folders != nil && len(b.Folders) > 0 {
		s.Folders.Want(b.Folders...)
	}
	if b.Settings && s.System != nil {
		if n, files, ok := s.System.Size(); ok {
			v.Size += n
			v.Files += files
		}
	}
	if s.Apps != nil {
		v.Apps = slices.Clone(b.Apps)
		for i, a := range b.Apps {
			v.Apps[i].Commands = s.named(a)
			if n, files, ok := s.Apps.Size(a.ID, a.Skip); ok {
				v.Size += n
				v.Files += files
			}
		}
	}
	switch {
	case !b.Settings && len(b.Apps) == 0 && len(b.Folders) == 0:
		v.NotRunning = "nothing_included"
	case b.DestinationID == "":
		v.NotRunning = "no_destination"
	default:
		next := b.Schedule.Next(s.now(), s.Zone()).UTC()
		v.NextRun = &next
	}
	if s.Runs != nil {
		v.LastRun = s.Runs.LastRun(KindBackup, b.ID)
		if n, ok := s.Runs.LastSize(b.ID, b.DestinationID); ok {
			v.LastSize = &n
		}
	}
	return v
}
