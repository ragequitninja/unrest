// Package boot is this server's settings as something to back up and put
// back: the boot device, and what Unraid keeps of its settings elsewhere.
package boot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/product"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/run"
	"github.com/ragequitninja/unrest/internal/safefile"
)

const (
	// Root is where the boot device is mounted.
	Root = "/boot"
	// Config is what a restore may write to.
	Config = "/boot/config"
	// Own is this plugin's folder. No restore writes there: it holds the
	// recovery keys in use.
	Own = "/boot/config/plugins/" + product.Name

	machines  = "/etc/libvirt/qemu"
	autostart = "/var/lib/docker/unraid-autostart"
)

// junk is what is left out at the top of the boot device: the release before
// this one, logs, and what Windows and macOS leave on a stick.
var junk = []string{
	"previous", "prev", "logs",
	"System Volume Information", ".Trash-0", ".Trashes", ".Spotlight-V100", ".fseventsd", ".TemporaryItems",
}

// Host says where the server's paths are and what is mounted; folders.Host is
// one.
type Host interface {
	Path(p string) string
	Mounts() (string, error)
}

// Boot is the boot device and what goes with it, a FAT stick or a ZFS dataset
// on an internal device. It can be read with the array started or not.
type Boot struct {
	host Host
	run  run.Runner

	mu           sync.Mutex
	bytes, files int64
	measured     time.Time
}

// New is the boot device of host.
func New(host Host) *Boot { return &Boot{host: host, run: run.Exec{}} }

// Source is what one backup of the settings reads: absolute paths on the
// server, /boot always first among them, and the paths below them left out.
type Source struct {
	Paths, Exclude []string
}

// Source is asked just before each backup. The virtual machines' definitions
// and the containers' start order are in it only while they can be read; no
// /boot at all is an error.
func (b *Boot) Source() (Source, error) {
	gone := refuse.Unavailable("The boot device can't be read.")
	if ok, _ := folders.MountedAt(b.host, Root); !ok {
		return Source{}, gone
	}
	top, err := os.ReadDir(b.host.Path(Root))
	if err != nil {
		return Source{}, gone
	}
	// A stick that has come loose can still be mounted, with nothing in it.
	if fi, err := os.Stat(b.host.Path(Config)); err != nil || !fi.IsDir() {
		return Source{}, gone
	}
	s := Source{Paths: []string{Root}}
	for _, p := range []string{machines, autostart} {
		if _, err := os.Stat(b.host.Path(p)); err == nil {
			s.Paths = append(s.Paths, p)
		}
	}
	for _, e := range top {
		if leftOut(e.Name()) {
			s.Exclude = append(s.Exclude, path.Join(Root, e.Name()))
		}
	}
	own, _ := os.ReadDir(b.host.Path(Own))
	for _, e := range own {
		if !e.IsDir() && !strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
			s.Exclude = append(s.Exclude, path.Join(Own, e.Name()))
		}
	}
	return s, nil
}

// leftOut reports whether name, at the top of the boot device, isn't backed up.
func leftOut(name string) bool {
	return slices.Contains(junk, name) ||
		// Unraid Connect's repository, and one it is deleting. It makes the
		// repository again by itself.
		strings.HasPrefix(name, ".git") && name != ".gitattributes" ||
		// The webGui's own backups of the boot device.
		strings.HasSuffix(name, ".zip") && (strings.Contains(name, "-boot-backup-") || strings.Contains(name, "-flash-backup-"))
}

// sizeAge is how old Size's answer can be, so that asking often doesn't keep
// reading a slow stick.
const sizeAge = 10 * time.Minute

// Size is what a backup of the settings reads, as of some minutes ago at most.
func (b *Boot) Size() (bytes, files int64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.measured.IsZero() && time.Since(b.measured) < sizeAge {
		return b.bytes, b.files, nil
	}
	s, err := b.Source()
	if err != nil {
		return 0, 0, err
	}
	skip := map[string]bool{}
	for _, p := range s.Exclude {
		skip[b.host.Path(p)] = true
	}
	for _, p := range s.Paths {
		_ = filepath.WalkDir(b.host.Path(p), func(name string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
			case skip[name] && d.IsDir():
				return filepath.SkipDir
			case d.Type().IsRegular() && !skip[name]:
				if fi, err := d.Info(); err == nil {
					bytes += fi.Size()
					files++
				}
			}
			return nil
		})
	}
	b.bytes, b.files, b.measured = bytes, files, time.Now()
	return bytes, files, nil
}

// Uploaded reports whether Unraid Connect's copy of the boot device in the
// cloud, which isn't encrypted, holds this plugin's keys: its git repository
// at /boot/.git has them now, or in its history, which is uploaded too.
// .gitignore only keeps out what isn't there yet.
func (b *Boot) Uploaded(ctx context.Context) bool {
	if _, err := os.Stat(b.host.Path(Root + "/.git")); err != nil {
		return false
	}
	keys := strings.TrimPrefix(Own, Root+"/") + "/secrets"
	for _, args := range [][]string{
		{"ls-files", "--", keys},
		{"log", "--all", "-1", "--format=%H", "--", keys},
	} {
		// Without the locks it writes nothing to the boot device.
		out, err := b.run.Run(ctx, "git", append([]string{"--no-optional-locks", "-C", b.host.Path(Root)}, args...)...)
		if err == nil && strings.TrimSpace(out) != "" {
			return true
		}
	}
	return false
}

// Allowed refuses a path Put doesn't write to: one outside Config, or in this
// plugin's own folder. FAT takes a name in any case, and with dots or spaces
// after it, for the same one.
func Allowed(p string) error {
	if p != path.Clean(p) || !strings.HasPrefix(p, Config+"/") {
		return refuse.Invalid("Only files in /boot/config can be put back in place.")
	}
	names := strings.Split(strings.ToLower(p), "/")
	for i, n := range names {
		names[i] = strings.TrimRight(n, ". ")
	}
	if same := strings.Join(names, "/"); same == Own || strings.HasPrefix(same, Own+"/") || same == Own+".plg" {
		return refuse.Invalid("This plugin's own settings hold the keys in use, so they aren't put back in place. Restore them into a folder to look at them.")
	}
	return nil
}

const (
	// unclean is there from the array's start until it stops, and has Unraid
	// check parity at the next one. It is no setting.
	unclean = Config + "/forcesync"
	// temp is each file until it is whole. It isn't beside the file: a few
	// folders have every file in them read or run, whatever its name.
	temp = Own + "/restoring.tmp"
)

// Put copies the files at paths, absolute on the server and each Allowed,
// from the folder from, where they were restored to with their whole path:
// from/boot/config/ident.cfg goes to /boot/config/ident.cfg. The boot device
// may be FAT, which has no owners or links, so each file is written whole and
// synced before it takes the old one's place; a link is left out, and a
// folder's other files stay. log is told of each file written. It stops at the
// first error, with those before it in place.
func (b *Boot) Put(ctx context.Context, from string, paths []string, log func(path string)) error {
	for _, p := range paths {
		if err := Allowed(p); err != nil {
			return err
		}
	}
	switch ok, writable := folders.MountedAt(b.host, Root); {
	case !ok:
		return refuse.Unavailable("The boot device isn't mounted, so nothing was put back.")
	case !writable:
		return refuse.Conflict("The boot device can only be read now, as after an error on it, so nothing was put back.")
	}
	if err := os.MkdirAll(b.host.Path(Own), 0o700); err != nil {
		return err
	}
	own, err := os.Stat(b.host.Path(Own))
	if err != nil {
		return err
	}
	for _, p := range paths {
		err := filepath.WalkDir(filepath.Join(from, p), func(name string, d fs.DirEntry, err error) error {
			if err != nil || ctx.Err() != nil {
				return errors.Join(err, ctx.Err())
			}
			to := "/" + filepath.ToSlash(strings.TrimPrefix(name, from+string(filepath.Separator)))
			if to != p && Allowed(to) != nil {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || to == unclean {
				return nil
			}
			if err := b.straight(to, own); err != nil {
				return err
			}
			switch err := b.replace(name, to); {
			case errors.Is(err, syscall.ENOSPC):
				return refuse.Conflict(fmt.Sprintf("The boot device is full, so %s wasn't put back. What was there is still there.", to))
			case err != nil:
				return fmt.Errorf("writing %s: %w", to, err)
			}
			log(to)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// straight refuses to when a folder on the way to it is a link, which a boot
// device on ZFS can have, or is the plugin's own by another name, as FAT's
// short ones are.
func (b *Boot) straight(to string, own fs.FileInfo) error {
	for dir := path.Dir(to); dir != Config; dir = path.Dir(dir) {
		fi, err := os.Lstat(b.host.Path(dir))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		case !fi.IsDir():
			return refuse.Conflict(dir + " isn't a folder now, so nothing can be put back in it.")
		case os.SameFile(fi, own):
			return Allowed(Own)
		}
	}
	return nil
}

// replace puts a copy of the file from at to.
func (b *Boot) replace(from, to string) error {
	r, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	fi, err := r.Stat()
	if err != nil {
		return err
	}
	return safefile.Copy(b.host.Path(to), b.host.Path(temp), r, fi.Mode().Perm(), fi.ModTime())
}
