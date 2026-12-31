package folders

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
)

// Stale is how old a size is before Want measures the folder again. A
// backup reports true figures as it runs, so a day is plenty.
const Stale = 24 * time.Hour

type size struct {
	Bytes, Files int64
	Measured     time.Time
}

// Size is what was last measured under path; ok false when never measured.
func (f *Folders) Size(p string) (bytes, files int64, measured time.Time, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sizes[path.Clean(p)]
	return s.Bytes, s.Files, s.Measured, ok
}

// retry is how long a folder that couldn't be measured is left alone, as every
// page shown asks for it again.
const retry = time.Hour

// Want asks for paths to be measured in the background, again if stale.
func (f *Folders) Want(paths ...string) { f.want(Stale, paths) }

func (f *Folders) want(stale time.Duration, paths []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	for _, p := range paths {
		p = path.Clean(p)
		if s, ok := f.sizes[p]; ok && time.Since(s.Measured) < stale || time.Since(f.failed[p]) < retry || p == f.walk || slices.Contains(f.queue, p) {
			continue
		}
		f.queue = append(f.queue, p)
	}
	if len(f.queue) > 0 && !f.busy {
		f.busy = true
		go f.measure()
	}
}

// Record keeps a size learned elsewhere, such as by a backup of path.
func (f *Folders) Record(p string, bytes, files int64, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p = path.Clean(p)
	err := f.repo.Q().SetFolderSize(context.Background(), db.SetFolderSizeParams{
		Path: p, Bytes: bytes, Files: files, Measured: repository.Time(at),
	})
	if err != nil {
		slog.Warn("cannot keep a folder's size", "path", p, "err", err)
		return
	}
	f.sizes[p] = size{Bytes: bytes, Files: files, Measured: at.UTC()}
}

// measure walks the queue one folder at a time, at low priority, until it
// is empty.
func (f *Folders) measure() {
	lower()
	for {
		f.mu.Lock()
		if len(f.queue) == 0 {
			f.busy = false
			f.mu.Unlock()
			return
		}
		p := f.queue[0]
		f.queue = f.queue[1:]
		ctx, cancel := context.WithCancel(context.Background())
		f.walk, f.cancel = p, cancel
		f.mu.Unlock()

		bytes, files, err := f.count(ctx, p)
		cancel()
		f.mu.Lock()
		f.walk, f.cancel = "", nil
		delete(f.failed, p)
		if err != nil {
			f.failed[p] = time.Now()
		}
		f.mu.Unlock()
		if err != nil {
			slog.Debug("cannot measure a folder", "path", p, "err", err)
			continue
		}
		f.Record(p, bytes, files, time.Now())
		if f.Measured != nil {
			f.Measured(p)
		}
	}
}

// errGone is a folder whose disk went while it was measured.
var errGone = errors.New("what it is on was unmounted meanwhile")

// count adds up the regular files under root, without following links but
// root's own, leaving out what a backup never walks into: other servers'
// storage mounted inside it, snapshot folders, Docker's own data and the
// destinations' folders. The datasets and disks mounted inside it are read, as
// restic reads them.
func (f *Folders) count(ctx context.Context, root string) (bytes, files int64, err error) {
	t := f.mounts()
	to := f.follow(root)
	if to.err != nil {
		return 0, 0, to.err
	}
	if !to.there || !f.available(t, root) || !f.available(t, to.path) {
		return 0, 0, fs.ErrNotExist
	}
	root = to.path
	skip := f.never(t)
	top := f.host.Path(root)
	err = filepath.WalkDir(top, func(fp string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if fp == top {
				return err
			}
			return nil
		}
		p := path.Join(root, filepath.ToSlash(strings.TrimPrefix(fp, top)))
		if p != root && (skip[p] || d.IsDir() && (d.Name() == ".zfs" || d.Name() == ".snapshots")) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				bytes += info.Size()
				files++
			}
		}
		return nil
	})
	// What was there before the disk went looks like all there is.
	if err == nil && f.mounts().holding(root) != t.holding(root) {
		err = errGone
	}
	return bytes, files, err
}

// never is Never by every name each goes by.
func (f *Folders) never(t table) map[string]bool {
	out := map[string]bool{}
	for _, p := range f.Never() {
		name, part := f.resolve(t, p)
		out[path.Clean(p)], out[name] = true, true
		// A share's folder is walked under its pool's name too.
		if to := f.follow(p); to.err == nil {
			out[to.path] = true
		}
		if !part {
			continue
		}
		for _, m := range f.mounted() {
			out[path.Join(m, strings.TrimPrefix(name, User+"/"))] = true
		}
	}
	return out
}

// Measurement is one folder's size, as the contract's Measurement has it.
type Measurement struct {
	Path        string     `json:"path"`
	Kind        string     `json:"kind"`
	Label       string     `json:"label"`
	Size        *int64     `json:"size,omitempty"`
	Files       *int64     `json:"files,omitempty"`
	Measured    *time.Time `json:"measured,omitempty"`
	Apps        []string   `json:"apps,omitempty"`
	Machines    []string   `json:"machines,omitempty"`
	PartOfShare string     `json:"part_of_share,omitempty"`
	Missing     bool       `json:"missing,omitempty"`
}

// Measure returns the work of measuring paths now, stale or not. Its result
// is the contract's Measurement.
func (f *Folders) Measure(paths []string) (operations.Task, error) {
	for _, p := range paths {
		if err := f.Allowed(p); err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context, progress func(int, string)) (any, error) {
		out := []Measurement{}
		for i, p := range paths {
			progress(1000*i/len(paths), f.Label(p))
			a := f.Describe(p)
			m := Measurement{Path: p, Kind: a.Kind, Label: a.Label, Apps: a.Apps, Machines: a.Machines, PartOfShare: a.PartOfShare, Missing: a.Missing}
			if !a.Missing {
				bytes, files, err := f.count(ctx, p)
				if err != nil {
					return nil, err
				}
				at := time.Now().UTC()
				f.Record(p, bytes, files, at)
				m.Size, m.Files, m.Measured = &bytes, &files, &at
			}
			out = append(out, m)
		}
		return map[string]any{"folders": out}, nil
	}, nil
}
