package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
)

// realWorld is w with the restic named by RESTIC_BIN in place of the Fake.
func realWorld(t *testing.T) (*world, *restic.Exec) {
	t.Helper()
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	w := newWorld(t)
	for _, d := range []string{"cache", "tmp"} {
		if err := os.MkdirAll(filepath.Join(w.dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	base := restic.Settings{Bin: bin, CacheDir: filepath.Join(w.dir, "cache"), TempDir: filepath.Join(w.dir, "tmp")}
	exec := restic.New(base)
	o := w.destOptions()
	o.Restic, o.Runner = exec, w.r
	ds, err := dest.New(o)
	if err != nil {
		t.Fatal(err)
	}
	w.ds, w.r.Dest, w.r.Restic, w.r.Tuner, w.r.Base = ds, ds, exec, exec, base
	w.clock.set(time.Now().Add(-48 * time.Hour).Truncate(time.Second))
	return w, exec
}

// TestRestic runs the restic named by RESTIC_BIN under the runner: two
// backups of a folder to a disk, a copy to a second disk, a tidy-up and a
// check.
func TestRestic(t *testing.T) {
	w, _ := realWorld(t)
	ds := w.ds

	src := filepath.Join(w.tmp, "letters")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(src, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("dear.txt", "dear owner")
	a := w.disk("Disk A", "a")
	id := w.backup("Letters", a, w.folders(src))
	w.start()

	first, err := w.r.RunBackups([]string{id}, true)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	write("reply.txt", "dear server")
	w.clock.add(time.Hour)
	second, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	for i, x := range []Run{first[0], second[0]} {
		d := w.details(x.ID)
		if d.State != Done || d.FilesNew != 1 || d.First != (i == 0) {
			t.Errorf("run %d: %s %q new %d first %v %+v", i, d.State, d.Detail, d.FilesNew, d.First, d.Log)
		}
	}
	da, _ := ds.Get(a)
	if da.Held != 2 || da.Stored == nil || *da.Stored == 0 || da.LastBackup == nil {
		t.Errorf("A %+v", da.Figures)
	}

	b := w.disk("Disk B", "b")
	cp := w.copy(a, b, jobs.ModeManual)
	w.r.refreshAll(context.Background())
	if st := w.r.CopyState(cp); st.Waiting != 2 || st.State != "not_copied" {
		t.Errorf("before copying %+v", st)
	}
	run, err := w.r.RunCopy(cp)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	if d := w.details(run.ID); d.State != Done || d.Copied != 2 {
		t.Errorf("copy %s %q copied %d %+v", d.State, d.Detail, d.Copied, d.Log)
	}
	if st := w.r.CopyState(cp); st.State != "up_to_date" || st.Waiting != 0 || !st.UpTo.Equal(w.clock.Now()) {
		t.Errorf("after copying %+v", st)
	}
	if db, _ := ds.Get(b); db.Held != 2 {
		t.Errorf("B %+v", db.Figures)
	}

	tidied, _ := w.r.Tidy()
	for _, x := range tidied {
		w.r.settle()
		if d := w.details(x.ID); d.State != Done {
			t.Errorf("tidy %s %q %+v", d.State, d.Detail, d.Log)
		}
	}
	check, err := w.r.Check(a)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	if d := w.details(check.ID); d.State != Done || d.Percent != 5 {
		t.Errorf("check %s %q %+v", d.State, d.Detail, d.Log)
	}
	if da, _ := ds.Get(a); da.LastCheck == nil || da.LastCheck.Outcome != "ok" || da.Held != 2 {
		t.Errorf("A after %+v", da.Figures)
	}
}

// A name left out doesn't leave out the folder chosen, whatever it is in.
func TestResticExclude(t *testing.T) {
	w, _ := realWorld(t)
	src := filepath.Join(w.tmp, "pool", "cache", "Downloads")
	for _, f := range []string{"keep.txt", "cache/a", "sub/cache/b", "incomplete/c", "x.tmp"} {
		p := filepath.Join(src, f)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(f), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	in := w.folders(src)
	in.Exclude = &[]string{"cache", "Downloads/incomplete", "*.tmp"}
	id := w.backup("Downloads", w.disk("Disk A", "a"), in)
	w.start()
	runs, err := w.r.RunBackups([]string{id}, true)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	if d := w.details(runs[0].ID); d.State != Done || d.FilesNew != 1 {
		t.Errorf("%s %q new %d %+v", d.State, d.Detail, d.FilesNew, d.Log)
	}
}

// TestResticRepair damages by hand the data at a disk destination, checks
// it, repairs it from a second disk that has a copy, and checks it again.
func TestResticRepair(t *testing.T) {
	w, exec := realWorld(t)
	ctx := context.Background()
	s := w.ss.Get()
	s.CheckPercent = 100
	if err := w.ss.Put(s); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(w.tmp, "films")
	files := map[string][]byte{}
	for i := range 4 {
		b := make([]byte, 1<<20)
		_, _ = rand.Read(b)
		name := filepath.Join(src, fmt.Sprintf("f%d.bin", i))
		files[name] = b
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, b := w.disk("Disk A", "a"), w.disk("Disk B", "b")
	id := w.backup("Films", a, w.folders(src))
	cp := w.copy(a, b, jobs.ModeAfter)
	w.start()
	_, _ = w.r.RunBackups([]string{id}, true)
	w.r.settle()
	if st := w.r.CopyState(cp); st.State != "up_to_date" {
		t.Fatalf("copy %+v", st)
	}

	repoA := w.repo(a)
	var pack string
	var size int64
	_ = filepath.WalkDir(filepath.Join(repoA.Dir, "data"), func(p string, d os.DirEntry, _ error) error {
		if fi, err := d.Info(); err == nil && !d.IsDir() && fi.Size() > size {
			pack, size = p, fi.Size()
		}
		return nil
	})
	if err := os.Chmod(pack, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(pack, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte("x"), 64), size/2); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	check, _ := w.r.Check(a)
	w.r.settle()
	c := w.details(check.ID)
	if c.State != Failed || c.Damaged != 1 || len(c.DamagedFiles) == 0 || c.RepairFrom != b {
		t.Fatalf("check %s %q damaged %d files %+v from %q %+v", c.State, c.Detail, c.Damaged, c.DamagedFiles, c.RepairFrom, c.Log)
	}
	run, err := w.r.Repair(a, c.RepairFrom, false)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	d := w.details(run.ID)
	if d.State != Done || d.Copied != 1 || d.Percent != 100 || len(d.DamagedFiles) != 0 {
		t.Fatalf("repair %s %q copied %d %+v", d.State, d.Detail, d.Copied, d.Log)
	}
	if da, _ := w.ds.Get(a); da.LastCheck == nil || da.LastCheck.Outcome != "ok" || da.Held != 1 {
		t.Errorf("A %+v", da.Figures)
	}
	snaps, err := exec.Snapshots(ctx, repoA, nil)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("%+v %v", snaps, err)
	}
	for name, want := range files {
		var out bytes.Buffer
		if err := exec.Dump(ctx, repoA, snaps[0].ID, name, &out, ""); err != nil || !bytes.Equal(out.Bytes(), want) {
			t.Errorf("%s: %d bytes, %v", name, out.Len(), err)
		}
	}
}

// Every index file is lost: nothing is, once the index is written again.
func TestResticRepairLostIndex(t *testing.T) {
	w, exec := realWorld(t)
	ctx := context.Background()
	src := filepath.Join(w.tmp, "letters")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	a := w.disk("Disk A", "a")
	id := w.backup("Letters", a, w.folders(src))
	w.start()
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("%d.txt", i)), []byte("dear owner"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.clock.add(time.Hour)
		_, _ = w.r.RunBackups([]string{id}, true)
		w.r.settle()
	}
	repo := w.repo(a)
	before, _ := exec.Snapshots(ctx, repo, nil)
	files, _ := filepath.Glob(filepath.Join(repo.Dir, "index", "*"))
	for _, f := range files {
		if err := errors.Join(os.Chmod(f, 0o600), os.Remove(f)); err != nil {
			t.Fatal(err)
		}
	}
	check, _ := w.r.Check(a)
	w.r.settle()
	if d := w.details(check.ID); d.State != Failed {
		t.Fatalf("check %s %q", d.State, d.Detail)
	}
	run, err := w.r.Repair(a, "", false)
	if err != nil {
		t.Fatal(err)
	}
	w.r.settle()
	if d := w.details(run.ID); d.State != Done {
		t.Errorf("%s %q %+v", d.State, d.Detail, d.Log)
	}
	after, err := exec.Snapshots(ctx, repo, nil)
	if err != nil || len(before) != 3 || len(after) != 3 {
		t.Fatalf("%d of %d backups left, %v", len(after), len(before), err)
	}
	var out bytes.Buffer
	if err := exec.Dump(ctx, repo, after[2].ID, filepath.Join(src, "2.txt"), &out, ""); err != nil || out.String() != "dear owner" {
		t.Errorf("%q %v", out.String(), err)
	}
}
