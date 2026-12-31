package restore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
)

// TestRestic runs the restic named by RESTIC_BIN: a folder backed up
// twice, its dates, browsed, searched, downloaded, and put back into
// another folder and where it was.
func TestRestic(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	tmp := t.TempDir()
	for _, d := range []string{"cache", "tmp"} {
		if err := os.MkdirAll(filepath.Join(tmp, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e := restic.New(restic.Settings{Bin: bin, CacheDir: filepath.Join(tmp, "cache"), TempDir: filepath.Join(tmp, "tmp")})
	repo := restic.Repo{Dir: filepath.Join(tmp, "repo"), PasswordFile: filepath.Join(tmp, "key")}
	ctx := context.Background()
	w := &world{t: t, tmp: tmp, docs: filepath.Join(tmp, "Documents")}
	w.write(repo.PasswordFile, "correct horse")
	if _, err := e.Init(ctx, repo); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(w.docs, "letter.txt"), "dear owner")
	w.write(filepath.Join(w.docs, "Taxes", "notes.txt"), "keep these")
	tags := []string{jobs.BackupTag("docs"), w.docsTag()}
	backup := func(at time.Time) string {
		s, err := e.Backup(ctx, repo, []string{w.docs}, restic.BackupOptions{Tags: tags, Host: server, Time: at}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s.SnapshotID
	}
	backup(noon.Add(-day))
	w.write(filepath.Join(w.docs, "Taxes", "2025.pdf"), "receipts")
	last := backup(noon)

	ds := &dests{list: []dest.Destination{{ID: "local", Name: "USB disk", Kind: dest.Disk, State: dest.Ready}}, repos: map[string]restic.Repo{"local": repo}, reached: map[string]error{}}
	r := New(Options{
		Restic: e,
		Dest:   ds,
		Jobs: &jobsFake{backups: []jobs.Backup{{ID: "docs", Name: "Documents", Folders: []string{w.docs}, DestinationID: "local",
			Keep: jobs.Keep{Preset: jobs.Recommended, Days: 7, Weeks: 4, Months: 12}}}},
		Server:  server,
		Runs:    &runs{e: e, d: ds, unlisted: map[string]bool{}},
		Folders: &foldersFake{tmp: tmp},
		Apps:    &appsFake{docker: apps.On},
		Repo:    repotest.New(t, filepath.Join(tmp, "state")),
		Now:     func() time.Time { return noon },
	})

	dates, err := r.Dates(ctx, "local", "docs", w.docsTag(), "")
	if err != nil || len(dates) != 2 || dates[0].ID != last || dates[0].Kept != KeptLatest || dates[1].Kept != KeptFirst {
		t.Fatalf("dates %+v %v", dates, err)
	}

	w.write(filepath.Join(w.docs, "letter.txt"), "changed since")
	f, err := r.Browse(ctx, "local", last, filepath.Join(w.docs, "Taxes"))
	var got []string
	for _, x := range f.Entries {
		got = append(got, x.Name+" "+x.Now+map[bool]string{true: " changed"}[x.Changed])
	}
	if want := []string{"2025.pdf same changed", "notes.txt same"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("browse %q %v", got, err)
	}
	if f, _ := r.Browse(ctx, "local", last, ""); len(f.Entries) != 2 || f.Entries[0].Name != "Taxes" || f.Entries[1].Now != NowThere {
		t.Errorf("browse the top %+v", f)
	}

	work, _ := r.Search("NOTES")
	res, err := work(ctx, func(int, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if hits, _ := res.(map[string]any)["hits"].([]Hit); len(hits) != 1 || hits[0].Dates != 2 || hits[0].Snapshot != last {
		t.Errorf("search %+v %v", res, err)
	}

	d, err := r.Download(ctx, "local", last, []string{filepath.Join(w.docs, "Taxes"), filepath.Join(w.docs, "letter.txt")})
	var b bytes.Buffer
	if err == nil {
		err = d.Write(&b)
	}
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	if want := []string{"Taxes/2025.pdf", "Taxes/notes.txt", "letter.txt"}; !reflect.DeepEqual(names, want) {
		t.Errorf("zip %q", names)
	}

	put := func(in FilesInput) *recorder {
		in.DestinationID, in.Snapshot = "local", last
		sp, work, err := r.files(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		h := record(sp)
		if err := work(ctx, h); err != nil {
			t.Fatal(err, h.log)
		}
		return h
	}
	old := filepath.Join(tmp, "Old")
	w.write(filepath.Join(old, ".keep"), "")
	put(FilesInput{Paths: []string{filepath.Join(w.docs, "Taxes")}, Folder: old, Existing: KeepBoth})
	if got := w.read(filepath.Join(old, "Taxes", "2025.pdf")); got != "receipts" {
		t.Errorf("into a folder: %q", got)
	}

	h := put(FilesInput{Paths: []string{filepath.Join(w.docs, "letter.txt"), filepath.Join(w.docs, "Taxes")}, Existing: KeepBoth})
	if w.read(filepath.Join(w.docs, "letter.txt")) != "dear owner" || w.read(filepath.Join(w.docs, "letter (before restore).txt")) != "changed since" ||
		h.run.Restore.Renamed != 1 || h.run.Restore.Size != 28 {
		t.Errorf("where it was: %+v %q", h.run.Restore, h.log)
	}
	if _, err := os.Stat(filepath.Join(w.docs, "Taxes", "notes (before restore).txt")); err == nil {
		t.Error("a file the same was renamed")
	}

	w.write(filepath.Join(w.docs, "letter.txt"), "changed again")
	if err := os.Remove(filepath.Join(w.docs, "Taxes", "2025.pdf")); err != nil {
		t.Fatal(err)
	}
	put(FilesInput{Paths: []string{filepath.Join(w.docs, "letter.txt"), filepath.Join(w.docs, "Taxes")}, Existing: Skip})
	if w.read(filepath.Join(w.docs, "letter.txt")) != "changed again" || w.read(filepath.Join(w.docs, "Taxes", "2025.pdf")) != "receipts" {
		t.Error("skip")
	}
	put(FilesInput{Paths: []string{filepath.Join(w.docs, "letter.txt")}, Existing: Replace})
	if w.read(filepath.Join(w.docs, "letter.txt")) != "dear owner" {
		t.Error("replace")
	}

	// What there is now isn't what it was: a file where a folder was, a
	// folder where a file was, and a file with two names, unchanged.
	twin := filepath.Join(w.docs, "twin.txt")
	if err := os.Link(filepath.Join(w.docs, "letter.txt"), twin); err != nil {
		t.Fatal(err)
	}
	last = backup(noon.Add(time.Hour))
	taxes := filepath.Join(w.docs, "Taxes")
	if err := errors.Join(os.RemoveAll(taxes), os.Remove(twin), os.Link(filepath.Join(w.docs, "letter.txt"), twin)); err != nil {
		t.Fatal(err)
	}
	w.write(taxes, "a file now")
	in := FilesInput{DestinationID: "local", Snapshot: last, Paths: []string{taxes}, Existing: Skip}
	sp, work2, err := r.files(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := work2(ctx, record(sp)); !ended(err, runner.Failed) || !strings.Contains(err.Error(), "was a folder on that date") || w.read(taxes) != "a file now" {
		t.Errorf("skip replaced a file with a folder: %v, %q", err, w.read(taxes))
	}
	h = put(FilesInput{Paths: []string{w.docs}, Existing: KeepBoth})
	if w.read(filepath.Join(w.docs, "Taxes (before restore)")) != "a file now" || w.read(filepath.Join(taxes, "notes.txt")) != "keep these" || h.run.Restore.Renamed != 1 {
		t.Errorf("a file where a folder was: %+v %q", h.run.Restore, h.log)
	}
	letter := filepath.Join(w.docs, "letter.txt")
	if err := errors.Join(os.RemoveAll(taxes), os.Symlink(letter, taxes)); err != nil {
		t.Fatal(err)
	}
	h = put(FilesInput{Paths: []string{taxes}, Existing: KeepBoth})
	if w.read(filepath.Join(taxes, "notes.txt")) != "keep these" || w.read(filepath.Join(w.docs, "Taxes (before restore) 2")) != "dear owner" {
		t.Errorf("a link where a folder was: %+v %q", h.run.Restore, h.log)
	}
	if err := os.Remove(letter); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(letter, "inside"), "mine")
	put(FilesInput{Paths: []string{letter}, Existing: KeepBoth})
	if w.read(letter) != "dear owner" || w.read(filepath.Join(w.docs, "letter (before restore) 2.txt", "inside")) != "mine" {
		t.Error("a folder where a file was")
	}
}

// The whole of an exclusive share goes back into the folder its link leads to,
// and the link stays.
func TestResticExclusiveShare(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	w := newWorld(t)
	tmp, err := filepath.EvalSymlinks(w.tmp)
	if err != nil {
		t.Fatal(err)
	}
	e := restic.New(restic.Settings{Bin: bin, CacheDir: filepath.Join(tmp, "cache"), TempDir: tmp})
	repo := restic.Repo{Dir: filepath.Join(tmp, "repo"), PasswordFile: filepath.Join(tmp, "key")}
	share, pool := filepath.Join(tmp, "user", "media"), filepath.Join(tmp, "pool", "media")
	w.write(repo.PasswordFile, "correct horse")
	w.write(filepath.Join(share, "films", "a.mkv"), "a film")
	ctx := context.Background()
	if _, err := e.Init(ctx, repo); err != nil {
		t.Fatal(err)
	}
	s, err := e.Backup(ctx, repo, []string{share}, restic.BackupOptions{Tags: []string{jobs.BackupTag("m"), "folder:x"}, Host: server, Time: noon}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.RemoveAll(share), os.MkdirAll(pool, 0o755), os.Symlink("../pool/media", share)); err != nil {
		t.Fatal(err)
	}
	w.ds.repos = map[string]restic.Repo{"local": repo}
	w.fs.tmp, w.fs.behind = tmp, map[string]string{share: pool}
	w.rs.e, w.r.o.Restic = e, e
	put := func(paths ...string) {
		t.Helper()
		sp, work, err := w.r.files(ctx, FilesInput{DestinationID: "local", Snapshot: s.SnapshotID, Existing: KeepBoth, Paths: paths})
		if err != nil {
			t.Fatal(err)
		}
		h := record(sp)
		if err := work(ctx, h); err != nil {
			t.Fatal(err, h.log)
		}
		if to, _ := os.Readlink(share); to != "../pool/media" {
			t.Errorf("the link is now %q", to)
		}
		if got := w.read(filepath.Join(pool, "films", "a.mkv")); got != "a film" {
			t.Errorf("put back %q", got)
		}
	}
	put(share)
	w.write(filepath.Join(pool, "films", "a.mkv"), "another cut")
	put(share)
	if got := w.read(filepath.Join(pool, "films", "a (before restore).mkv")); got != "another cut" {
		t.Errorf("kept %q", got)
	}
	if err := os.RemoveAll(filepath.Join(pool, "films")); err != nil {
		t.Fatal(err)
	}
	put(filepath.Join(share, "films"))
}

// restic is stopped while it writes. Restoring again puts right every file it
// left with parts missing, whatever is to happen to what is there.
func TestResticAfterStop(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	tmp := t.TempDir()
	for _, d := range []string{"cache", "tmp"} {
		if err := os.MkdirAll(filepath.Join(tmp, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e := restic.New(restic.Settings{Bin: bin, CacheDir: filepath.Join(tmp, "cache"), TempDir: filepath.Join(tmp, "tmp")})
	repo := restic.Repo{Dir: filepath.Join(tmp, "repo"), PasswordFile: filepath.Join(tmp, "key")}
	ctx := context.Background()
	w := &world{t: t, tmp: tmp, docs: filepath.Join(tmp, "Documents")}
	w.write(repo.PasswordFile, "correct horse")
	if _, err := e.Init(ctx, repo); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for i := range 30 {
		b := make([]byte, 24<<20)
		_, _ = rand.Read(b)
		p := filepath.Join(w.docs, fmt.Sprintf("%02d.bin", i))
		want[p] = string(b)
		w.write(p, want[p])
	}
	s, err := e.Backup(ctx, repo, []string{w.docs}, restic.BackupOptions{Tags: []string{jobs.BackupTag("docs"), w.docsTag()}, Host: server, Time: noon}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ds := &dests{list: []dest.Destination{{ID: "local", Name: "USB disk", Kind: dest.Disk, State: dest.Ready}}, repos: map[string]restic.Repo{"local": repo}, reached: map[string]error{}}
	wrong := func() (n int) {
		for p, text := range want {
			if b, err := os.ReadFile(p); err == nil && string(b) != text {
				n++
			}
		}
		return n
	}
	for _, existing := range []string{Skip, KeepBoth, Replace} {
		r := New(Options{Restic: e, Dest: ds, Jobs: &jobsFake{}, Server: server, Runs: &runs{e: e, d: ds}, Folders: &foldersFake{tmp: tmp},
			Apps: &appsFake{docker: apps.On}, Repo: repotest.New(t, filepath.Join(tmp, "state-"+existing))})
		if err := errors.Join(os.RemoveAll(w.docs), os.MkdirAll(w.docs, 0o755)); err != nil {
			t.Fatal(err)
		}
		in := FilesInput{DestinationID: "local", Snapshot: s.SnapshotID, Existing: existing, Paths: []string{w.docs}}
		_, work, err := r.files(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		cut, stop := context.WithCancel(ctx)
		go func() {
			for cut.Err() == nil {
				if es, _ := os.ReadDir(w.docs); len(es) > 5 {
					time.Sleep(30 * time.Millisecond)
					stop()
				}
				time.Sleep(time.Millisecond)
			}
		}()
		if err := work(cut, &recorder{run: runner.Run{ID: "r1", Restore: &runner.RestoreInfo{}}}); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: it wasn't stopped in time: %v", existing, err)
		}
		if wrong() == 0 {
			t.Logf("%s: no file was left half written", existing)
		}
		_, work, err = r.files(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if err := work(ctx, &recorder{run: runner.Run{ID: "r2", Restore: &runner.RestoreInfo{}}}); err != nil {
			t.Errorf("%s: %v", existing, err)
		}
		es, _ := os.ReadDir(w.docs)
		if n := wrong(); n > 0 || len(es) != len(want) {
			t.Errorf("%s: %d files wrong, %d there of %d", existing, n, len(es), len(want))
		}
	}
}

// A date that restic itself adds behind this program's back shows within
// minutes.
func TestResticListsAgain(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	tmp := t.TempDir()
	for _, d := range []string{"cache", "tmp"} {
		if err := os.MkdirAll(filepath.Join(tmp, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e := restic.New(restic.Settings{Bin: bin, CacheDir: filepath.Join(tmp, "cache"), TempDir: filepath.Join(tmp, "tmp")})
	repo := restic.Repo{Dir: filepath.Join(tmp, "repo"), PasswordFile: filepath.Join(tmp, "key")}
	ctx := context.Background()
	w := &world{t: t, tmp: tmp, docs: filepath.Join(tmp, "Documents")}
	w.write(repo.PasswordFile, "correct horse")
	w.write(filepath.Join(w.docs, "letter.txt"), "dear owner")
	if _, err := e.Init(ctx, repo); err != nil {
		t.Fatal(err)
	}
	ds := &dests{list: []dest.Destination{{ID: "local", Name: "USB disk", Kind: dest.Disk, State: dest.Ready}}, repos: map[string]restic.Repo{"local": repo}, reached: map[string]error{}}
	at := noon
	now := func() time.Time { return at }
	r := New(Options{Restic: e, Dest: ds, Jobs: &jobsFake{}, Server: server, Runs: &runs{e: e, d: ds, now: now, known: map[string][]restic.Snapshot{}},
		Folders: &foldersFake{tmp: tmp}, Apps: &appsFake{docker: apps.On}, Repo: repotest.New(t, filepath.Join(tmp, "state")), Now: now})
	for want := 1; want <= 2; want++ {
		out, err := exec.Command(bin, "-r", repo.Dir, "--password-file", repo.PasswordFile, "--no-cache", "backup", w.docs,
			"--host", server, "--tag", jobs.BackupTag("docs")+","+w.docsTag()).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		at = at.Add(2 * time.Minute)
		if dates, err := r.Dates(ctx, "local", "docs", w.docsTag(), ""); err != nil || len(dates) != want {
			t.Errorf("%d dates of %d, %v", len(dates), want, err)
		}
	}
}
