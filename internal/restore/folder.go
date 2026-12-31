package restore

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/runner"
)

// Unraid's nobody and users, who own what is in a share.
const (
	nobody = 99
	users  = 100
)

// folder refuses f as where a restore goes. One that isn't there is made when
// the restore runs; Target refuses one that would be a new share.
func (r *Restorer) folder(f string) error {
	if err := r.o.Folders.Target(f); err != nil {
		return err
	}
	for dir := f; dir != "/"; dir = path.Dir(dir) {
		fi, err := os.Stat(r.at(dir))
		if err != nil {
			continue
		}
		if !fi.IsDir() {
			return refuse.Conflict(r.o.Folders.Label(dir) + " is a file. Choose a folder.")
		}
		break
	}
	return r.straight(f + "/x")
}

// make makes f, which folder has let through, and those above it that aren't
// there: for root alone when it is to hold secrets, else as Unraid makes
// folders in a share. It never leaves the share, pool or disk f is in, whatever
// is put in its way meanwhile.
func (r *Restorer) make(f string, secret bool) error {
	base, in, err := r.enter(f)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	mode, uid, gid := os.FileMode(0o777), nobody, users
	if secret {
		mode, uid, gid = 0o700, 0, 0
	}
	rel := under(f, base)
	if rel == "" {
		return nil
	}
	for i := range len(rel) + 1 {
		if i < len(rel) && rel[i] != '/' {
			continue
		}
		dir := rel[:i]
		if fi, err := in.Stat(dir); err == nil && fi.IsDir() {
			continue
		}
		if err := in.Mkdir(dir, 0o700); err != nil {
			return err
		}
		// A disk's file system may have no owners.
		_ = in.Lchown(dir, uid, gid)
		if err := in.Chmod(dir, mode); err != nil {
			return err
		}
	}
	return nil
}

// enter opens the share, pool or disk f is in.
func (r *Restorer) enter(f string) (string, *os.Root, error) {
	base, ok := r.o.Folders.Root(f)
	if !ok || base == folders.User {
		base = f
	}
	in, err := os.OpenRoot(r.at(base))
	return base, in, err
}

// openDir opens the folder f as enter does its share.
func (r *Restorer) openDir(f string) (*os.File, error) {
	base, in, err := r.enter(f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	return in.Open(cmp.Or(under(f, base), "."))
}

// rename gives from the name to, in the same folder, through no link that
// leads out of the share, pool or disk they are in.
func (r *Restorer) rename(from, to string) error {
	base, in, err := r.enter(path.Dir(from))
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	return in.Rename(under(from, base), under(to, base))
}

func (r *Restorer) remove(p string) error {
	base, in, err := r.enter(path.Dir(p))
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	return in.RemoveAll(under(p, base))
}

// under is p as named from base, which it is in or is, then "".
func under(p, base string) string {
	return strings.TrimPrefix(strings.TrimPrefix(p, strings.TrimSuffix(base, "/")), "/")
}

// behindLink reports whether p, below dir, is reached through something that
// isn't a folder there.
func (r *Restorer) behindLink(dir, p string) bool {
	for d := path.Dir(p); d != dir && within(d, dir); d = path.Dir(d) {
		if fi, err := os.Lstat(r.at(d)); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// closed makes the folders in f that a's settings go to, for root alone, so
// that nobody reads them while restic writes.
func (r *Restorer) closed(ctx context.Context, a found, f string) error {
	for _, p := range a.snap.Paths {
		n, ok, err := r.node(ctx, a, p)
		if err != nil {
			return err
		}
		if !ok || n.Type != "dir" {
			p = path.Dir(p)
		}
		if err := r.make(path.Join(f, p), true); err != nil {
			return err
		}
	}
	return nil
}

// shut takes from what is at paths in f every right but root's, which restic
// gave as they were on the server backed up.
func (r *Restorer) shut(f string, paths []string) error {
	base, in, err := r.enter(f)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	for _, p := range paths {
		rel := under(path.Join(f, p), base)
		err := fs.WalkDir(in.FS(), rel, func(name string, d fs.DirEntry, err error) error {
			switch {
			case os.IsNotExist(err):
				return nil
			case err != nil:
				return err
			case d.IsDir():
				return in.Chmod(name, 0o700)
			case !d.Type().IsRegular():
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			return in.Chmod(filepath.FromSlash(name), fi.Mode().Perm()&0o600)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// makeFor makes the folder f for h's restore.
func (r *Restorer) makeFor(h handle, f string, secret bool) error {
	if err := r.make(f, secret); err != nil {
		h.Log(err.Error())
		return runner.End(runner.Failed, r.o.Folders.Label(f)+" couldn't be made, so nothing was put back.")
	}
	return nil
}
