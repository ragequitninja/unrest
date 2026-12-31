package restic

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	mathrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// These run the restic named by RESTIC_BIN on repositories in a temporary
// folder.
func engine(t *testing.T) (*Exec, string) {
	t.Helper()
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	dir := t.TempDir()
	for _, d := range []string{"cache", "tmp"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return New(Settings{Bin: bin, CacheDir: filepath.Join(dir, "cache"), TempDir: filepath.Join(dir, "tmp"), Cores: 2, Priority: "low"}), dir
}

func newRepo(t *testing.T, dir, name, password string) Repo {
	t.Helper()
	pw := filepath.Join(dir, name+".key")
	if err := os.WriteFile(pw, []byte(password+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Repo{Dir: filepath.Join(dir, name), PasswordFile: pw, PackSize: 8, Compression: CompressionAuto}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRestic(t *testing.T) {
	e, dir := engine(t)
	ctx := context.Background()
	a := newRepo(t, dir, "a", "first secret")
	src := filepath.Join(dir, "docs")
	writeFiles(t, src, map[string]string{"a[1].txt": "one", "letters/b.txt": "bee", "letters/old/c.txt": "sea"})

	if v, err := e.Version(ctx); err != nil || v != "0.20.0" {
		t.Fatalf("version %q %v", v, err)
	}
	id, err := e.Init(ctx, a)
	if err != nil || len(id) != 64 {
		t.Fatalf("init %q %v", id, err)
	}
	if got, err := e.Open(ctx, a); err != nil || got != id {
		t.Fatalf("open %q %v", got, err)
	}

	opts := BackupOptions{Tags: []string{"backup:1", "share:docs"}, Host: "nas"}
	first, err := e.Backup(ctx, a, []string{src}, opts, nil)
	if err != nil || first.FilesNew != 3 || first.SnapshotID == "" {
		t.Fatalf("first backup %+v %v", first, err)
	}
	writeFiles(t, src, map[string]string{"letters/b.txt": "bumblebee", "d.txt": "dee"})
	second, err := e.Backup(ctx, a, []string{src}, opts, nil)
	if err != nil || second.FilesNew != 1 || second.FilesChanged != 1 || second.FilesUnmodified != 2 {
		t.Fatalf("second backup %+v %v", second, err)
	}

	snaps, err := e.Snapshots(ctx, a, []string{"share:docs", "share:other"})
	if err != nil || len(snaps) != 2 || snaps[1].ID != second.SnapshotID || snaps[1].Host != "nas" || snaps[1].Files != 4 {
		t.Fatalf("snapshots %+v %v", snaps, err)
	}
	if none, err := e.Snapshots(ctx, a, []string{"share:other"}); err != nil || len(none) != 0 {
		t.Errorf("other tag %+v %v", none, err)
	}

	nodes, err := e.Ls(ctx, a, second.SnapshotID, src+"/letters/")
	if err != nil || len(nodes) != 2 || nodes[0].Name != "b.txt" || nodes[0].Size != 9 || nodes[1].Name != "old" || nodes[1].Type != "dir" {
		t.Errorf("ls %+v %v", nodes, err)
	}
	matches, err := e.Find(ctx, a, "B.TXT", []string{"backup:1"})
	if err != nil || len(matches) != 2 || matches[0].Path != src+"/letters/b.txt" {
		t.Errorf("find %+v %v", matches, err)
	}

	target := filepath.Join(dir, "restored")
	sum, err := e.Restore(ctx, a, first.SnapshotID, []string{src + "/a[1].txt"}, target, RestoreOptions{}, nil)
	if err != nil || readFile(t, target+src+"/a[1].txt") != "one" {
		t.Fatalf("restore one %+v %v", sum, err)
	}
	if _, err := os.Stat(target + src + "/letters"); !os.IsNotExist(err) {
		t.Errorf("restored more than included: %v", err)
	}
	sum, err = e.Restore(ctx, a, second.SnapshotID, nil, target, RestoreOptions{Root: src + "/letters"}, nil)
	if err != nil || sum.FilesRestored == 0 || readFile(t, target+"/b.txt") != "bumblebee" || readFile(t, target+"/old/c.txt") != "sea" {
		t.Fatalf("restore root %+v %v", sum, err)
	}
	sum, err = e.Restore(ctx, a, second.SnapshotID, nil, target, RestoreOptions{Root: src + "/letters", Overwrite: "if-changed", DryRun: true}, nil)
	if err != nil || sum.FilesSkipped == 0 {
		t.Errorf("restore again %+v %v", sum, err)
	}

	var out bytes.Buffer
	if err := e.Dump(ctx, a, second.SnapshotID, src+"/letters/b.txt", &out, ""); err != nil || out.String() != "bumblebee" {
		t.Errorf("dump %q %v", out.String(), err)
	}
	out.Reset()
	if err := e.Dump(ctx, a, second.SnapshotID, src+"/letters", &out, "zip"); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil || !slices.ContainsFunc(zr.File, func(f *zip.File) bool { return strings.HasSuffix(f.Name, "letters/old/c.txt") }) {
		t.Errorf("dump zip %v", err)
	}

	// Forget: three days of nightly runs for one backup, one for another.
	for _, day := range []int{1, 2, 2, 3} {
		when := time.Date(2026, 11, day, 3, 0, 0, 0, time.UTC)
		if _, err := e.Backup(ctx, a, []string{src}, BackupOptions{Tags: []string{"backup:2", "share:docs"}, Host: "nas", Time: when}, nil); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := e.Forget(ctx, a, []string{"backup:2"}, Keep{Daily: 2}, true)
	if err != nil || len(plan) != 1 || len(plan[0].Keep) != 2 || len(plan[0].Remove) != 2 || !slices.Contains(plan[0].Keep[0].Reasons, "daily snapshot") {
		t.Fatalf("forget dry run %+v %v", plan, err)
	}
	if _, err := e.Forget(ctx, a, []string{"backup:2"}, Keep{Daily: 2}, false); err != nil {
		t.Fatal(err)
	}
	if left, _ := e.Snapshots(ctx, a, []string{"backup:2"}); len(left) != 2 {
		t.Errorf("forget left %d", len(left))
	}
	if left, _ := e.Snapshots(ctx, a, []string{"backup:1"}); len(left) != 2 {
		t.Errorf("forget touched another backup: %d", len(left))
	}

	pruned, err := e.Prune(ctx, a, PruneOptions{DryRun: true})
	if err != nil || pruned.TotalBytes == 0 {
		t.Errorf("prune dry run %+v %v", pruned, err)
	}
	if _, err := e.Prune(ctx, a, PruneOptions{MaxUnused: "unlimited"}); err != nil {
		t.Error(err)
	}
	if c, err := e.Check(ctx, a, 100); err != nil || c.Damaged() {
		t.Errorf("check %+v %v", c, err)
	}
	if st, err := e.Stats(ctx, a, StatsOptions{Mode: RawData}); err != nil || st.TotalSize == 0 || st.SnapshotCount != 4 {
		t.Errorf("stats %+v %v", st, err)
	}
	if st, err := e.Stats(ctx, a, StatsOptions{Snapshots: []string{second.SnapshotID}}); err != nil || st.TotalSize != 3+9+3+3 {
		t.Errorf("restore size %+v %v", st, err)
	}

	b := newRepo(t, dir, "b", "second secret")
	if _, err := e.InitFrom(ctx, b, a); err != nil {
		t.Fatal(err)
	}
	copied, err := e.Copy(ctx, a, b, CopyOptions{Tags: []string{"backup:1"}}, nil)
	if err != nil || len(copied) != 2 {
		t.Fatalf("copy %+v %v", copied, err)
	}
	if again, err := e.Copy(ctx, a, b, CopyOptions{Tags: []string{"backup:1"}}, nil); err != nil || len(again) != 0 {
		t.Errorf("copy again %+v %v", again, err)
	}
	inB, _ := e.Snapshots(ctx, b, nil)
	if len(inB) != 2 || inB[1].Original != second.SnapshotID {
		t.Errorf("b holds %+v", inB)
	}
	if c, err := e.Check(ctx, b, 5); err != nil || c.Damaged() {
		t.Errorf("check b %+v %v", c, err)
	}
	if err := e.Unlock(ctx, a); err != nil {
		t.Error(err)
	}
}

func TestResticFailures(t *testing.T) {
	e, dir := engine(t)
	ctx := context.Background()
	a := newRepo(t, dir, "a", "right")
	if _, err := e.Open(ctx, a); KindOf(err) != NoRepository {
		t.Errorf("missing: %v", err)
	}
	if _, err := e.Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Init(ctx, a); KindOf(err) != Failed || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("init twice: %v", err)
	}
	wrong := newRepo(t, dir, "wrong", "wrong")
	wrong.Dir = a.Dir
	if _, err := e.Open(ctx, wrong); KindOf(err) != WrongPassword {
		t.Errorf("wrong password: %v", err)
	}
	bad := a
	bad.Extra = "--json"
	if _, err := e.Open(ctx, bad); err == nil {
		t.Error("refused option passed")
	}

	src := filepath.Join(dir, "src")
	writeFiles(t, src, map[string]string{"ok.txt": "ok", "secret.txt": "no"})
	if err := os.Chmod(filepath.Join(src, "secret.txt"), 0); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		sum, err := e.Backup(ctx, a, []string{src, filepath.Join(dir, "gone")}, BackupOptions{}, nil)
		if KindOf(err) != Incomplete || sum.SnapshotID == "" || sum.UnreadableCount != 2 || !strings.HasSuffix(sum.Unreadable[1].Path, "secret.txt") {
			t.Errorf("unreadable %+v %v", sum, err)
		}
	}
}

// slowed is bin held to limit KiB/s, which Settings leaves out for a folder.
func slowed(t *testing.T, bin string, limit int) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "restic")
	if err := os.WriteFile(p, fmt.Appendf(nil, "#!/bin/sh\nexec '%s' --limit-upload=%d \"$@\"\n", bin, limit), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResticCancel(t *testing.T) {
	grace, was := stopGrace, lockWait
	stopGrace, lockWait = 4*time.Second, 2*time.Second
	defer func() { stopGrace, lockWait = grace, was }()
	e, dir := engine(t)
	a := newRepo(t, dir, "a", "pw")
	if _, err := e.Init(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "big")
	big := make([]byte, 4<<20)
	files := map[string]string{}
	for i := range 20 {
		_, _ = rand.Read(big)
		files[string(rune('a'+i))] = string(big)
	}
	writeFiles(t, src, files)

	// cancelAt runs a backup at limit KiB/s and cancels it once it has
	// started reading, returning how long restic took to stop.
	cancelAt := func(limit int) time.Duration {
		set := e.s
		set.Bin = slowed(t, set.Bin, limit)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var stopped time.Time
		_, err := New(set).Backup(ctx, a, []string{src}, BackupOptions{}, func(p Progress) {
			if p.BytesDone > 0 && stopped.IsZero() {
				stopped = time.Now()
				cancel()
			}
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel at %d KiB/s: %v", limit, err)
		}
		return time.Since(stopped)
	}
	locks := func() int {
		l, err := os.ReadDir(filepath.Join(a.Dir, "locks"))
		if err != nil {
			t.Fatal(err)
		}
		return len(l)
	}

	if d := cancelAt(20000); d > stopGrace || locks() != 0 {
		t.Errorf("SIGINT took %v and left %d locks", d, locks())
	}

	// At 64 KiB/s restic is still sending a pack when the grace runs out
	// and is killed, but it removed its lock on SIGINT.
	if d := cancelAt(64); d > stopGrace+time.Second || locks() != 0 {
		t.Errorf("kill took %v and left %d locks", d, locks())
	}

	set := e.s
	set.Bin = slowed(t, set.Bin, 64)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _ = New(set).Backup(ctx, a, []string{src}, BackupOptions{}, nil) }()
	for deadline := time.Now().Add(10 * time.Second); locks() == 0 && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	var re *Error
	if _, err := e.Prune(context.Background(), a, PruneOptions{}); !errors.As(err, &re) || re.Kind != Locked || !strings.HasPrefix(re.Holder, "PID ") {
		t.Errorf("locked: %v", err)
	}
	cancel()

	sum, err := e.Backup(context.Background(), a, []string{src}, BackupOptions{}, nil)
	if err != nil || sum.FilesNew != 20 {
		t.Errorf("after cancel %+v %v", sum, err)
	}
}

// hold has a real restic, as another server's, hold r to itself until the
// function it returns is called.
func hold(t *testing.T, e *Exec, dir string, r Repo) (release func()) {
	t.Helper()
	// The pack it reads back is a pipe nobody writes to.
	var pack string
	_ = filepath.WalkDir(filepath.Join(r.Dir, "data"), func(p string, d os.DirEntry, _ error) error {
		if !d.IsDir() {
			pack = p
		}
		return nil
	})
	was := pack + ".was"
	if err := errors.Join(os.Rename(pack, was), syscall.Mkfifo(pack, 0o600)); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(e.s.Bin, "--repo", r.Dir, "--password-file", r.PasswordFile, "--cache-dir", filepath.Join(dir, "elsewhere"), "check", "--read-data")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = errors.Join(os.Remove(pack), os.Rename(was, pack))
	})
	t.Cleanup(release)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if l, _ := os.ReadDir(filepath.Join(r.Dir, "locks")); len(l) > 0 {
			return release
		}
		if time.Now().After(end) {
			t.Fatal("no lock taken")
		}
	}
}

// Another server's restic holds the repository: reads go on, and what writes
// waits until it is done.
func TestResticHeld(t *testing.T) {
	e, dir := engine(t)
	ctx := context.Background()
	a := newRepo(t, dir, "a", "pw a")
	if _, err := e.Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src")
	writeFiles(t, src, map[string]string{"a.txt": "one"})
	first, err := e.Backup(ctx, a, []string{src}, BackupOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	release := hold(t, e, dir, a)

	start := time.Now()
	if ss, err := e.Snapshots(ctx, a, nil); err != nil || len(ss) != 1 {
		t.Errorf("snapshots %d %v", len(ss), err)
	}
	if ns, err := e.Ls(ctx, a, first.SnapshotID, src); err != nil || len(ns) != 1 {
		t.Errorf("ls %d %v", len(ns), err)
	}
	if ms, err := e.Find(ctx, a, "a.txt", nil); err != nil || len(ms) != 1 {
		t.Errorf("find %d %v", len(ms), err)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("reading took %v", took)
	}
	if _, err := e.Backup(ctx, a, []string{src}, BackupOptions{NoWait: true}, nil); KindOf(err) != Locked {
		t.Errorf("backup that doesn't wait: %v", err)
	}

	told := make(chan bool, 10)
	freed := make(chan error, 1)
	go func() { freed <- e.Free(OnWait(ctx, func(on bool) { told <- on }), a) }()
	if on := <-told; !on {
		t.Error("not told that it waits")
	}
	select {
	case err := <-freed:
		t.Fatalf("free while held: %v", err)
	case <-time.After(time.Second):
	}
	release()
	// restic was killed, so its lock is still there for Unlock to find.
	if err := e.Unlock(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := <-freed; err != nil || <-told {
		t.Errorf("free %v", err)
	}
	if err := e.Free(OnWait(ctx, func(bool) { t.Error("waited") }), a); err != nil {
		t.Error(err)
	}
}

// What another server removes while it is read isn't damage.
func TestResticMoved(t *testing.T) {
	e, dir := engine(t)
	ctx := context.Background()
	a := newRepo(t, dir, "a", "pw a")
	if _, err := e.Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src")
	writeFiles(t, src, map[string]string{"a.txt": strings.Repeat("one", 1000)})
	s, err := e.Backup(ctx, a, []string{src}, BackupOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(a.Dir, "data"), filepath.Join(a.Dir, "gone")); err != nil {
		t.Fatal(err)
	}
	if err := e.Dump(ctx, a, s.SnapshotID, src+"/a.txt", io.Discard, ""); KindOf(err) != Moved {
		t.Errorf("dump %v", err)
	}
	if _, err := e.Ls(ctx, a, strings.Repeat("ab", 32), src); KindOf(err) != Moved {
		t.Errorf("ls %v", err)
	}
}

func TestResticUnreachable(t *testing.T) {
	e, dir := engine(t)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRepo(t, dir, "s3", "pw")
	r.S3 = &S3{Endpoint: strings.TrimPrefix(srv.URL, "https://"), Bucket: "bucket", AccessKey: "k", SecretKey: "s"}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var re *Error
	if _, err := e.Open(ctx, r); !errors.As(err, &re) || re.Kind != Unreachable || re.Reason != Certificate {
		t.Errorf("untrusted: %v", err)
	}
	// Trusted, the server's answer of 404 to everything reads as no bucket.
	r.S3.CACert = ca
	if _, err := e.Open(ctx, r); KindOf(err) != NoRepository {
		t.Errorf("trusted: %v", err)
	}
	r.S3 = &S3{Endpoint: "nowhere.invalid", Bucket: "bucket", AccessKey: "k", SecretKey: "s"}
	if _, err := e.Open(ctx, r); !errors.As(err, &re) || re.Kind != Unreachable || re.Reason != DNS {
		t.Errorf("no such host: %v", err)
	}
}

// damage overwrites part of the repository's largest data pack.
func damage(t *testing.T, repoDir string) {
	t.Helper()
	var big string
	var size int64
	_ = filepath.WalkDir(filepath.Join(repoDir, "data"), func(p string, d os.DirEntry, _ error) error {
		if fi, err := d.Info(); err == nil && !d.IsDir() && fi.Size() > size {
			big, size = p, fi.Size()
		}
		return nil
	})
	if err := os.Chmod(big, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(big, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte("x"), 64), size/2); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

// repair does all the repairs.
func repair(ctx context.Context, e Engine, r Repo, c CheckResult) ([]Repaired, error) {
	if err := errors.Join(e.RepairIndex(ctx, r), e.RepairPacks(ctx, r, c.BrokenPacks)); err != nil {
		return nil, err
	}
	return e.RepairSnapshots(ctx, r, c.BrokenSnapshots, false)
}

func TestResticRepair(t *testing.T) {
	e, dir := engine(t)
	ctx := context.Background()
	a, b := newRepo(t, dir, "a", "pw a"), newRepo(t, dir, "b", "pw b")
	a.PackSize, b.PackSize = 4, 4
	if _, err := e.Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := e.InitFrom(ctx, b, a); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src")
	files := map[string]string{"sub/small.txt": "small"}
	buf := make([]byte, 1<<20)
	for i := range 8 {
		_, _ = rand.Read(buf)
		files[fmt.Sprintf("f%d.bin", i)] = string(buf)
	}
	writeFiles(t, src, files)
	for range 2 {
		if _, err := e.Backup(ctx, a, []string{src}, BackupOptions{Tags: []string{"backup:1"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Copy(ctx, a, b, CopyOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	// The same damage in a second copy of a, which has nowhere to heal from.
	alone := newRepo(t, dir, "alone", "pw a")
	if err := os.CopyFS(alone.Dir, os.DirFS(a.Dir)); err != nil {
		t.Fatal(err)
	}
	damage(t, a.Dir)
	damage(t, alone.Dir)

	check := func(r Repo) CheckResult {
		t.Helper()
		c, err := e.Check(ctx, r, 100)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// From another destination: rewrite, copy the full snapshots back,
	// then drop the rewritten ones.
	c := check(a)
	if !c.Damaged() || len(c.BrokenPacks) != 1 {
		t.Fatalf("check %+v", c)
	}
	found, err := e.FindPacks(ctx, a, c.BrokenPacks)
	in := map[string]int{}
	for _, m := range found {
		in[m.Snapshot]++
		if m.Type != "file" || !strings.HasPrefix(m.Path, src+"/") {
			t.Errorf("found %+v", m)
		}
	}
	if err != nil || len(in) != 2 || len(found) != 2*in[found[0].Snapshot] {
		t.Errorf("found %+v %v", found, err)
	}
	reps, err := repair(ctx, e, a, c)
	if err != nil || len(reps) != 2 || reps[0].New == "" || len(reps[0].Files) == 0 {
		t.Fatalf("repair %+v %v", reps, err)
	}
	inB, _ := e.Snapshots(ctx, b, nil)
	var fromB, rewritten []string
	for _, r := range reps {
		for _, s := range inB {
			if s.SameAs(r.Old) {
				fromB = append(fromB, s.ID)
				rewritten = append(rewritten, r.New)
			}
		}
	}
	copied, err := e.Copy(ctx, b, a, CopyOptions{Snapshots: fromB}, nil)
	if err != nil || len(copied) != 2 {
		t.Fatalf("copy back %+v %v", copied, err)
	}
	if err := e.ForgetSnapshots(ctx, a, rewritten); err != nil {
		t.Fatal(err)
	}
	if c := check(a); c.Damaged() {
		t.Errorf("after healing: %+v", c)
	}
	left, _ := e.Snapshots(ctx, a, nil)
	lost := reps[0].Files[0]
	var out bytes.Buffer
	if err := e.Dump(ctx, a, left[0].ID, lost, &out, ""); err != nil || out.String() != files[filepath.Base(lost)] || len(left) != 2 {
		t.Errorf("healed %s: %d bytes, %v, %d snapshots", lost, out.Len(), err, len(left))
	}

	// Alone: the damaged files lose what was in the broken pack.
	reps, err = repair(ctx, e, alone, check(alone))
	if err != nil || len(reps) != 2 {
		t.Fatalf("repair alone %+v %v", reps, err)
	}
	if _, err := e.Prune(ctx, alone, PruneOptions{}); err != nil {
		t.Fatal(err)
	}
	if c := check(alone); c.Damaged() {
		t.Errorf("after dropping: %+v", c)
	}
	out.Reset()
	if err := e.Dump(ctx, alone, reps[0].New, reps[0].Files[0], &out, ""); err != nil || out.Len() >= len(buf) {
		t.Errorf("dropped %s: %d bytes, %v", reps[0].Files[0], out.Len(), err)
	}
}

func TestResticKeepWithin(t *testing.T) {
	e, dir := engine(t)
	ctx := context.Background()
	a := newRepo(t, dir, "a", "pw")
	if _, err := e.Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src")
	writeFiles(t, src, map[string]string{"f": "x"})
	at := func(s string) time.Time {
		tm, err := time.Parse(time.DateTime, s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	snap := func(tag string, times ...time.Time) {
		for _, tm := range times {
			if _, err := e.Backup(ctx, a, []string{src}, BackupOptions{Tags: []string{tag}, Time: tm}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}

	// The newest is a week before now: windows count from it, not from now.
	newest := at("2026-11-20 03:00:00")
	var history []time.Time
	for i := range 8 {
		history = append(history, newest.AddDate(0, 0, -i))
	}
	for i := 2; i < 8; i++ {
		history = append(history, newest.AddDate(0, 0, -7*i))
	}
	for i := 2; i < 15; i++ {
		history = append(history, newest.AddDate(0, -i, 0))
	}
	snap("k", history...)
	summer := at("2026-08-20 03:00:00")
	for tag, edge := range map[string]time.Time{
		"d7": at("2026-08-13 03:00:00"), "d7+": at("2026-08-13 03:00:01"),
		"d28": at("2026-07-23 03:00:00"), "d28+": at("2026-07-23 03:00:01"),
		"m12": at("2025-08-20 03:00:00"), "m12+": at("2025-08-20 03:00:01"),
	} {
		snap(tag, summer, edge)
	}
	// One month before 31 March is 3 March: Go's AddDate turns 31 February
	// into 3 March.
	snap("mar", at("2026-03-31 12:00:00"), at("2026-03-03 12:00:01"), at("2026-03-03 12:00:00"), at("2026-02-28 12:00:00"))
	snap("one", at("2023-01-01 00:00:00"))
	snap("future", at("2026-01-01 00:00:00"), at("2027-06-01 00:00:00"), at("2025-01-01 00:00:00"))

	// kept runs restic's dry run and Policy on the same
	// snapshots, and returns the times restic kept.
	kept := func(tag string, k Keep) []time.Time {
		t.Helper()
		groups, err := e.Forget(ctx, a, []string{tag}, k, true)
		if err != nil || len(groups) != 1 {
			t.Fatalf("%s %+v: %+v %v", tag, k, groups, err)
		}
		snaps, _ := e.Snapshots(ctx, a, []string{tag})
		own, err := Policy(snaps, k, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var times []time.Time
		for i, kp := range groups[0].Keep {
			times = append(times, kp.Time)
			if i >= len(own.Keep) || own.Keep[i].ID != kp.ID || !slices.Equal(own.Keep[i].Reasons, kp.Reasons) {
				t.Errorf("%s %+v: Policy keeps %+v, restic %+v", tag, k, own.Keep, groups[0].Keep)
				break
			}
		}
		if len(own.Keep) != len(groups[0].Keep) {
			t.Errorf("%s %+v: Policy keeps %d, restic %d", tag, k, len(own.Keep), len(groups[0].Keep))
		}
		return times
	}
	keeps := func(tag string, k Keep, want ...time.Time) {
		t.Helper()
		got := kept(tag, k)
		slices.SortFunc(got, time.Time.Compare)
		slices.SortFunc(want, time.Time.Compare)
		if !slices.EqualFunc(got, want, time.Time.Equal) {
			t.Errorf("%s %+v keeps %v, want %v", tag, k, got, want)
		}
	}

	keeps("k", Keep{Within: "7d"}, history[:7]...)
	keeps("d7", Keep{Within: "7d"}, summer)
	keeps("d7+", Keep{Within: "7d"}, summer, at("2026-08-13 03:00:01"))
	keeps("d28", Keep{WithinWeekly: "28d"}, summer)
	keeps("d28+", Keep{WithinWeekly: "28d"}, summer, at("2026-07-23 03:00:01"))
	keeps("m12", Keep{WithinMonthly: "12m"}, summer)
	keeps("m12+", Keep{WithinMonthly: "12m"}, summer, at("2025-08-20 03:00:01"))
	keeps("mar", Keep{Within: "1m"}, at("2026-03-31 12:00:00"), at("2026-03-03 12:00:01"))
	keeps("one", Keep{Within: "7d"}, at("2023-01-01 00:00:00"))
	keeps("future", Keep{Within: "7d"}, at("2026-01-01 00:00:00"), at("2027-06-01 00:00:00"))

	// Several rules keep the union of what each keeps.
	all := Keep{Within: "7d", WithinWeekly: "28d", WithinMonthly: "12m", WithinYearly: "5y"}
	var union []time.Time
	for _, k := range []Keep{{Within: all.Within}, {WithinWeekly: all.WithinWeekly}, {WithinMonthly: all.WithinMonthly}, {WithinYearly: all.WithinYearly}} {
		for _, tm := range kept("k", k) {
			if !slices.ContainsFunc(union, tm.Equal) {
				union = append(union, tm)
			}
		}
	}
	keeps("k", all, union...)
	keeps("k", Keep{Last: 1}, newest)
	kept("k", Keep{Daily: 3, Weekly: 2, Monthly: 4})

	if _, err := e.Forget(ctx, a, []string{"k"}, all, false); err != nil {
		t.Fatal(err)
	}
	if left, _ := e.Snapshots(ctx, a, []string{"k"}); len(left) != len(union) {
		t.Errorf("%d left, want %d", len(left), len(union))
	}
	if _, err := e.Forget(ctx, a, []string{"k"}, Keep{Within: "0d"}, true); err == nil {
		t.Error("zero duration accepted")
	}
}

// Policy decides what is removed for good, so it is held against restic's own
// dry run on made-up histories and rules.
func TestResticPolicy(t *testing.T) {
	e, dir := engine(t)
	ctx := context.Background()
	a := newRepo(t, dir, "a", "pw")
	if _, err := e.Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src")
	writeFiles(t, src, map[string]string{"f": "x"})
	seed := time.Now().UnixNano()
	rnd := mathrand.New(mathrand.NewPCG(uint64(seed), 0))
	const sets, each, rules = 3, 12, 15
	tag := func(i int) string { return "s" + strconv.Itoa(i) }
	for i := range sets {
		at := time.Now().Add(-time.Duration(rnd.IntN(400*24)) * time.Hour)
		for range each {
			zone := time.FixedZone("", (rnd.IntN(27)-12)*3600)
			if _, err := e.Backup(ctx, a, []string{src}, BackupOptions{Tags: []string{tag(i)}, Time: at.In(zone).Truncate(time.Second)}, nil); err != nil {
				t.Fatal(err)
			}
			// Never the same moment: restic then keeps either.
			at = at.Add(-time.Minute - time.Duration(rnd.IntN([]int{1, 12, 48, 24 * 14, 24 * 120}[rnd.IntN(5)]))*time.Hour)
		}
	}
	within := func(units ...string) string {
		if rnd.IntN(2) == 0 {
			return ""
		}
		return strconv.Itoa(1+rnd.IntN(12)) + units[rnd.IntN(len(units))]
	}
	for i := range sets {
		snaps, err := e.Snapshots(ctx, a, []string{tag(i)})
		if err != nil || len(snaps) != each {
			t.Fatalf("%d snapshots, %v", len(snaps), err)
		}
		for range rules {
			k := Keep{Last: rnd.IntN(4), Within: within("d", "h", "m"), WithinWeekly: within("d", "m"), WithinMonthly: within("m", "y"), WithinYearly: within("y")}
			if k == (Keep{}) {
				continue
			}
			groups, err := e.Forget(ctx, a, []string{tag(i)}, k, true)
			if err != nil || len(groups) != 1 {
				t.Fatalf("seed %d, %+v: %+v %v", seed, k, groups, err)
			}
			own, err := Policy(snaps, k, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			ids := func(ss []Snapshot) []string {
				var out []string
				for _, s := range ss {
					out = append(out, s.ID)
				}
				slices.Sort(out)
				return out
			}
			if got, want := ids(own.Remove), ids(groups[0].Remove); !slices.Equal(got, want) {
				t.Errorf("seed %d, %+v: Policy removes %v, restic %v", seed, k, got, want)
			}
		}
	}
}

// A backup keeps the time it was given, whatever the time zones of this program
// and of the server are.
func TestResticZone(t *testing.T) {
	e, dir := engine(t)
	r := newRepo(t, dir, "repo", "pw")
	ctx := context.Background()
	if _, err := e.Init(ctx, r); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src")
	writeFiles(t, src, map[string]string{"a": "a"})
	t.Setenv("TZ", "America/Los_Angeles")
	at := time.Date(2026, 7, 1, 3, 0, 0, 0, time.FixedZone("", 3600))
	if _, err := e.Backup(ctx, r, []string{src}, BackupOptions{Time: at}, nil); err != nil {
		t.Fatal(err)
	}
	if ss, err := e.Snapshots(ctx, r, nil); err != nil || !ss[0].Time.Equal(at) {
		t.Errorf("%v: %v off, %v", ss[0].Time, ss[0].Time.Sub(at), err)
	}
}
