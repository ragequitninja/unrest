package folders

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/refuse"
)

// Purpose is what the folder picker chooses a folder for.
type Purpose string

const (
	ForBackup  Purpose = "backup"
	ForRestore Purpose = "restore"
	ForData    Purpose = "data"
)

// Reason is why a folder can't be chosen, or what happens when it is.
type Reason string

const (
	ChooseDeeper Reason = "choose_deeper"
	InBackup     Reason = "in_backup"
	HoldsBackups Reason = "holds_backups"
	SystemData   Reason = "system_data"
	AppData      Reason = "app_data"
	NotOnDisk    Reason = "not_on_disk"
	NotThere     Reason = "not_there"
	// These can be chosen all the same.
	Remote      Reason = "remote"
	AppWrites   Reason = "app_writes"
	PartOfShare Reason = "part_of_share"
)

// Pick is whether a folder can be chosen, and what there is to say about it.
type Pick struct {
	Pickable bool   `json:"pickable"`
	Reason   Reason `json:"reason,omitempty"`
	// Text is Reason in the owner's words.
	Text  string   `json:"text,omitempty"`
	Share string   `json:"share,omitempty"`
	Apps  []string `json:"apps,omitempty"`
}

// Folder is a folder in the picker.
type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Pick
}

// List is one level of the picker: a folder and the folders in it.
type List struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	Pick
	Folders []Folder `json:"folders"`
}

// rules are what the picker judges a folder by, every path by its
// resolved name.
type rules struct {
	purpose              Purpose
	backup, dests, never []string
	appdata              string
	writers              []user
}

func (f *Folders) rules(t table, purpose Purpose, backupID string) rules {
	names := func(paths []string) []string {
		out := make([]string, len(paths))
		for i, p := range paths {
			out[i], _ = f.resolve(t, p)
		}
		return out
	}
	r := rules{purpose: purpose, never: names(f.system())}
	if purpose == ForBackup {
		r.writers = f.writers(t)
		if p := f.appdata(); p != "" {
			r.appdata, _ = f.resolve(t, p)
		}
	}
	if f.Backups != nil && backupID != "" && purpose == ForBackup {
		r.backup = names(f.Backups.BackupFolders(backupID))
	}
	if f.Destinations != nil {
		r.dests = names(f.Destinations.DestinationFolders())
	}
	return r
}

const (
	deeper      = "Choose a folder in it."
	appdataText = "Containers keep their data here. Add the containers instead, so they are stopped while it is read."
)

// barred is why nothing may be done with the folder p, which leads to at, a
// path without links; empty when there is no reason.
func (f *Folders) barred(t table, r rules, p, at string) Pick {
	name, _ := f.name(t, at)
	in := func(dirs []string) bool {
		return slices.ContainsFunc(dirs, func(d string) bool { return within(name, d) })
	}
	w, to := locate(p), locate(at)
	switch {
	case in(r.dests):
		return Pick{Reason: HoldsBackups, Text: "Backups are stored here."}
	case in(r.never):
		return Pick{Reason: SystemData, Text: "This is the system's own data."}
	case w.kind == "" || to.kind == "":
		return Pick{Reason: ChooseDeeper, Text: deeper}
	case r.purpose == ForData && (w.kind == kindShare || w.kind == kindRemote):
		return Pick{Reason: NotOnDisk, Text: "Choose a folder on a pool or a disk."}
	case to.rest == "" && to.kind != kindShare && to.kind != kindRemote:
		return Pick{Reason: ChooseDeeper, Text: deeper}
	case r.purpose == ForBackup:
		return Pick{}
	case to.kind == kindRemote:
		return Pick{Reason: NotOnDisk, Text: "It is on another server. Choose a folder in a share, on a pool or on a disk."}
	case t.holding(at).readOnly:
		return Pick{Reason: NotOnDisk, Text: "It can be read and not written to."}
	}
	if r.purpose == ForData {
		if why := f.unfit(t, at); why != "" {
			return Pick{Reason: NotOnDisk, Text: why}
		}
	}
	return Pick{}
}

// unfit is why the data folder can't be kept at p, on a pool or a disk; "" when
// it can.
func (f *Folders) unfit(t table, p string) string {
	switch m := t.holding(p); {
	case m.readOnly:
		return "It can be read and not written to."
	case m.far() || slices.Contains(memory, m.fstype):
		return "Choose a folder on a pool or a disk."
	case f.moved(p):
		return "The mover takes this share's files to another disk. Choose a share that stays on one pool."
	}
	return ""
}

// judge decides p, which leads to at.
func (f *Folders) judge(t table, r rules, p, at string) Pick {
	if pk := f.barred(t, r, p, at); pk.Reason != "" {
		return pk
	}
	if r.purpose != ForBackup {
		return Pick{Pickable: true}
	}
	name, part := f.name(t, at)
	to := locate(at)
	switch {
	case slices.ContainsFunc(r.backup, func(d string) bool { return within(name, d) }):
		return Pick{Reason: InBackup, Text: "It is in this backup already."}
	case r.appdata != "" && within(name, r.appdata):
		return Pick{Reason: AppData, Text: appdataText}
	case to.kind != kindDevice && to.kind != kindRemote && inSystem(name):
		return Pick{Reason: SystemData, Text: "Docker's, the VM manager's and this plugin's own data. It is never backed up."}
	case to.kind == kindRemote || t.holding(at).remote():
		return Pick{Pickable: true, Reason: Remote, Text: "It is on another server and is read over the network."}
	}
	if apps := among(r.writers, name); len(apps) > 0 {
		verb := " writes here. It is read while it runs."
		if len(apps) > 1 {
			verb = " write here. It is read while they run."
		}
		return Pick{Pickable: true, Reason: AppWrites, Text: strings.Join(apps, ", ") + verb, Apps: apps}
	}
	if part {
		share := shareOf(name)
		return Pick{Pickable: true, Reason: PartOfShare, Text: "Only the part of " + share + " that is here.", Share: share}
	}
	return Pick{Pickable: true}
}

// inSystem reports whether name is the share for the system's own data, or in
// it.
func inSystem(name string) bool {
	w := locate(name)
	if w.kind == kindShare {
		return w.name == systemShare
	}
	return within(w.rest, systemShare)
}

// List lists the folders in p, for the picker: /mnt has the places, and
// hidden folders and links are left out. backupID, which may be empty, is the
// backup being changed.
func (f *Folders) List(p string, purpose Purpose, backupID string) (List, error) {
	t := f.mounts()
	r := f.rules(t, purpose, backupID)
	if p == Mnt {
		return f.top(t, r), nil
	}
	if err := f.reachable(t, p); err != nil {
		return List{}, err
	}
	at, err := f.leads(t, p)
	if err != nil {
		return List{}, err
	}
	entries, err := os.ReadDir(f.host.Path(at))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return List{}, refuse.Missing(fmt.Sprintf("There is no folder %s.", f.Label(p)))
	}
	if err != nil {
		return List{}, fmt.Errorf("listing %s: %w", p, err)
	}
	out := List{Path: p, Label: f.Label(p), Pick: f.judge(t, r, p, at), Folders: []Folder{}}
	if p == User {
		out.Label = "Shares"
		for _, n := range f.shares() {
			c := path.Join(p, n)
			if f.available(t, c) {
				out.Folders = append(out.Folders, Folder{Name: n, Path: c, Pick: f.judge(t, r, c, f.follow(c).path)})
			}
		}
		entries = nil
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		c := path.Join(p, e.Name())
		out.Folders = append(out.Folders, Folder{Name: e.Name(), Path: c, Pick: f.judge(t, r, c, path.Join(at, e.Name()))})
	}
	slices.SortFunc(out.Folders, func(a, b Folder) int { return natural(a.Name, b.Name) })
	return out, nil
}

// top is the picker's first level: the shares, then the pools and disks.
func (f *Folders) top(t table, r rules) List {
	out := List{Path: Mnt, Label: "This server", Pick: f.judge(t, r, Mnt, Mnt), Folders: []Folder{}}
	pl := f.Places()
	for _, l := range [][]Place{pl.Shares, pl.Pools, pl.Disks, pl.Devices} {
		for _, p := range l {
			out.Folders = append(out.Folders, Folder{Name: p.Label, Path: p.Path, Pick: f.judge(t, r, p.Path, f.follow(p.Path).path)})
		}
	}
	if r.purpose == ForBackup {
		for _, m := range t {
			if w := locate(m.dir); w.kind == kindRemote && w.rest == "" && !slices.ContainsFunc(out.Folders, func(x Folder) bool { return x.Path == m.dir }) {
				out.Folders = append(out.Folders, Folder{Name: w.name, Path: m.dir, Pick: f.judge(t, r, m.dir, m.dir)})
			}
		}
	}
	return out
}

// reachable refuses p unless it is a place's path, or a folder's in one, and
// what it is on is mounted.
func (f *Folders) reachable(t table, p string) error {
	if !path.IsAbs(p) || path.Clean(p) != p {
		return refuse.Invalid(fmt.Sprintf("%q isn't a folder's full path.", p))
	}
	w := locate(p)
	if w.kind == "" && p != User {
		return refuse.Invalid(outside(p))
	}
	if p == User {
		if _, ok := t.at(User); ok {
			return nil
		}
	} else if f.available(t, p) {
		return nil
	}
	return f.away(p)
}

func outside(p string) string { return p + " isn't in a share, a pool or a disk." }

// away is why p can't be reached while what it is on isn't mounted.
func (f *Folders) away(p string) error {
	w := locate(p)
	started := f.State() == array.Started
	if to, ok := f.exclusive(w.name); ok && w.kind == kindShare && started {
		return refuse.Conflict(fmt.Sprintf("The share %s is on the %s, which isn't mounted.", w.name, lowerFirst(f.placeLabel(locate(to)))))
	}
	switch {
	case w.kind == kindDevice, w.kind == kindRemote:
		return refuse.Conflict(fmt.Sprintf("%s isn't mounted.", w.name))
	case !started:
		return refuse.Conflict("The array is stopped. Start it to see its folders.")
	case w.kind == kindShare || p == User:
		return refuse.Conflict("The shares aren't there: user shares are off in Unraid's settings, or failed to start.")
	}
	return refuse.Conflict(fmt.Sprintf("There is no %s.", f.Label(w.root)))
}

func lowerFirst(s string) string { return strings.ToLower(s[:1]) + s[1:] }

// leads is the folder p leads to through its links, once that is one a backup
// may read and is there. For a p that is no link and isn't there it is p.
func (f *Folders) leads(t table, p string) (string, error) {
	to := f.follow(p)
	label, link := f.Label(p), "is a link"
	if !to.self {
		link = "is reached by a link"
	}
	switch w := locate(to.path); {
	case errors.Is(to.err, syscall.ELOOP):
		return "", refuse.Conflict(label + " is a link that leads back to itself, so there is nothing in it to read. Remove the link and put the folder back, or take it out of the backup.")
	case to.err != nil:
		return "", refuse.Unavailable(fmt.Sprintf("%s can't be read now: %s. Look at its disk on the Main page.", label, plain(to.err)))
	case !to.linked:
		return to.path, nil
	case w.kind == "":
		return "", refuse.Conflict(fmt.Sprintf("%s %s to %s now, which isn't in a share, a pool or a disk. Put the folder itself back, or take it out of the backup.", label, link, to.path))
	case !f.available(t, to.path):
		return "", refuse.Conflict(fmt.Sprintf("%s %s to %s, which isn't there now because its disk isn't mounted. Mount the disk, or take the folder out of the backup.", label, link, f.Label(to.path)))
	case !to.there:
		return "", refuse.Missing(fmt.Sprintf("%s %s to %s, which isn't there any more. Put that folder back, or take this one out of the backup.", label, link, f.Label(to.path)))
	}
	return to.path, nil
}

// plain is err without the path it is about.
func plain(err error) string {
	var p *fs.PathError
	if errors.As(err, &p) {
		err = p.Err
	}
	return err.Error()
}

// Allowed refuses a folder no backup may read: one that isn't in a share, a
// pool or a disk, with its links followed, or that is the system's own or a
// destination's. Its text says which folder, what is wrong and what to do, for a
// run to show as it is. A folder that isn't there, or whose pool or disk isn't,
// is judged by its path alone.
func (f *Folders) Allowed(p string) error {
	_, err := f.allowed(f.mounts(), path.Clean(p), false)
	return err
}

// AllowedPart is Allowed for what an app or a virtual machine brings, which can
// be a file.
func (f *Folders) AllowedPart(p string) error {
	_, err := f.allowed(f.mounts(), path.Clean(p), true)
	return err
}

func (f *Folders) allowed(t table, p string, file bool) (at string, err error) {
	if locate(p).kind == "" {
		return "", refuse.Invalid(outside(p) + " Choose a folder in one.")
	}
	at = p
	if f.available(t, p) {
		if at, err = f.leads(t, p); err != nil {
			return "", err
		}
		if fi, err := os.Lstat(f.host.Path(at)); err == nil && !fi.IsDir() && !file {
			return "", refuse.Invalid(f.Label(p) + " is a file. Choose the folder it is in.")
		}
	}
	if pk := f.barred(t, f.rules(t, ForBackup, ""), p, at); pk.Reason != "" {
		return "", f.cant(p, pk)
	}
	return at, nil
}

// cant refuses p for a backup in words that stand by themselves.
func (f *Folders) cant(p string, pk Pick) error {
	todo := " Take it out of the backup, or choose another folder."
	if pk.Reason == ChooseDeeper || pk.Reason == AppData {
		todo = ""
	}
	return refuse.Invalid(f.Label(p) + " can't be backed up. " + pk.Text + todo)
}

// Pickable refuses a folder the owner can't add to a backup: what Allowed
// refuses, the apps' and the system's shares, and what isn't there.
func (f *Folders) Pickable(p string) error {
	t := f.mounts()
	p = path.Clean(p)
	at, err := f.allowed(t, p, false)
	if err != nil {
		return err
	}
	if pk := f.judge(t, f.rules(t, ForBackup, ""), p, at); !pk.Pickable {
		return f.cant(p, pk)
	}
	if !f.available(t, p) {
		return f.away(p)
	}
	return f.missing(p)
}

// missing refuses p when it isn't there, telling a share from a folder in one.
func (f *Folders) missing(p string) error {
	if f.follow(p).there {
		return nil
	}
	if share, isNew := f.newShare(p); isNew {
		return refuse.Missing(fmt.Sprintf("There is no share %s.", share))
	}
	return refuse.Missing(fmt.Sprintf("There is no folder %s.", f.Label(p)))
}

// newShare reports whether making p would make a share: a folder at the top of
// /mnt/user, a pool or an array disk is one, with what Unraid gives a share by
// itself for its settings, so others on the network might get to it.
func (f *Folders) newShare(p string) (share string, ok bool) {
	w := locate(p)
	switch w.kind {
	case kindShare:
		share = w.name
	case kindPool, kindArray:
		share, _, _ = strings.Cut(w.rest, "/")
	}
	if share == "" {
		return "", false
	}
	_, err := os.Lstat(f.host.Path(path.Join(User, share)))
	if w.kind != kindShare && err != nil {
		_, err = os.Lstat(f.host.Path(path.Join(w.root, share)))
	}
	return share, errors.Is(err, fs.ErrNotExist)
}

// Makes refuses p when making it would make a new share. One that is there, or
// goes in a share that is, is fine.
func (f *Folders) Makes(p string) error {
	if share, isNew := f.newShare(path.Clean(p)); isNew {
		return refuse.Invalid(fmt.Sprintf("There is no share %s, and a new folder there would become one, which others on the network might see. Make the share on the Shares page first, or choose a folder in a share that is there.", share))
	}
	return nil
}

// Target refuses a folder a restore can't write in. One that isn't there yet
// is fine inside a share, a pool's folder or a disk's.
func (f *Folders) Target(p string) error {
	return f.fits(p, ForRestore, "Nothing can be restored into ")
}

// DataFolder refuses a folder the plugin's data can't be kept in.
func (f *Folders) DataFolder(p string) error {
	return f.fits(p, ForData, "The history can't be kept in ")
}

func (f *Folders) fits(p string, purpose Purpose, not string) error {
	t := f.mounts()
	if err := f.reachable(t, p); err != nil {
		return err
	}
	to := f.follow(p)
	if to.err != nil || to.linked {
		// Anyone who can write above it could turn the link elsewhere.
		return refuse.Conflict(not + f.Label(p) + ", because there is a link on the way to it. Choose the folder it leads to.")
	}
	r := f.rules(t, purpose, "")
	if purpose == ForData {
		own := make([]string, len(f.Own))
		for i, o := range f.Own {
			own[i], _ = f.resolve(t, o)
		}
		r.never = slices.DeleteFunc(r.never, func(n string) bool { return slices.Contains(own, n) })
	}
	if pk := f.judge(t, r, p, to.path); !pk.Pickable {
		return refuse.Invalid(not + f.Label(p) + ". " + pk.Text)
	}
	return f.Makes(p)
}

// Root is the folder of the owner's files that p, a restore's target, is in:
// its share, its pool or its disk, or where Docker keeps its volumes; false
// when it is in none. Anyone who can write below it could have put a link
// there; the root's own path is the server's.
func (f *Folders) Root(p string) (string, bool) {
	switch w := locate(p); {
	case w.kind == kindShare && w.rest == "":
		return User, true
	case w.kind != "" && w.kind != kindRemote && w.rest != "":
		return w.root, true
	}
	for _, v := range []string{"/var/lib/docker/volumes", "/etc/libvirt/qemu/nvram", "/etc/libvirt/qemu/swtpm/tpm-states"} {
		if p != v && within(p, v) {
			return v, true
		}
	}
	return "", false
}

// Make makes the folder p, for a restore to go into or to keep the data in,
// owned as its parent is.
func (f *Folders) Make(p string) (Folder, error) {
	parent := path.Dir(p)
	t := f.mounts()
	if err := f.reachable(t, p); err != nil {
		return Folder{}, err
	}
	w := locate(p)
	if w.rest == "" {
		return Folder{}, refuse.Invalid("A share is made on the Shares page. Make a folder in one.")
	}
	name := path.Base(p)
	if err := checkName(name); err != nil {
		return Folder{}, err
	}
	if err := f.Makes(p); err != nil {
		return Folder{}, err
	}
	in := f.follow(parent)
	if in.err != nil || in.linked {
		return Folder{}, refuse.Conflict(fmt.Sprintf("There is a link on the way to %s. Make the folder where it leads.", f.Label(parent)))
	}
	at := path.Join(in.path, name)
	fi, err := os.Lstat(f.host.Path(in.path))
	if err != nil || !fi.IsDir() {
		return Folder{}, refuse.Missing(fmt.Sprintf("There is no folder %s to make it in.", f.Label(parent)))
	}
	if t.holding(at).readOnly {
		return Folder{}, refuse.Conflict(f.Label(parent) + " can be read and not written to.")
	}
	err = os.Mkdir(f.host.Path(at), 0o777)
	if errors.Is(err, fs.ErrExist) {
		return Folder{}, refuse.Conflict(fmt.Sprintf("%s is already there.", f.Label(p)))
	}
	if err != nil {
		return Folder{}, fmt.Errorf("making %s: %w", p, err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		_ = os.Lchown(f.host.Path(at), int(st.Uid), int(st.Gid))
	}
	return Folder{Name: name, Path: p, Pick: f.judge(t, f.rules(t, ForRestore, ""), p, at)}, nil
}

// checkName refuses a name a file system or an SMB client won't take.
func checkName(name string) error {
	base, _, _ := strings.Cut(strings.ToUpper(name), ".")
	switch {
	case name == "" || name == "." || name == "..":
		return refuse.Invalid("Give the folder a name.")
	case !utf8.ValidString(name):
		return refuse.Invalid("That name has characters that aren't text.")
	case len(name) > 255:
		return refuse.Invalid("That name is too long.")
	case strings.ContainsAny(name, `/\:*?"<>|`):
		return refuse.Invalid(`A folder's name can't have / \ : * ? " < > or | in it.`)
	case strings.ContainsFunc(name, unicode.IsControl):
		return refuse.Invalid("A folder's name can't have control characters in it.")
	case strings.HasPrefix(name, "."):
		return refuse.Invalid("A folder's name can't start with a full stop: the folder would be hidden.")
	case strings.HasSuffix(name, " ") || strings.HasSuffix(name, "."):
		return refuse.Invalid("A folder's name can't end with a space or a full stop.")
	case slices.Contains(reserved, strings.TrimRight(base, " ")):
		return refuse.Invalid(fmt.Sprintf("Windows keeps the name %s for itself. Choose another.", name))
	}
	return nil
}

// reserved are the names Windows keeps for devices, with or without an
// extension.
var reserved = []string{"CON", "PRN", "AUX", "NUL",
	"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
	"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9"}
