package restic

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// stopGrace is how long restic gets after SIGINT before it is killed. It may
// finish sending a pack first, and the array waits 30 seconds at the most for
// the daemon to let go of /mnt.
var stopGrace = 20 * time.Second

// How long a run waits for another server's, which can be a tidy-up of a
// large destination, and how often Free looks.
var (
	lockWait = 10 * time.Minute
	lockLook = 5 * time.Second
)

// writes are the commands that take the repository's lock. reads take none, so
// that they go on while another server tidies up.
var (
	writes = map[string]bool{"backup": true, "copy": true, "forget": true, "prune": true, "check": true, "repair": true}
	reads  = map[string]bool{"restore": true, "snapshots": true, "list": true, "ls": true, "find": true, "stats": true, "dump": true, "cat": true}
)

// Exec runs the restic program.
type Exec struct {
	mu sync.Mutex
	s  Settings
}

func New(s Settings) *Exec { return &Exec{s: s} }

// Set replaces the settings for the runs that start from now on.
func (e *Exec) Set(s Settings) {
	e.mu.Lock()
	e.s = s
	e.mu.Unlock()
}

func (e *Exec) settings() Settings {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.s
}

// job is one restic run.
type job struct {
	words      string
	repo, from *Repo
	background bool
	args       []string
	// out is given each line restic writes to stdout; raw, when set, takes
	// stdout as it is.
	out func([]byte)
	raw io.Writer
	dir string
	// now is whether it fails rather than wait for another's lock.
	now bool
	// behind has folders shown in place of links among paths.
	paths  []string
	behind map[string]string
	// into is shown to restic at the empty folder at.
	into *os.File
	at   string
}

type waitKey struct{}

// OnWait has f told when a run started with the context it returns begins to
// wait for another that holds the repository, and when it goes on.
func OnWait(ctx context.Context, f func(waiting bool)) context.Context {
	return context.WithValue(ctx, waitKey{}, f)
}

func waiting(ctx context.Context, on bool) {
	if f, ok := ctx.Value(waitKey{}).(func(bool)); ok {
		f(on)
	}
}

// do runs j. One that finds the repository locked runs again once the locks
// nobody holds are removed; restic writes nothing before it has its lock.
func (e *Exec) do(ctx context.Context, j job) (*stderrLog, error) {
	word := strings.Fields(j.words)[0]
	if reads[word] {
		j.args = append([]string{"--no-lock"}, j.args...)
		log, err := e.run(ctx, j)
		var re *Error
		if errors.As(err, &re) && re.Kind == Failed && log.missing {
			re.Kind = Moved
		}
		return log, err
	}
	log, err := e.run(ctx, j)
	if !writes[word] || KindOf(err) != Locked || ctx.Err() != nil || e.Unlock(ctx, *j.repo) != nil || j.from != nil && e.Unlock(ctx, *j.from) != nil {
		return log, err
	}
	if j.now {
		return e.run(ctx, j)
	}
	waiting(ctx, true)
	defer waiting(ctx, false)
	j.args = append([]string{"--retry-lock=" + lockWait.String()}, j.args...)
	out, once := j.out, sync.Once{}
	j.out = func(b []byte) {
		once.Do(func() { waiting(ctx, false) })
		if out != nil {
			out(b)
		}
	}
	return e.run(ctx, j)
}

// Free implements Engine.
func (e *Exec) Free(ctx context.Context, r Repo) error {
	holder, err := e.holder(ctx, r)
	if err != nil || holder == "" {
		return err
	}
	if err := e.Unlock(ctx, r); err != nil {
		return err
	}
	waiting(ctx, true)
	defer waiting(ctx, false)
	for end := time.Now().Add(lockWait); ; {
		if holder, err = e.holder(ctx, r); err != nil || holder == "" {
			return err
		}
		if time.Now().After(end) {
			return &Error{Op: "backup", Kind: Locked, Holder: holder, Message: "repository is locked by " + holder}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockLook):
		}
	}
}

// holder is who has r to itself, as a tidy-up does, which keeps a backup out.
func (e *Exec) holder(ctx context.Context, r Repo) (string, error) {
	ids, err := e.ids(ctx, r, "locks")
	if err != nil {
		return "", err
	}
	for _, id := range ids {
		var buf bytes.Buffer
		// One that can't be read was let go of meanwhile.
		if _, err := e.do(ctx, job{words: "cat lock", repo: &r, args: []string{id}, out: func(b []byte) { buf.Write(b) }}); err != nil {
			if k := KindOf(err); ctx.Err() != nil || k != Failed && k != Moved {
				return "", err
			}
			continue
		}
		var l struct {
			Exclusive bool   `json:"exclusive"`
			Hostname  string `json:"hostname"`
		}
		if json.Unmarshal(buf.Bytes(), &l) == nil && l.Exclusive {
			return cmp.Or(l.Hostname, "another server"), nil
		}
	}
	return "", nil
}

func (e *Exec) run(ctx context.Context, j job) (*stderrLog, error) {
	s := e.settings()
	c, err := s.build(os.Environ(), j.repo, j.from, j.background, strings.Fields(j.words), j.args...)
	if err != nil {
		return nil, err
	}

	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(runCtx, s.Bin, c.args...)
	cmd.Env = c.env
	cmd.Dir = j.dir
	if err := apart(cmd, s.Hostname, j.paths, j.behind, j.into, j.at); err != nil {
		return nil, fmt.Errorf("restic %s: %w", j.words, err)
	}
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = stopGrace
	log := &stderrLog{retrying: stop}
	errw := &lines{fn: log.line}
	cmd.Stderr = errw
	outw := &lines{fn: j.out}
	if j.raw != nil {
		cmd.Stdout = j.raw
	} else {
		cmd.Stdout = outw
	}
	priority := ""
	if c.background {
		priority = s.Priority
	}
	if err := start(cmd, priority); err != nil {
		return log, fmt.Errorf("restic %s: %w", j.words, err)
	}
	err = cmd.Wait()
	errw.flush()
	outw.flush()
	if err == nil {
		return log, nil
	}
	if ctx.Err() != nil {
		return log, fmt.Errorf("restic %s: %w", j.words, ctx.Err())
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return log, fmt.Errorf("restic %s: %w", j.words, err)
	}
	return log, log.err(j.words, ee.ExitCode())
}

// ask runs j, which restic answers with one line of JSON, into v.
func (e *Exec) ask(ctx context.Context, j job, v any) (*stderrLog, error) {
	var bad error
	j.out = decode(v, &bad)
	log, err := e.do(ctx, j)
	if err == nil && bad != nil {
		err = fmt.Errorf("restic %s: %w", j.words, bad)
	}
	return log, err
}

// decode unmarshals each JSON line into v. bad is why the last one couldn't be.
func decode(v any, bad *error) func([]byte) {
	return func(b []byte) {
		if b[0] == '{' || b[0] == '[' {
			*bad = json.Unmarshal(b, v)
		}
	}
}

func (e *Exec) Version(ctx context.Context) (string, error) {
	var v struct{ Version string }
	if _, err := e.ask(ctx, job{words: "version"}, &v); err != nil {
		return "", err
	}
	return v.Version, nil
}

func (e *Exec) Init(ctx context.Context, r Repo) (string, error) {
	var v struct{ ID string }
	_, err := e.ask(ctx, job{words: "init", repo: &r}, &v)
	return v.ID, err
}

func (e *Exec) InitFrom(ctx context.Context, r, from Repo) (string, error) {
	var v struct{ ID string }
	_, err := e.ask(ctx, job{words: "init", repo: &r, from: &from, args: []string{"--copy-chunker-params"}}, &v)
	return v.ID, err
}

func (e *Exec) Open(ctx context.Context, r Repo) (string, error) {
	// cat config prints the config indented over several lines.
	var buf bytes.Buffer
	_, err := e.do(ctx, job{words: "cat config", repo: &r, out: func(b []byte) { buf.Write(b) }})
	if err != nil {
		return "", err
	}
	var v struct{ ID string }
	if err := json.Unmarshal(buf.Bytes(), &v); err != nil {
		return "", fmt.Errorf("restic cat config: %w", err)
	}
	return v.ID, nil
}

func (e *Exec) Backup(ctx context.Context, r Repo, paths []string, o BackupOptions, progress func(Progress)) (BackupSummary, error) {
	args, err := backupArgs(paths, o)
	if err != nil {
		return BackupSummary{}, err
	}
	var sum BackupSummary
	done := false
	log, err := e.do(ctx, job{words: "backup", repo: &r, background: true, args: args, paths: paths, behind: o.Behind, now: o.NoWait, out: func(b []byte) {
		done = backupLine(b, &sum, progress) || done
	}})
	if err != nil && (KindOf(err) != Incomplete || !done) {
		return BackupSummary{}, err
	}
	if !done {
		return BackupSummary{}, errors.New("restic backup: no summary")
	}
	sum.Unreadable, sum.UnreadableCount = log.files, log.nfiles
	return sum, err
}

var (
	copiedRE   = regexp.MustCompile(`^snapshot (\w+) saved, copied from source snapshot (\w+)`)
	copyProgRE = regexp.MustCompile(`^\[[0-9:]+\]\s+([0-9.]+)%\s+\d+ / \d+ packs copied`)
)

func (e *Exec) Copy(ctx context.Context, from, to Repo, o CopyOptions, progress func(Progress)) ([]Copied, error) {
	args, err := copyArgs(o)
	if err != nil {
		return nil, err
	}
	var copied []Copied
	// copy has no JSON output.
	_, err = e.do(ctx, job{words: "copy", repo: &to, from: &from, background: true, args: args, out: func(b []byte) {
		copied = copyLine(string(b), copied, progress)
	}})
	return copied, err
}

func copyLine(s string, copied []Copied, progress func(Progress)) []Copied {
	if m := copiedRE.FindStringSubmatch(s); m != nil {
		return append(copied, Copied{From: m[2], To: m[1]})
	}
	if m := copyProgRE.FindStringSubmatch(s); m != nil && progress != nil {
		var pct float64
		if _, err := fmt.Sscan(m[1], &pct); err == nil {
			progress(Progress{Fraction: pct / 100})
		}
	}
	return copied
}

func (e *Exec) Prune(ctx context.Context, r Repo, o PruneOptions) (PruneSummary, error) {
	var v jsonPrune
	if _, err := e.ask(ctx, job{words: "prune", repo: &r, background: true, args: pruneArgs(o)}, &v); err != nil {
		return PruneSummary{}, err
	}
	if v.MessageType != "summary" {
		return PruneSummary{}, errors.New("restic prune: no summary")
	}
	return v.summary(), nil
}

func (e *Exec) Check(ctx context.Context, r Repo, readPercent float64) (CheckResult, error) {
	var v jsonCheck
	log, err := e.ask(ctx, job{words: "check", repo: &r, background: true, args: checkArgs(readPercent)}, &v)
	if v.MessageType != "summary" {
		if err == nil {
			err = errors.New("restic check: no summary")
		}
		return CheckResult{}, err
	}
	// Damage found ends check with status 1 after its summary.
	if KindOf(err) == Failed && v.NumErrors > 0 {
		err = nil
	}
	return checkResult(v, log.notes), err
}

func (e *Exec) RepairIndex(ctx context.Context, r Repo) error {
	_, err := e.do(ctx, job{words: "repair index", repo: &r, background: true})
	return err
}

func (e *Exec) RepairPacks(ctx context.Context, r Repo, packs []string) error {
	if len(packs) == 0 {
		return nil
	}
	// repair packs saves a copy of each pack it removes in its working
	// directory; nothing reads them.
	dir, err := os.MkdirTemp(e.settings().TempDir, "repair-")
	if err != nil {
		return fmt.Errorf("restic repair packs: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	_, err = e.do(ctx, job{words: "repair packs", repo: &r, background: true, dir: dir, args: append([]string{"--"}, packs...)})
	return err
}

func (e *Exec) RepairSnapshots(ctx context.Context, r Repo, broken []string, dryRun bool) ([]Repaired, error) {
	flags := []string{"--forget"}
	if dryRun {
		flags = append(flags, "--dry-run")
	}
	var rp repairLog
	run := func(args ...string) error {
		_, err := e.do(ctx, job{words: "repair snapshots", repo: &r, background: true, args: args, out: rp.line})
		return err
	}
	before, err := e.Snapshots(ctx, r, nil)
	if err != nil && len(broken) == 0 {
		return nil, err
	}
	rest := slices.Clone(flags)
	if len(broken) > 0 {
		// The cache may still hold a good copy of a broken snapshot file,
		// and restic would read that and keep the file.
		if err := run(slices.Concat(flags, []string{"--no-cache", "--"}, broken)...); err != nil {
			return nil, err
		}
		if dryRun {
			// restic goes through all the others only once those are removed.
			ids, err := e.ids(ctx, r, "snapshots")
			if err != nil {
				return nil, err
			}
			ids = slices.DeleteFunc(ids, func(id string) bool { return slices.Contains(broken, id) })
			if len(ids) == 0 {
				return rp.repaired(before, nil), nil
			}
			rest = append(append(rest, "--"), ids...)
		}
	}
	if err := run(rest...); err != nil {
		return nil, err
	}
	if dryRun {
		return rp.repaired(before, nil), nil
	}
	after, err := e.Snapshots(ctx, r, nil)
	if err != nil {
		return nil, err
	}
	return rp.repaired(before, after), nil
}

// ids are the names of the files of a kind in a repository, whether they can be
// read or not.
func (e *Exec) ids(ctx context.Context, r Repo, kind string) ([]string, error) {
	var ids []string
	_, err := e.do(ctx, job{words: "list " + kind, repo: &r, background: true, out: func(b []byte) {
		if idRE.Match(b) {
			ids = append(ids, string(b))
		}
	}})
	return ids, err
}

func (e *Exec) ForgetSnapshots(ctx context.Context, r Repo, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := e.do(ctx, job{words: "forget", repo: &r, background: true, args: append([]string{"--"}, ids...)})
	return err
}

func (e *Exec) Snapshots(ctx context.Context, r Repo, tags []string) ([]Snapshot, error) {
	args, err := tagFlags(tags)
	if err != nil {
		return nil, err
	}
	var v []jsonSnapshot
	if _, err := e.ask(ctx, job{words: "snapshots", repo: &r, args: args}, &v); err != nil {
		return nil, err
	}
	out := make([]Snapshot, len(v))
	for i, s := range v {
		out[i] = s.snapshot()
	}
	return out, nil
}

func (e *Exec) Ls(ctx context.Context, r Repo, snapshot, dir string) ([]Node, error) {
	dir = path.Clean("/" + dir)
	var nodes []Node
	// Given a folder and no --recursive, ls reads only the trees on the way
	// to it and the folder's own, and prints the folder first.
	_, err := e.do(ctx, job{words: "ls", repo: &r, args: []string{"--", snapshot, dir}, out: func(b []byte) {
		if n, ok := lsLine(b); ok && n.Path != dir {
			nodes = append(nodes, n)
		}
	}})
	return nodes, err
}

func (e *Exec) Find(ctx context.Context, r Repo, pattern string, tags []string) ([]Match, error) {
	args, err := tagFlags(tags)
	if err != nil {
		return nil, err
	}
	var v []jsonFind
	if _, err := e.ask(ctx, job{words: "find", repo: &r, args: append(args, "--ignore-case", "--", pattern)}, &v); err != nil {
		return nil, err
	}
	var out []Match
	for _, f := range v {
		for _, n := range f.Matches {
			out = append(out, Match{Snapshot: f.Snapshot, Node: n.node()})
		}
	}
	return out, nil
}

func (e *Exec) FindPacks(ctx context.Context, r Repo, packs []string) ([]Match, error) {
	if len(packs) == 0 {
		return nil, nil
	}
	var v []jsonPackFind
	if _, err := e.ask(ctx, job{words: "find", repo: &r, background: true, args: append([]string{"--pack", "--"}, packs...)}, &v); err != nil {
		return nil, err
	}
	// A file is named once for each of its blobs in the packs.
	type seen struct{ snapshot, path string }
	done := map[seen]bool{}
	var out []Match
	for _, f := range v {
		if done[seen{f.Snapshot, f.Path}] {
			continue
		}
		done[seen{f.Snapshot, f.Path}] = true
		typ := "file"
		if f.ObjectType == "tree" {
			typ = "dir"
		}
		out = append(out, Match{Snapshot: f.Snapshot, Node: Node{Name: path.Base(f.Path), Path: f.Path, Type: typ}})
	}
	return out, nil
}

func (e *Exec) Stats(ctx context.Context, r Repo, o StatsOptions) (Stats, error) {
	args, err := statsArgs(o)
	if err != nil {
		return Stats{}, err
	}
	var v jsonStats
	if _, err := e.ask(ctx, job{words: "stats", repo: &r, args: args}, &v); err != nil {
		return Stats{}, err
	}
	return Stats{TotalSize: v.TotalSize, UncompressedSize: v.TotalUncompressedSize, FileCount: v.TotalFileCount, SnapshotCount: v.SnapshotsCount}, nil
}

func (e *Exec) Restore(ctx context.Context, r Repo, snapshot string, includes []string, target string, o RestoreOptions, progress func(Progress)) (RestoreSummary, error) {
	var sum RestoreSummary
	done := false
	if o.Into != nil && runtime.GOOS == "linux" {
		dir, err := os.MkdirTemp(e.settings().TempDir, "into-")
		if err != nil {
			return sum, err
		}
		defer func() { _ = os.Remove(dir) }()
		target = dir
	}
	log, err := e.do(ctx, job{words: "restore", repo: &r, into: o.Into, at: target, args: restoreArgs(snapshot, includes, target, o), out: func(b []byte) {
		done = restoreLine(b, &sum, progress) || done
		if l, ok := readLine(b); ok && l.MessageType == "verbose_status" {
			switch {
			case l.Action == "updated" && o.Updated != nil:
				o.Updated(l.Item)
			case l.Action == "restored" && o.Restored != nil:
				o.Restored(l.Item, l.Size)
			}
		}
	}})
	var re *Error
	// Files it could not write end restore with status 1 after its summary.
	if errors.As(err, &re) && (re.Kind == Failed || re.Kind == Moved) && done && log.nfiles > 0 {
		re.Kind = Incomplete
	}
	if err != nil && KindOf(err) != Incomplete {
		return RestoreSummary{}, err
	}
	if !done {
		return RestoreSummary{}, errors.New("restic restore: no summary")
	}
	sum.Failed, sum.FailedCount = log.files, log.nfiles
	return sum, err
}

func (e *Exec) Dump(ctx context.Context, r Repo, snapshot, p string, w io.Writer, archive string) error {
	var args []string
	if archive != "" {
		args = append(args, "--archive="+archive)
	}
	_, err := e.do(ctx, job{words: "dump", repo: &r, args: append(args, "--", snapshot, p), raw: w})
	return err
}

func (e *Exec) Unlock(ctx context.Context, r Repo) error {
	_, err := e.do(ctx, job{words: "unlock", repo: &r, out: func([]byte) {}})
	return err
}

// lines calls fn with each line written to it.
type lines struct {
	fn  func([]byte)
	buf []byte
}

func (w *lines) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		w.emit(w.buf[:i])
		w.buf = w.buf[i+1:]
	}
}

func (w *lines) flush() {
	if len(w.buf) > 0 {
		w.emit(w.buf)
		w.buf = nil
	}
}

func (w *lines) emit(b []byte) {
	if b = bytes.TrimSpace(b); len(b) > 0 && w.fn != nil {
		w.fn(b)
	}
}
