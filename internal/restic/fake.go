package restic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// Fake is restic in memory: repositories by location, each with its
// snapshots, and every snapshot holding Files. It records what was asked.
type Fake struct {
	// Fail, when set, is asked first on every call; an error it returns is
	// the call's answer.
	Fail func(op string, r Repo) error
	// Files is every snapshot's content by absolute path; folders are
	// implied by the paths.
	Files map[string]string
	// Stat, when set, gives a file's size and time in place of its
	// content's.
	Stat func(path string) (size uint64, modified time.Time)
	// Password, when set, reads a password file; without it a file's path
	// is its password.
	Password func(file string) string
	// Repairs is what RepairSnapshots answers. It also puts each New in place
	// of its Old, with Old's id as Original as restic does, or removes Old
	// when it is Gone.
	Repairs []Repaired
	// RepairStops, when set, has the next RepairSnapshots fail once it has
	// rewritten that many.
	RepairStops int
	// Packs is the files each pack holds part of, by pack id, for Break,
	// RepairSnapshots and FindPacks.
	Packs map[string][]string

	mu     sync.Mutex
	backed []Backed
	repos  map[string]*fakeRepo
	calls  []string
	n      int
}

// Backed is a call of Backup.
type Backed struct {
	Paths []string
	BackupOptions
}

// Backed are the calls of Backup so far.
func (f *Fake) Backed() []Backed {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.backed)
}

type fakeRepo struct {
	ID       string
	Password string
	Snaps    []Snapshot
	Broken   []string
	// Lost are the files RepairPacks lost a part of.
	Lost []string
	// NoIndex is whether an index file is lost.
	NoIndex bool
	// Repaired are the snapshots RepairSnapshots rewrote, which a copy of the
	// original doesn't count as having, as their trees differ.
	Repaired map[string]bool
}

// LoseIndex loses the index at r: until RepairIndex every backup there looks
// lost.
func (f *Fake) LoseIndex(r Repo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repos[r.location()].NoIndex = true
}

// Break damages packs at r: Check finds them until RepairPacks removes them.
func (f *Fake) Break(r Repo, packs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fr := f.repos[r.location()]; fr != nil {
		fr.Broken = append(fr.Broken, packs...)
	}
}

// Calls are the calls so far: "backup local:/mnt/disks/usb".
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// open records op and returns r's repository; the caller holds f.mu.
func (f *Fake) open(op string, r Repo) (*fakeRepo, error) {
	f.calls = append(f.calls, op+" "+r.location())
	if f.Fail != nil {
		if err := f.Fail(op, r); err != nil {
			return nil, err
		}
	}
	fr := f.repos[r.location()]
	switch {
	case op == "init":
		if fr != nil {
			return nil, &Error{Op: op, Message: "config file already exists", Code: 1}
		}
	case fr == nil:
		return nil, &Error{Op: op, Kind: NoRepository, Message: "repository does not exist", Code: 10}
	case fr.Password != f.password(r):
		return nil, &Error{Op: op, Kind: WrongPassword, Message: "wrong password or no key found", Code: 12}
	}
	return fr, nil
}

// Save is every repository as JSON, for Load.
func (f *Fake) Save() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return json.Marshal(saved{f.repos, f.n})
}

// Load puts back what Save gave.
func (f *Fake) Load(b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var s saved
	err := json.Unmarshal(b, &s)
	f.repos, f.n = s.Repos, s.N
	return err
}

type saved struct {
	Repos map[string]*fakeRepo
	N     int
}

// file is the file at p.
func (f *Fake) file(p string) Node {
	n := Node{Name: path.Base(p), Path: p, Type: "file", Size: uint64(len(f.Files[p]))}
	if f.Stat != nil {
		n.Size, n.ModTime = f.Stat(p)
	}
	return n
}

func (f *Fake) password(r Repo) string {
	if f.Password == nil {
		return r.PasswordFile
	}
	return f.Password(r.PasswordFile)
}

func (f *Fake) id() string {
	f.n++
	return fmt.Sprintf("%08x%056x", f.n, 0)
}

func (f *Fake) Version(context.Context) (string, error) { return "0.20.0", nil }

func (f *Fake) Init(_ context.Context, r Repo) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.open("init", r); err != nil {
		return "", err
	}
	if f.repos == nil {
		f.repos = map[string]*fakeRepo{}
	}
	fr := &fakeRepo{ID: f.id(), Password: f.password(r)}
	f.repos[r.location()] = fr
	return fr.ID, nil
}

func (f *Fake) InitFrom(ctx context.Context, r, from Repo) (string, error) {
	f.mu.Lock()
	_, err := f.open("open", from)
	f.mu.Unlock()
	if err != nil {
		return "", err
	}
	return f.Init(ctx, r)
}

func (f *Fake) Open(_ context.Context, r Repo) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("open", r)
	if err != nil {
		return "", err
	}
	return fr.ID, nil
}

func (f *Fake) Backup(_ context.Context, r Repo, paths []string, o BackupOptions, progress func(Progress)) (BackupSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("backup", r)
	if err != nil {
		return BackupSummary{}, err
	}
	f.backed = append(f.backed, Backed{paths, o})
	var files, bytes uint64
	for p := range f.Files {
		if slices.ContainsFunc(paths, func(root string) bool { return within(p, root) }) {
			files++
			bytes += f.file(p).Size
		}
	}
	if progress != nil {
		progress(Progress{Fraction: 1, BytesDone: bytes, BytesTotal: bytes, FilesDone: files, FilesTotal: files})
	}
	t := o.Time
	if t.IsZero() {
		t = time.Now()
	}
	s := Snapshot{ID: f.id(), Time: t, Host: o.Host, Paths: paths, Tags: o.Tags, Files: files, Bytes: bytes}
	s.Tree = "tree " + s.ID
	fr.Snaps = append(fr.Snaps, s)
	return BackupSummary{SnapshotID: s.ID, FilesNew: files, TotalFiles: files, TotalBytes: bytes, DataAdded: bytes, DataStored: bytes}, nil
}

func (f *Fake) Free(_ context.Context, r Repo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := f.open("free", r)
	return err
}

func (f *Fake) Copy(_ context.Context, from, to Repo, o CopyOptions, progress func(Progress)) ([]Copied, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	src, err := f.open("copy", from)
	if err != nil {
		return nil, err
	}
	dst, err := f.open("copy", to)
	if err != nil {
		return nil, err
	}
	var copied []Copied
	for _, s := range src.Snaps {
		if !hasTag(s, o.Tags) || (len(o.Snapshots) > 0 && !slices.Contains(o.Snapshots, s.ID)) {
			continue
		}
		orig := s.Root()
		if slices.ContainsFunc(dst.Snaps, func(d Snapshot) bool { return d.Original == orig && !dst.Repaired[d.ID] || d.ID == orig }) {
			continue
		}
		c := s
		c.ID, c.Original = f.id(), orig
		dst.Snaps = append(dst.Snaps, c)
		copied = append(copied, Copied{From: s.ID[:8], To: c.ID[:8]})
	}
	if progress != nil {
		progress(Progress{Fraction: 1})
	}
	return copied, nil
}

func (f *Fake) Prune(_ context.Context, r Repo, _ PruneOptions) (PruneSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := f.open("prune", r)
	return PruneSummary{}, err
}

func (f *Fake) Check(_ context.Context, r Repo, _ float64) (CheckResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("check", r)
	if err != nil {
		return CheckResult{}, err
	}
	return CheckResult{Errors: len(fr.Broken) + len(f.repairs(fr)), BrokenPacks: slices.Clone(fr.Broken)}, nil
}

func (f *Fake) Snapshots(_ context.Context, r Repo, tags []string) ([]Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("snapshots", r)
	if err != nil {
		return nil, err
	}
	var out []Snapshot
	for _, s := range fr.Snaps {
		if hasTag(s, tags) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *Fake) snapshot(fr *fakeRepo, id string) error {
	for _, s := range fr.Snaps {
		if strings.HasPrefix(s.ID, id) {
			return nil
		}
	}
	return &Error{Op: "find snapshot", Message: "no matching ID found for prefix " + id, Code: 1}
}

func (f *Fake) Ls(_ context.Context, r Repo, snapshot, dir string) ([]Node, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("ls", r)
	if err != nil {
		return nil, err
	}
	if err := f.snapshot(fr, snapshot); err != nil {
		return nil, err
	}
	dir = path.Clean("/" + dir)
	seen := map[string]bool{}
	var out []Node
	for p := range f.Files {
		rel, ok := strings.CutPrefix(p, strings.TrimSuffix(dir, "/")+"/")
		if !ok {
			continue
		}
		name, _, deeper := strings.Cut(rel, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		n := Node{Name: name, Path: path.Join(dir, name), Type: "dir"}
		if !deeper {
			n = f.file(p)
		}
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b Node) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (f *Fake) Find(_ context.Context, r Repo, pattern string, tags []string) ([]Match, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("find", r)
	if err != nil {
		return nil, err
	}
	var out []Match
	for _, s := range fr.Snaps {
		if !hasTag(s, tags) {
			continue
		}
		for p := range f.Files {
			ok, _ := path.Match(strings.ToLower(pattern), strings.ToLower(path.Base(p)))
			if ok && slices.ContainsFunc(s.Paths, func(root string) bool { return within(p, root) }) {
				out = append(out, Match{Snapshot: s.ID, Node: f.file(p)})
			}
		}
	}
	return out, nil
}

func (f *Fake) Stats(_ context.Context, r Repo, o StatsOptions) (Stats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("stats", r)
	if err != nil {
		return Stats{}, err
	}
	var st Stats
	var roots []string
	for _, s := range fr.Snaps {
		if hasTag(s, o.Tags) {
			st.SnapshotCount++
			roots = append(roots, s.Paths...)
		}
	}
	for p := range f.Files {
		if slices.ContainsFunc(roots, func(root string) bool { return within(p, root) }) {
			st.TotalSize += f.file(p).Size
			st.FileCount++
		}
	}
	return st, nil
}

func (f *Fake) Restore(_ context.Context, r Repo, snapshot string, includes []string, _ string, o RestoreOptions, progress func(Progress)) (RestoreSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("restore", r)
	if err != nil {
		return RestoreSummary{}, err
	}
	if err := f.snapshot(fr, snapshot); err != nil {
		return RestoreSummary{}, err
	}
	var sum RestoreSummary
	for p := range f.Files {
		rel, ok := strings.CutPrefix(p, strings.TrimSuffix(o.Root, "/"))
		if !ok || (o.Root != "" && rel != "" && rel[0] != '/') {
			continue
		}
		in := func(i string) bool { return within(rel, i) }
		if len(includes) > 0 && !slices.ContainsFunc(includes, in) || slices.ContainsFunc(o.Excludes, in) {
			continue
		}
		sum.TotalFiles++
		sum.FilesRestored++
		size := f.file(p).Size
		sum.TotalBytes += size
		sum.BytesRestored += size
	}
	if progress != nil {
		progress(Progress{Fraction: 1, BytesDone: sum.TotalBytes, BytesTotal: sum.TotalBytes, FilesDone: sum.TotalFiles, FilesTotal: sum.TotalFiles})
	}
	return sum, nil
}

// Dump writes the file's content; for a folder it writes the paths below
// it, one a line, in place of an archive.
func (f *Fake) Dump(_ context.Context, r Repo, snapshot, p string, w io.Writer, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("dump", r)
	if err != nil {
		return err
	}
	if err := f.snapshot(fr, snapshot); err != nil {
		return err
	}
	if c, ok := f.Files[p]; ok {
		_, err := io.WriteString(w, c)
		return err
	}
	var below []string
	for q := range f.Files {
		if within(q, p) {
			below = append(below, q)
		}
	}
	if len(below) == 0 {
		return &Error{Op: "dump", Message: fmt.Sprintf("cannot dump file: path %q not found in snapshot", p), Code: 1}
	}
	slices.Sort(below)
	_, err = io.WriteString(w, strings.Join(below, "\n")+"\n")
	return err
}

func (f *Fake) Unlock(_ context.Context, r Repo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := f.open("unlock", r)
	return err
}

func (f *Fake) RepairIndex(_ context.Context, r Repo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("repair index", r)
	if err == nil {
		fr.NoIndex = false
	}
	return err
}

func (f *Fake) RepairPacks(_ context.Context, r Repo, packs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("repair packs", r)
	if err != nil {
		return err
	}
	for _, p := range packs {
		if slices.Contains(fr.Broken, p) {
			fr.Lost = append(fr.Lost, f.Packs[p]...)
		}
	}
	fr.Broken = slices.DeleteFunc(fr.Broken, func(p string) bool { return slices.Contains(packs, p) })
	return nil
}

// repairs are what fr's snapshots lost.
func (f *Fake) repairs(fr *fakeRepo) []Repaired {
	var out []Repaired
	for _, s := range fr.Snaps {
		if fr.NoIndex {
			out = append(out, Repaired{Old: s, Dirs: []string{"/"}, Gone: true})
			continue
		}
		if i := slices.IndexFunc(f.Repairs, func(rep Repaired) bool { return rep.Old.ID == s.ID }); i >= 0 {
			rep := f.Repairs[i]
			rep.Old = s
			out = append(out, rep)
			continue
		}
		rep := Repaired{Old: s}
		for _, p := range fr.Lost {
			if !fr.Repaired[s.ID] && slices.ContainsFunc(s.Paths, func(root string) bool { return within(p, root) }) && !slices.Contains(rep.Files, p) {
				rep.Files = append(rep.Files, p)
			}
		}
		if len(rep.Files) > 0 {
			out = append(out, rep)
		}
	}
	return out
}

// RepairSnapshots answers Repairs, and rewrites every snapshot holding a file
// RepairPacks lost a part of.
func (f *Fake) RepairSnapshots(_ context.Context, r Repo, _ []string, dryRun bool) ([]Repaired, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	op := "repair snapshots"
	if dryRun {
		op += " --dry-run"
	}
	fr, err := f.open(op, r)
	if err != nil {
		return nil, err
	}
	out := f.repairs(fr)
	if dryRun {
		for i := range out {
			out[i].New = ""
		}
		return out, nil
	}
	if fr.Repaired == nil {
		fr.Repaired = map[string]bool{}
	}
	for k, rep := range out {
		if f.RepairStops > 0 && k == f.RepairStops {
			f.RepairStops = 0
			return nil, &Error{Op: op, Message: "connection lost", Code: 1}
		}
		i := slices.IndexFunc(fr.Snaps, func(s Snapshot) bool { return s.ID == rep.Old.ID })
		if rep.Gone {
			fr.Snaps = slices.Delete(fr.Snaps, i, i+1)
			continue
		}
		if rep.New == "" {
			out[k].New = f.id()
		}
		fr.Snaps[i].ID, fr.Snaps[i].Original, fr.Snaps[i].Tree = out[k].New, rep.Old.Root(), "tree "+out[k].New
		fr.Repaired[out[k].New] = true
	}
	fr.Lost = nil
	return out, nil
}

// FindPacks names, in each snapshot, the files of Packs within its paths.
func (f *Fake) FindPacks(_ context.Context, r Repo, packs []string) ([]Match, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("find", r)
	if err != nil {
		return nil, err
	}
	var out []Match
	for _, s := range fr.Snaps {
		for _, pk := range packs {
			for _, p := range f.Packs[pk] {
				if slices.ContainsFunc(s.Paths, func(root string) bool { return within(p, root) }) {
					out = append(out, Match{Snapshot: s.ID, Node: Node{Name: path.Base(p), Path: p, Type: "file"}})
				}
			}
		}
	}
	return out, nil
}

func (f *Fake) ForgetSnapshots(_ context.Context, r Repo, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fr, err := f.open("forget", r)
	if err != nil {
		return err
	}
	fr.Snaps = slices.DeleteFunc(fr.Snaps, func(s Snapshot) bool {
		return slices.ContainsFunc(ids, func(id string) bool { return strings.HasPrefix(s.ID, id) })
	})
	return nil
}

func within(p, dir string) bool {
	dir = strings.TrimSuffix(dir, "/")
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func hasTag(s Snapshot, tags []string) bool {
	return len(tags) == 0 || slices.ContainsFunc(tags, func(t string) bool { return slices.Contains(s.Tags, t) })
}
