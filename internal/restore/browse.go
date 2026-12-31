package restore

import (
	"archive/tar"
	"archive/zip"
	"cmp"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/vms"
)

// Folder is the contract's SnapshotFolder.
type Folder struct {
	Path    string  `json:"path"`
	Label   string  `json:"label"`
	Entries []Entry `json:"entries"`
}

// Entry is the contract's SnapshotEntry.
type Entry struct {
	Name     string     `json:"name"`
	Path     string     `json:"path"`
	Kind     string     `json:"kind"`
	Size     *int64     `json:"size,omitempty"`
	Modified *time.Time `json:"modified,omitempty"`
	Changed  bool       `json:"changed,omitempty"`
	Now      string     `json:"now"`
}

// How an entry is now where it was.
const (
	NowMissing = "missing"
	NowSame    = "same"
	NowThere   = "there"
)

// Browse lists a folder as it was on a date, one level; without p, the
// folder holding what the backup read.
func (r *Restorer) Browse(ctx context.Context, destID, snap, p string) (Folder, error) {
	a, err := r.find(ctx, destID, snap)
	if err != nil {
		return Folder{}, err
	}
	top := root(a.snap)
	if p == "" && len(a.snap.Paths) > 1 {
		return r.tops(ctx, a)
	}
	if p == "" {
		p = top
	}
	p = path.Clean("/" + p)
	if !within(p, top) {
		return Folder{}, refuse.Missing("That folder isn't in this backup.")
	}
	var before []restic.Node
	compared := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		if prev, ok := previous(a.snaps, a.snap); ok {
			var err error
			before, err = r.list(ctx, a, prev.ID, p)
			compared = err == nil
		}
	}()
	nodes, err := r.list(ctx, a, a.snap.ID, p)
	<-done
	if err != nil {
		return Folder{}, err
	}
	f := Folder{Path: p, Label: r.o.Folders.Label(p), Entries: []Entry{}}
	for _, n := range nodes {
		e := r.entry(n)
		i := slices.IndexFunc(before, func(o restic.Node) bool { return o.Name == n.Name })
		e.Changed = compared && (i < 0 || e.Kind == "file" && (before[i].Size != n.Size || !before[i].ModTime.Equal(n.ModTime)))
		f.Entries = append(f.Entries, e)
	}
	order := func(e Entry) int {
		if e.Kind == "folder" {
			return 0
		}
		return 1
	}
	slices.SortFunc(f.Entries, func(x, y Entry) int {
		return cmp.Or(cmp.Compare(order(x), order(y)), strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), strings.Compare(x.Name, y.Name))
	})
	return f, nil
}

// tops lists what a backup of several folders holds, each written out in full.
func (r *Restorer) tops(ctx context.Context, a found) (Folder, error) {
	f := Folder{Path: root(a.snap), Entries: []Entry{}}
	_, src := tagged(a.snap)
	switch id, app := strings.CutPrefix(src, "app:"); {
	case app, vms.Is(src):
		f.Label = r.o.Apps.Title(id)
	case kindOf(src) == KindSettings:
		f.Label = settingsLabel
	}
	for _, p := range a.snap.Paths {
		if defines(p) {
			continue
		}
		n, ok, err := r.node(ctx, a, p)
		if err != nil {
			return Folder{}, err
		}
		if !ok {
			continue
		}
		e := r.entry(n)
		e.Name = r.o.Folders.Label(p)
		f.Entries = append(f.Entries, e)
	}
	slices.SortFunc(f.Entries, func(x, y Entry) int { return strings.Compare(x.Path, y.Path) })
	return f, nil
}

func (r *Restorer) entry(n restic.Node) Entry {
	e := Entry{Name: n.Name, Path: n.Path, Kind: "file", Now: r.now(n)}
	if n.Type == "dir" {
		e.Kind = "folder"
	} else {
		size := int64(n.Size)
		e.Size = &size
	}
	if !n.ModTime.IsZero() {
		t := n.ModTime.UTC()
		e.Modified = &t
	}
	return e
}

// previous is the date before s of the same backup and source.
func previous(snaps []restic.Snapshot, s restic.Snapshot) (restic.Snapshot, bool) {
	b, src := tagged(s)
	var prev restic.Snapshot
	ok := false
	for _, o := range snaps {
		if ob, osrc := tagged(o); ob == b && osrc == src && o.Host == s.Host && o.Time.Before(s.Time) && (!ok || o.Time.After(prev.Time)) {
			prev, ok = o, true
		}
	}
	return prev, ok
}

// now is how what n was is now on this server.
func (r *Restorer) now(n restic.Node) string {
	fi, err := os.Lstat(r.at(n.Path))
	switch {
	case err != nil:
		return NowMissing
	case n.Type == "file" && fi.Mode().IsRegular() && fi.Size() == int64(n.Size) && fi.ModTime().Equal(n.ModTime):
		return NowSame
	}
	return NowThere
}

// Hit is the contract's SearchHit.
type Hit struct {
	Name          string    `json:"name"`
	Path          string    `json:"path"`
	Label         string    `json:"label"`
	Size          *int64    `json:"size,omitempty"`
	DestinationID string    `json:"destination_id"`
	BackupID      string    `json:"backup_id"`
	BackupName    string    `json:"backup_name"`
	Host          string    `json:"host"`
	Source        string    `json:"source"`
	Snapshot      string    `json:"snapshot"`
	Dates         int       `json:"dates"`
	First         time.Time `json:"first"`
	Last          time.Time `json:"last"`
}

// maxHits bounds a search's answer; a name that short or common is
// better narrowed.
const maxHits = 500

// Search finds files whose name holds query in every folder and app a backup
// that can be reached keeps. A backup that several destinations hold is looked
// through once, on the quickest.
func (r *Restorer) Search(query string) (operations.Task, error) {
	q := strings.TrimSpace(query)
	if len([]rune(q)) < 2 {
		return nil, refuse.Invalid("Type at least two letters of its name.")
	}
	return func(ctx context.Context, progress func(int, string)) (any, error) {
		type file struct{ host, backup, source, path string }
		all := map[file]Hit{}
		seen := map[string]bool{}
		ds := slices.DeleteFunc(r.order(), away)
		for n, d := range ds {
			snaps, _, err := r.listing(ctx, d)
			if err != nil {
				continue
			}
			look := map[string]restic.Snapshot{}
			var tags []string
			for _, s := range snaps {
				b, src := tagged(s)
				if k := kindOf(src); b == "" || src == "" || k == KindSettings || k == KindSystem || seen[s.Root()] {
					continue
				}
				look[s.ID] = s
				tags = append(tags, src)
			}
			slices.Sort(tags)
			if len(look) == 0 {
				continue
			}
			progress(n*1000/len(ds), "Looking on "+d.Name)
			hits, err := r.search(ctx, d, q, slices.Compact(tags), look)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				slog.Warn("searching a destination", "destination", d.ID, "err", err)
				continue
			}
			for _, s := range look {
				seen[s.Root()] = true
			}
			for _, h := range hits {
				k := file{h.Host, h.BackupID, h.Source, h.Path}
				if _, ok := all[k]; !ok {
					all[k] = h
				}
			}
		}
		hits := slices.AppendSeq([]Hit{}, maps.Values(all))
		slices.SortFunc(hits, func(a, b Hit) int {
			return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Path, b.Path),
				cmp.Compare(foreign(a, r.o.Server), foreign(b, r.o.Server)), b.Last.Compare(a.Last), strings.Compare(a.BackupID, b.BackupID))
		})
		return map[string]any{"hits": hits[:min(len(hits), maxHits)]}, nil
	}, nil
}

func foreign(h Hit, server string) int {
	if h.Host == server {
		return 0
	}
	return 1
}

// search finds q in the snapshots look at d, which have tags.
func (r *Restorer) search(ctx context.Context, d dest.Destination, q string, tags []string, look map[string]restic.Snapshot) ([]Hit, error) {
	repo, err := r.o.Dest.Repo(d.ID)
	if err != nil {
		return nil, err
	}
	matches, err := r.o.Restic.Find(ctx, repo, "*"+escape(q)+"*", tags)
	if err != nil {
		return nil, err
	}
	backups := r.o.Jobs.Backups()
	var hits []Hit
	at := map[Hit]int{}
	for _, m := range matches {
		s, ok := look[m.Snapshot]
		if !ok || m.Type == "dir" || defines(m.Path) {
			continue
		}
		b, src := tagged(s)
		k := Hit{Host: s.Host, BackupID: b, Source: src, Path: m.Path}
		t := s.Time.UTC()
		i, ok := at[k]
		if !ok {
			i = len(hits)
			at[k] = i
			h := k
			h.Name, h.Label, h.DestinationID = m.Name, r.o.Folders.Label(path.Dir(m.Path)), d.ID
			h.BackupName, h.First, h.Last = r.holder(b, s.Host, d, backups).BackupName, t, t
			hits = append(hits, h)
		}
		h := &hits[i]
		h.Dates++
		if t.Before(h.First) {
			h.First = t
		}
		if !t.Before(h.Last) {
			size := int64(m.Size)
			h.Last, h.Snapshot, h.Size = t, s.ID, &size
		}
	}
	return hits, nil
}

// escape makes text match itself in restic's name patterns.
func escape(s string) string {
	var b strings.Builder
	for _, c := range s {
		if strings.ContainsRune(`*?[]\`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// Download is files as they were on a date, ready to be sent.
type Download struct {
	// Name is the file's own, or the zip's.
	Name string
	// Zip says Write writes a zip of several items or a folder.
	Zip bool
	// Size is the file's, -1 for a zip.
	Size int64
	// Write streams it; an error part way leaves what was written short.
	Write func(w io.Writer) error
}

// Download is one file as it is, or a folder or several items as a zip in
// which each keeps its folders below the one they were in.
func (r *Restorer) Download(ctx context.Context, destID, snap string, paths []string) (Download, error) {
	a, err := r.find(ctx, destID, snap)
	if err != nil {
		return Download{}, err
	}
	ps, err := items(a.snap, paths)
	if err != nil {
		return Download{}, err
	}
	nodes := make([]restic.Node, len(ps))
	for i, p := range ps {
		n, ok, err := r.node(ctx, a, p)
		if err != nil {
			return Download{}, err
		}
		if !ok {
			return Download{}, refuse.Missing(r.o.Folders.Label(p) + " wasn't there on that date.")
		}
		nodes[i] = n
	}
	if len(nodes) == 1 && nodes[0].Type != "dir" {
		n := nodes[0]
		return Download{Name: n.Name, Size: int64(n.Size), Write: func(w io.Writer) error {
			return r.o.Restic.Dump(ctx, a.repo, a.snap.ID, n.Path, w, "")
		}}, nil
	}
	name := "restore-" + a.snap.Time.In(r.o.Zone()).Format("2006-01-02") + ".zip"
	if len(nodes) == 1 {
		name = nodes[0].Name + ".zip"
	}
	parent := below(ps)
	return Download{Name: name, Zip: true, Size: -1, Write: func(w io.Writer) error {
		return r.zipTo(ctx, w, a, nodes, func(p string) string { return strings.TrimPrefix(strings.TrimPrefix(p, parent), "/") })
	}}, nil
}

// BootDevice is a server's boot device as a zip that Unraid's USB Creator
// writes to a new one. The disk assignments are in it only when asked for: old
// ones can start an array with other disks wrongly.
func (r *Restorer) BootDevice(ctx context.Context, destID, snap string, assignments bool) (Download, error) {
	a, err := r.find(ctx, destID, snap)
	if err != nil {
		return Download{}, err
	}
	n, ok := restic.Node{}, false
	if _, src := tagged(a.snap); src == jobs.SettingsTag {
		if n, ok, err = r.node(ctx, a, boot.Root); err != nil {
			return Download{}, err
		}
	}
	if !ok {
		return Download{}, refuse.Missing("That backup holds no boot device.")
	}
	name := a.snap.Host
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		name = name[:i]
	}
	return Download{Name: name + "-boot-device-" + a.snap.Time.In(r.o.Zone()).Format("2006-01-02") + ".zip", Zip: true, Size: -1, Write: func(w io.Writer) error {
		return r.zipTo(ctx, w, a, []restic.Node{n}, func(p string) string {
			if p == Assignments && !assignments {
				return ""
			}
			return strings.TrimPrefix(strings.TrimPrefix(p, boot.Root), "/")
		})
	}}, nil
}

// zipTo writes nodes to w as a zip, each file under the name rel gives it, and
// left out when that is empty. A folder comes from restic as a tar, read as it
// comes.
func (r *Restorer) zipTo(ctx context.Context, w io.Writer, a found, nodes []restic.Node, rel func(string) string) error {
	zw := zip.NewWriter(w)
	zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.BestSpeed) })
	for _, n := range nodes {
		if n.Type != "dir" {
			f, err := zw.CreateHeader(header(rel(n.Path), fs.FileMode(n.Mode)&fs.ModePerm, n.ModTime))
			if err != nil {
				return err
			}
			if err := r.o.Restic.Dump(ctx, a.repo, a.snap.ID, n.Path, f, ""); err != nil {
				return err
			}
			continue
		}
		if err := r.zipFolder(ctx, a, n.Path, rel, zw); err != nil {
			return err
		}
	}
	return zw.Close()
}

func (r *Restorer) zipFolder(ctx context.Context, a found, dir string, rel func(string) string, zw *zip.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := r.o.Restic.Dump(ctx, a.repo, a.snap.ID, dir, pw, "tar")
		_ = pw.CloseWithError(err)
		done <- err
	}()
	err := untar(tar.NewReader(pr), rel, zw)
	if err == nil {
		// What restic writes after the tar's end.
		_, err = io.Copy(io.Discard, pr)
	}
	if err != nil {
		_ = pr.CloseWithError(err)
		cancel()
	}
	if derr := <-done; err == nil {
		err = derr
	}
	return err
}

// untar copies a tar's folders, files and links to zw, each named by rel
// of its path.
func untar(tr *tar.Reader, rel func(string) string, zw *zip.Writer) error {
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := rel("/" + strings.Trim(h.Name, "/"))
		if name == "" {
			continue
		}
		mode := fs.FileMode(h.Mode) & fs.ModePerm
		switch h.Typeflag {
		case tar.TypeDir:
			_, err = zw.CreateHeader(header(name+"/", mode|fs.ModeDir, h.ModTime))
		case tar.TypeReg:
			var f io.Writer
			if f, err = zw.CreateHeader(header(name, mode, h.ModTime)); err == nil {
				_, err = io.Copy(f, tr)
			}
		case tar.TypeSymlink:
			var f io.Writer
			if f, err = zw.CreateHeader(header(name, mode|fs.ModeSymlink, h.ModTime)); err == nil {
				_, err = io.WriteString(f, h.Linkname)
			}
		}
		if err != nil {
			return fmt.Errorf("zipping %s: %w", name, err)
		}
	}
}

func header(name string, mode fs.FileMode, modified time.Time) *zip.FileHeader {
	h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modified}
	if mode.IsDir() {
		h.Method = zip.Store
	}
	h.SetMode(mode)
	return h
}
