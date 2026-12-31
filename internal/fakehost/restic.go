package fakehost

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/restic"
)

// Restic is restic in memory, saved after each change, taking its time as
// restic does. It implements restic.Engine and runner.Tuner.
type Restic struct {
	*restic.Fake
	h *Host
}

func openRestic(h *Host) (*Restic, error) {
	e := &Restic{h: h, Fake: &restic.Fake{
		Files: map[string]string{},
		Stat: func(p string) (uint64, time.Time) {
			f := h.files[p]
			return uint64(f.size), f.mod
		},
		Password: func(file string) string {
			b, _ := os.ReadFile(file)
			return strings.TrimSpace(string(b))
		},
		Fail: func(op string, r restic.Repo) error {
			if r.SFTP != nil && r.SFTP.Host == office {
				return &restic.Error{Op: op, Kind: restic.Unreachable, Reason: restic.Network, Code: 1, Message: "ssh: connect to host " + office + " port 22: No route to host"}
			}
			return nil
		},
	}}
	for p, f := range h.files {
		e.Files[p] = f.text
	}
	b, err := os.ReadFile(e.file())
	if errors.Is(err, fs.ErrNotExist) {
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	return e, e.Load(b)
}

func (e *Restic) file() string { return filepath.Join(e.h.dir, "restic.json") }

func (e *Restic) save() error {
	b, err := e.Save()
	if err != nil {
		return err
	}
	return os.WriteFile(e.file(), b, 0o600)
}

// kept is err, or why what a call changed couldn't be saved.
func (e *Restic) kept(err error) error {
	if err != nil {
		return err
	}
	return e.save()
}

const steps = 20

// work reports going through what a call reads or writes.
func (e *Restic) work(ctx context.Context, bytes, files uint64, names []string, progress func(restic.Progress)) error {
	for i := range steps {
		if err := e.h.wait(ctx, 1); err != nil {
			return err
		}
		if progress == nil {
			continue
		}
		p := restic.Progress{
			Fraction: float64(i+1) / steps, BytesTotal: bytes, FilesTotal: files,
			BytesDone: bytes * uint64(i+1) / steps, FilesDone: files * uint64(i+1) / steps,
			SecondsLeft: uint64((time.Duration(steps-i-1) * e.h.Pace).Seconds()),
		}
		if len(names) > 0 {
			p.Current = []string{names[i*len(names)/steps]}
		}
		progress(p)
	}
	return nil
}

// Set implements runner.Tuner.
func (e *Restic) Set(restic.Settings) {}

// Init implements restic.Engine.
func (e *Restic) Init(ctx context.Context, r restic.Repo) (string, error) {
	id, err := e.Fake.Init(ctx, r)
	return id, e.kept(err)
}

// InitFrom implements restic.Engine.
func (e *Restic) InitFrom(ctx context.Context, r, from restic.Repo) (string, error) {
	id, err := e.Fake.InitFrom(ctx, r, from)
	return id, e.kept(err)
}

// Backup implements restic.Engine. After the first, a backup finds a few
// files changed.
func (e *Restic) Backup(ctx context.Context, r restic.Repo, paths []string, o restic.BackupOptions, progress func(restic.Progress)) (restic.BackupSummary, error) {
	before, err := e.Snapshots(ctx, r, nil)
	if err != nil {
		return restic.BackupSummary{}, err
	}
	var bytes uint64
	var names []string
	for _, p := range slices.Sorted(maps.Keys(e.h.files)) {
		if under(p, paths) {
			names = append(names, p)
			bytes += uint64(e.h.files[p].size)
		}
	}
	if err := e.work(ctx, bytes, uint64(len(names)), names, progress); err != nil {
		return restic.BackupSummary{}, err
	}
	sum, err := e.Fake.Backup(ctx, r, paths, o, nil)
	if err != nil {
		return sum, err
	}
	if slices.ContainsFunc(before, func(s restic.Snapshot) bool { return slices.Equal(s.Tags, o.Tags) }) {
		sum.FilesNew, sum.FilesChanged = 0, min(sum.TotalFiles, 2)
		sum.FilesUnmodified = sum.TotalFiles - sum.FilesChanged
		sum.DataAdded, sum.DataStored = min(bytes, 5*mb), min(bytes, 3*mb)
	}
	return sum, e.save()
}

// Copy implements restic.Engine.
func (e *Restic) Copy(ctx context.Context, from, to restic.Repo, o restic.CopyOptions, progress func(restic.Progress)) ([]restic.Copied, error) {
	if _, err := e.Open(ctx, to); err != nil {
		return nil, err
	}
	if err := e.work(ctx, 40*mb, 0, nil, progress); err != nil {
		return nil, err
	}
	c, err := e.Fake.Copy(ctx, from, to, o, nil)
	return c, e.kept(err)
}

// ForgetSnapshots implements restic.Engine.
func (e *Restic) ForgetSnapshots(ctx context.Context, r restic.Repo, ids []string) error {
	return e.kept(e.Fake.ForgetSnapshots(ctx, r, ids))
}

// Prune implements restic.Engine.
func (e *Restic) Prune(ctx context.Context, r restic.Repo, o restic.PruneOptions) (restic.PruneSummary, error) {
	if err := e.h.wait(ctx, steps); err != nil {
		return restic.PruneSummary{}, err
	}
	sum, err := e.Fake.Prune(ctx, r, o)
	sum.FreedBytes, sum.RemainingUnused = 210*mb, 45*mb
	return sum, err
}

// Check implements restic.Engine.
func (e *Restic) Check(ctx context.Context, r restic.Repo, readPercent float64) (restic.CheckResult, error) {
	if err := e.h.wait(ctx, steps); err != nil {
		return restic.CheckResult{}, err
	}
	return e.Fake.Check(ctx, r, readPercent)
}

// Find implements restic.Engine.
func (e *Restic) Find(ctx context.Context, r restic.Repo, pattern string, tags []string) ([]restic.Match, error) {
	if err := e.h.wait(ctx, 4); err != nil {
		return nil, err
	}
	return e.Fake.Find(ctx, r, pattern, tags)
}

// Restore implements restic.Engine, writing below the host's folder.
func (e *Restic) Restore(ctx context.Context, r restic.Repo, snapshot string, includes []string, target string, o restic.RestoreOptions, progress func(restic.Progress)) (restic.RestoreSummary, error) {
	sum, err := e.Fake.Restore(ctx, r, snapshot, includes, target, o, nil)
	if err != nil {
		return sum, err
	}
	if !o.DryRun {
		if err := e.work(ctx, sum.TotalBytes, sum.TotalFiles, nil, progress); err != nil {
			return sum, err
		}
	}
	all, err := e.Snapshots(ctx, r, nil)
	if err != nil {
		return sum, err
	}
	var held []string
	for _, s := range all {
		if s.ID == snapshot {
			held = s.Paths
		}
	}
	if !under(target, []string{e.h.dir}) {
		target = e.h.Path(target)
	}
	for p, f := range e.h.files {
		rel, ok := strings.CutPrefix(p, strings.TrimSuffix(o.Root, "/"))
		if !ok || !under(p, held) || len(includes) > 0 && !under(rel, includes) || under(rel, o.Excludes) {
			continue
		}
		to := filepath.Join(target, rel)
		fi, err := os.Lstat(to)
		same := err == nil && fi.Size() == f.size && fi.ModTime().Equal(f.mod)
		if same || err == nil && o.Overwrite == "never" {
			sum.FilesRestored--
			sum.FilesSkipped++
			sum.BytesRestored -= uint64(f.size)
			sum.BytesSkipped += uint64(f.size)
			continue
		}
		if err == nil && o.Updated != nil {
			o.Updated(rel)
		}
		if o.DryRun {
			continue
		}
		if err := e.h.write(to, f); err != nil {
			return sum, err
		}
	}
	return sum, nil
}

// Dump implements restic.Engine: a file as large as it says, or a folder
// as a tar.
func (e *Restic) Dump(ctx context.Context, r restic.Repo, snapshot, path string, w io.Writer, archive string) error {
	if err := e.Fake.Dump(ctx, r, snapshot, path, io.Discard, archive); err != nil {
		return err
	}
	if archive == "" {
		return e.h.files[path].copyTo(ctx, w)
	}
	tw := tar.NewWriter(w)
	for _, p := range slices.Sorted(maps.Keys(e.h.files)) {
		if !under(p, []string{path}) {
			continue
		}
		f := e.h.files[p]
		h := &tar.Header{Name: strings.TrimPrefix(p, "/"), Mode: 0o644, Size: f.size, Typeflag: tar.TypeReg, ModTime: f.mod}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if err := f.copyTo(ctx, tw); err != nil {
			return err
		}
	}
	return tw.Close()
}

// copyTo writes f's text, then zeros up to its size.
func (f file) copyTo(ctx context.Context, w io.Writer) error {
	if _, err := io.WriteString(w, f.text); err != nil {
		return err
	}
	zeros := make([]byte, 1<<16)
	for left := f.size - int64(len(f.text)); left > 0; left -= int64(len(zeros)) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := w.Write(zeros[:min(left, int64(len(zeros)))]); err != nil {
			return err
		}
	}
	return nil
}
