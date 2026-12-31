package restore

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/problem"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
)

const day = 24 * time.Hour

func status(err error) int {
	if err == nil {
		return 0
	}
	return refuse.Problem(err).Status
}

func TestSources(t *testing.T) {
	w := newWorld(t)
	w.backup("local", "docs", w.docsTag(), noon.Add(-day), w.docs)
	w.backup("local", "apps", jobs.SettingsTag, noon.Add(-day), "/boot")
	w.backup("local", "apps", "app:container:notes", noon.Add(-day), w.notes, notesDef)
	w.backup("cloud", "docs", w.docsTag(), noon.Add(-day), w.docs)
	w.backupBy("attic-p5rn", "cloud", "old-server", w.docsTag(), noon.Add(-30*day), w.docs)
	w.ds.list = append(w.ds.list, dest.Destination{ID: "spare", Name: "Spare", Kind: dest.Disk, State: dest.Away, Problem: dest.NotMounted})
	w.rs.unlisted["spare"] = true
	w.rs.stored["docs|spare"] = true

	srcs, err := w.r.Sources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, s := range srcs {
		kinds = append(kinds, s.Kind+" "+s.Label)
	}
	if want := []string{"settings This server's settings", "app Notes", "folder Documents"}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("%q", kinds)
	}
	docs := srcs[2]
	if docs.Name != w.docs || docs.FolderKind != "folder" || docs.Source != w.docsTag() || docs.Size == nil || *docs.Size != 28 {
		t.Errorf("%+v", docs)
	}
	var holders []string
	for _, h := range docs.Holders {
		holders = append(holders, h.DestinationID+" "+h.BackupName+map[bool]string{true: " away"}[h.Away])
	}
	// The disk first; a backup this server doesn't have goes by its id;
	// the disk away, never listed, by what was stored there.
	if want := []string{"local Documents", "spare Documents away", "cloud Documents", "cloud old-server"}; !reflect.DeepEqual(holders, want) {
		t.Errorf("%q", holders)
	}
	if h := docs.Holders[0]; h.Schedule == nil || h.Schedule.Frequency != jobs.Daily || h.Copied {
		t.Errorf("%+v", h)
	}
	if slices.Contains(w.rs.listed, "spare") || slices.Contains(w.rs.listed, "new") {
		t.Errorf("listed %q", w.rs.listed)
	}
}

func TestSourcesUnreachable(t *testing.T) {
	w := newWorld(t)
	w.backup("local", "docs", w.docsTag(), noon, w.docs)
	w.rs.unlisted["cloud"] = true
	w.e.Fail = func(op string, r restic.Repo) error {
		if r.Dir == "/repos/cloud" {
			return &restic.Error{Op: op, Kind: restic.Unreachable, Message: "no such host"}
		}
		return nil
	}
	srcs, err := w.r.Sources(context.Background())
	if err != nil || len(srcs) != 1 || len(srcs[0].Holders) != 1 {
		t.Fatalf("%+v %v", srcs, err)
	}
	if w.ds.reached["cloud"] == nil {
		t.Error("not recorded as unreachable")
	}
}

func TestDates(t *testing.T) {
	w := newWorld(t)
	var want []string
	for _, d := range []struct {
		ago  time.Duration
		kept string
	}{
		{0, KeptLatest}, {day, KeptEvery}, {2 * day, KeptEvery}, {6 * day, KeptEvery},
		{14 * day, KeptWeek}, {21 * day, KeptWeek}, {60 * day, KeptMonth}, {200 * day, KeptFirst},
	} {
		w.backup("local", "docs", w.docsTag(), noon.Add(-d.ago), w.docs)
		want = append(want, d.kept)
	}
	w.backup("local", "docs", "system", noon, "/persist")
	dates, err := w.r.Dates(context.Background(), "local", "docs", w.docsTag(), "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i, d := range dates {
		got = append(got, d.Kept)
		if i > 0 && !d.Time.Before(dates[i-1].Time) {
			t.Errorf("not newest first: %v", dates)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("kept %q\nwant %q", got, want)
	}

	// Another server's backup: no rule this server knows.
	for i := range 3 {
		w.backup("cloud", "theirs", w.docsTag(), noon.Add(-time.Duration(i)*30*day), w.docs)
	}
	dates, _ = w.r.Dates(context.Background(), "cloud", "theirs", w.docsTag(), "")
	if got := []string{dates[0].Kept, dates[1].Kept, dates[2].Kept}; !reflect.DeepEqual(got, []string{KeptLatest, KeptEvery, KeptFirst}) {
		t.Errorf("theirs %q", got)
	}

	for _, c := range []struct {
		dest, backup string
		status       int
	}{
		{"local", "photos", http.StatusNotFound},
		{"new", "docs", http.StatusConflict},
		{"", "docs", http.StatusBadRequest},
	} {
		if _, err := w.r.Dates(context.Background(), c.dest, c.backup, w.docsTag(), ""); status(err) != c.status {
			t.Errorf("%s %s: %v", c.dest, c.backup, err)
		}
	}
}

func TestBrowse(t *testing.T) {
	w := newWorld(t)
	before := w.backup("local", "docs", w.docsTag(), noon.Add(-day), w.docs)
	w.e.Files[filepath.Join(w.docs, "new.txt")] = "since"
	w.e.hide = map[string][]string{before: {filepath.Join(w.docs, "new.txt")}}
	snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	w.write(filepath.Join(w.docs, "letter.txt"), "dear owner, again")

	f, err := w.r.Browse(context.Background(), "local", snap, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range f.Entries {
		got = append(got, e.Kind+" "+e.Name+" "+e.Now+map[bool]string{true: " changed"}[e.Changed])
	}
	if want := []string{"folder Taxes missing", "file letter.txt there", "file new.txt missing changed"}; f.Path != w.docs || f.Label != "Documents" || !reflect.DeepEqual(got, want) {
		t.Errorf("%s %s %q", f.Path, f.Label, got)
	}
	if f, _ := w.r.Browse(context.Background(), "local", before, filepath.Join(w.docs, "Taxes")); len(f.Entries) != 2 || f.Entries[0].Changed {
		t.Errorf("%+v", f)
	}
	if _, err := w.r.Browse(context.Background(), "local", snap, w.tmp); status(err) != http.StatusNotFound {
		t.Errorf("outside: %v", err)
	}
	if _, err := w.r.Browse(context.Background(), "cloud", snap, ""); status(err) != http.StatusNotFound {
		t.Errorf("elsewhere: %v", err)
	}
	w.ds.set("local", dest.Away, dest.NotMounted)
	if _, err := w.r.Browse(context.Background(), "local", snap, ""); status(err) != http.StatusConflict || refuse.Words(err) != "USB disk isn't mounted." {
		t.Errorf("away: %v", err)
	}
}

func TestSearch(t *testing.T) {
	w := newWorld(t)
	w.backup("local", "docs", w.docsTag(), noon.Add(-day), w.docs)
	last := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	if _, err := w.e.Copy(context.Background(), repo("local"), repo("cloud"), restic.CopyOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	w.backup("local", "apps", "system", noon, "/persist")
	if _, err := w.r.Search("n"); status(err) != http.StatusBadRequest {
		t.Errorf("one letter: %v", err)
	}
	work, err := w.r.Search(" NOTES ")
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	res, err := work(context.Background(), func(_ int, m string) { said = append(said, m) })
	if err != nil {
		t.Fatal(err)
	}
	hits := res.(map[string]any)["hits"].([]Hit)
	if len(hits) != 1 {
		t.Fatalf("%+v", hits)
	}
	h := hits[0]
	if h.Path != filepath.Join(w.docs, "Taxes", "notes.txt") || h.Label != "Documents › Taxes" || h.DestinationID != "local" ||
		h.BackupName != "Documents" || h.Host != server || h.Dates != 2 || h.Snapshot != last || !h.Last.Equal(noon) || !h.First.Equal(noon.Add(-day)) {
		t.Errorf("%+v", h)
	}
	if !reflect.DeepEqual(said, []string{"Looking on USB disk"}) {
		t.Errorf("%q", said)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := work(ctx, func(int, string) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// Every backup of a folder is looked through, whichever server or destination
// has it.
func TestSearchEveryBackup(t *testing.T) {
	w := newWorld(t)
	w.backup("local", "docs", w.docsTag(), noon, filepath.Join(w.docs, "letter.txt"))
	// The Fake has each date hold what is in its paths now.
	add := func(name string) string {
		dir := filepath.Join(w.docs, name)
		w.e.Files[filepath.Join(dir, name+".txt")] = "text"
		return dir
	}
	w.backupBy("attic", "local", "docs", w.docsTag(), noon, add("attic"), filepath.Join(w.docs, "letter.txt"))
	w.backup("local", "more", w.docsTag(), noon, add("second"), filepath.Join(w.docs, "letter.txt"))
	w.backup("cloud", "docs", w.docsTag(), noon.Add(-400*day), add("old"))
	for q, want := range map[string][]string{
		"attic.txt": {"attic docs local"}, "second.txt": {server + " more local"}, "old.txt": {server + " docs cloud"},
		"letter.txt": {server + " docs local", server + " more local", "attic docs local"},
	} {
		work, _ := w.r.Search(q)
		res, err := work(context.Background(), func(int, string) {})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, h := range res.(map[string]any)["hits"].([]Hit) {
			got = append(got, h.Host+" "+h.BackupID+" "+h.DestinationID)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q, want %q", q, got, want)
		}
	}
}

// What another server adds shows once the list is a minute old, and what was
// known still does when the destination can't be read.
func TestListsAgain(t *testing.T) {
	w := newWorld(t)
	at := noon
	w.r.o.Now = func() time.Time { return at }
	w.rs.now, w.rs.known = w.r.o.Now, map[string][]restic.Snapshot{}
	w.backup("local", "docs", w.docsTag(), noon, w.docs)
	dates := func() int {
		t.Helper()
		ds, err := w.r.Dates(context.Background(), "local", "docs", w.docsTag(), "")
		if err != nil {
			t.Fatal(err)
		}
		return len(ds)
	}
	if n := dates(); n != 1 {
		t.Fatalf("%d dates", n)
	}
	w.backup("local", "docs", w.docsTag(), noon.Add(time.Second), w.docs)
	if n := dates(); n != 1 {
		t.Errorf("%d dates at once", n)
	}
	at = noon.Add(2 * time.Minute)
	if n := dates(); n != 2 {
		t.Errorf("%d dates later", n)
	}
	w.e.Fail = func(op string, _ restic.Repo) error {
		return &restic.Error{Op: op, Kind: restic.Unreachable}
	}
	at = noon.Add(4 * time.Minute)
	if n := dates(); n != 2 {
		t.Errorf("%d dates while it can't be reached", n)
	}
}

func TestDownload(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	ctx := context.Background()
	unzip := func(d Download) []string {
		var b bytes.Buffer
		if err := d.Write(&b); err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range zr.File {
			rc, _ := f.Open()
			text, _ := io.ReadAll(rc)
			names = append(names, f.Name+"="+string(text))
		}
		return names
	}

	d, err := w.r.Download(ctx, "local", snap, []string{filepath.Join(w.docs, "letter.txt")})
	var b bytes.Buffer
	if err != nil || d.Zip || d.Name != "letter.txt" || d.Size != 10 || d.Write(&b) != nil || b.String() != "dear owner" {
		t.Errorf("a file: %+v %v %q", d, err, b.String())
	}
	d, err = w.r.Download(ctx, "local", snap, []string{filepath.Join(w.docs, "Taxes")})
	if want := []string{"Taxes/2025.pdf=receipts", "Taxes/notes.txt=keep these"}; err != nil || !d.Zip || d.Name != "Taxes.zip" || !reflect.DeepEqual(unzip(d), want) {
		t.Errorf("a folder: %+v %v", d, err)
	}
	d, err = w.r.Download(ctx, "local", snap, []string{filepath.Join(w.docs, "Taxes"), filepath.Join(w.docs, "letter.txt")})
	if want := []string{"Taxes/2025.pdf=receipts", "Taxes/notes.txt=keep these", "letter.txt=dear owner"}; err != nil || d.Name != "restore-2026-11-27.zip" || !reflect.DeepEqual(unzip(d), want) {
		t.Errorf("several: %+v %v", d, err)
	}
	if _, err := w.r.Download(ctx, "local", snap, []string{filepath.Join(w.docs, "gone.txt")}); status(err) != http.StatusNotFound {
		t.Errorf("not there: %v", err)
	}
}

func TestRestoreFiles(t *testing.T) {
	letter, taxes := "letter.txt", filepath.Join("Taxes", "2025.pdf")
	for _, c := range []struct {
		existing, folder string
		files            map[string]string
		renamed          int
	}{
		{existing: KeepBoth, renamed: 1, files: map[string]string{
			letter: "dear owner", taxes: "receipts", "letter (before restore).txt": "changed", filepath.Join("Taxes", "notes.txt"): "keep these"}},
		{existing: Replace, files: map[string]string{letter: "dear owner", taxes: "receipts"}},
		{existing: Skip, files: map[string]string{letter: "changed", taxes: "receipts", "letter (before restore).txt": "<missing>"}},
		{existing: KeepBoth, folder: "Old", files: map[string]string{
			filepath.Join("Old", letter): "dear owner", filepath.Join("Old", taxes): "receipts", letter: "changed"}},
	} {
		w := newWorld(t)
		snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
		w.write(filepath.Join(w.docs, letter), "changed")
		w.write(filepath.Join(w.docs, "Taxes", "notes.txt"), "keep these")
		in := FilesInput{DestinationID: "local", Snapshot: snap, Existing: c.existing,
			Paths: []string{filepath.Join(w.docs, letter), filepath.Join(w.docs, "Taxes"), filepath.Join(w.docs, "Taxes", "2025.pdf")}}
		if c.folder != "" {
			in.Folder = filepath.Join(w.docs, c.folder)
			w.write(filepath.Join(in.Folder, ".keep"), "")
		}
		sp, work, err := w.r.files(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		x := sp.Restore
		if sp.Kind != runner.KindRestore || sp.JobName != "Documents" || sp.DestinationID != "local" ||
			!reflect.DeepEqual(x.Items, []string{"Documents › Taxes", "Documents › letter.txt"}) || !reflect.DeepEqual(x.ItemKinds, []string{"folder", "file"}) ||
			x.Existing != c.existing || !x.SnapshotTime.Equal(noon) {
			t.Errorf("%s: %+v %+v", c.existing, sp, x)
		}
		h := record(sp)
		if err := work(context.Background(), h); err != nil {
			t.Errorf("%s %s: %v", c.existing, c.folder, err)
		}
		for name, text := range c.files {
			if got := w.read(filepath.Join(w.docs, name)); got != text && (text != "<missing>" || got[0] != '<') {
				t.Errorf("%s %s: %s is %q", c.existing, c.folder, name, got)
			}
		}
		if h.run.Restore.Renamed != c.renamed || h.run.Restore.Files == 0 {
			t.Errorf("%s %s: %+v", c.existing, c.folder, h.run.Restore)
		}
	}
}

func TestRestoreFilesRefused(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	sys := w.backup("local", "apps", "system", noon, w.notes, notesDef, notesTemplate)
	letter := []string{filepath.Join(w.docs, "letter.txt")}
	w.write(letter[0], "dear owner")
	w.fs.never = filepath.Join(w.tmp, "appdata")
	never := w.backup("local", "docs", w.docsTag(), noon, w.notes)
	for _, c := range []struct {
		name   string
		in     FilesInput
		status int
	}{
		{"no choice", FilesInput{DestinationID: "local", Snapshot: snap, Paths: letter}, http.StatusBadRequest},
		{"nothing", FilesInput{DestinationID: "local", Snapshot: snap, Existing: Skip}, http.StatusBadRequest},
		{"not there", FilesInput{DestinationID: "local", Snapshot: snap, Existing: Skip, Paths: []string{filepath.Join(w.docs, "x")}}, http.StatusNotFound},
		{"outside", FilesInput{DestinationID: "local", Snapshot: snap, Existing: Skip, Paths: []string{w.tmp}}, http.StatusNotFound},
		{"into a file", FilesInput{DestinationID: "local", Snapshot: snap, Existing: Skip, Paths: letter, Folder: filepath.Join(letter[0], "x")}, http.StatusConflict},
		{"over the system's own data", FilesInput{DestinationID: "local", Snapshot: never, Existing: Skip, Paths: []string{filepath.Join(w.notes, "notes.db")}}, http.StatusBadRequest},
		{"settings in place", FilesInput{DestinationID: "local", Snapshot: sys, Existing: Replace, Paths: []string{filepath.Join(w.notes, "notes.db")}}, http.StatusConflict},
	} {
		if _, err := w.r.RestoreFiles(context.Background(), c.in); status(err) != c.status {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	w.fs.gone = true
	if _, err := w.r.RestoreFiles(context.Background(), FilesInput{DestinationID: "local", Snapshot: snap, Existing: Skip, Paths: letter}); status(err) != http.StatusConflict {
		t.Errorf("its disk not mounted: %v", err)
	}
	if len(w.rs.specs) != 0 {
		t.Errorf("queued %d", len(w.rs.specs))
	}
}

// An app writing where files go back is stopped while they do.
func TestRestoreFilesStopsWriter(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	w.as.keeper = map[string]string{w.docs: notesID}
	_, work, err := w.r.files(context.Background(), FilesInput{DestinationID: "local", Snapshot: snap, Existing: Replace, Paths: []string{filepath.Join(w.docs, "letter.txt")}})
	if err != nil {
		t.Fatal(err)
	}
	h := &recorder{run: runner.Run{Restore: &runner.RestoreInfo{}}}
	if err := work(context.Background(), h); err != nil || !reflect.DeepEqual(w.as.stopped, []string{notesID}) || !reflect.DeepEqual(h.reading, []string{w.docs}) {
		t.Errorf("%v %q %q", err, w.as.stopped, h.reading)
	}
}

// A restore that was stopped leaves files half written, of the right size.
// Restoring again puts them right whatever is to happen to what is there, keeps
// what is the owner's, and says meanwhile what is unfinished.
func TestRestoreAfterStop(t *testing.T) {
	for _, existing := range []string{Skip, KeepBoth, Replace} {
		w := newWorld(t)
		snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
		letter, taxes := filepath.Join(w.docs, "letter.txt"), filepath.Join(w.docs, "Taxes", "2025.pdf")
		w.write(taxes, "the owner's own")
		_, work, err := w.r.files(context.Background(), FilesInput{DestinationID: "local", Snapshot: snap, Existing: existing, Paths: []string{letter}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(context.Background())
		w.e.cut = stop
		h := &recorder{run: runner.Run{ID: "r1", Restore: &runner.RestoreInfo{}}}
		if err := work(ctx, h); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: stopped: %v", existing, err)
		}
		if got := w.read(letter); got == "dear owner" || len(got) != len("dear owner") {
			t.Fatalf("%s: half written: %q", existing, got)
		}
		if h.unfinished != "Files being put back in Documents › letter.txt may be incomplete. Restore them again to finish." {
			t.Errorf("%s: %q", existing, h.unfinished)
		}

		_, work, err = w.r.files(context.Background(), FilesInput{DestinationID: "local", Snapshot: snap, Existing: existing, Paths: []string{w.docs}})
		if err != nil {
			t.Fatal(err)
		}
		h = &recorder{run: runner.Run{ID: "r2", Restore: &runner.RestoreInfo{}}}
		if err := work(context.Background(), h); err != nil || h.unfinished != "" {
			t.Errorf("%s: again: %v, unfinished %q", existing, err, h.unfinished)
		}
		if got := w.read(letter); got != "dear owner" {
			t.Errorf("%s: %q", existing, got)
		}
		if got, want := w.read(taxes), map[string]string{Skip: "the owner's own", KeepBoth: "receipts", Replace: "receipts"}[existing]; got != want {
			t.Errorf("%s: the owner's is %q", existing, got)
		}
		if _, err := os.Stat(filepath.Join(w.docs, "letter (before restore).txt")); err == nil {
			t.Errorf("%s: kept the half", existing)
		}
		if hs := w.r.halves(); len(hs) != 0 {
			t.Errorf("%s: still unfinished: %+v", existing, hs)
		}
	}
}

// A file that a stopped restore wrote over can be the owner's work since, so it
// is kept beside what is put back.
func TestRestoreAfterStopReplacing(t *testing.T) {
	for _, existing := range []string{Skip, KeepBoth} {
		w := newWorld(t)
		snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
		letter := filepath.Join(w.docs, "letter.txt")
		in := FilesInput{DestinationID: "local", Snapshot: snap, Existing: Replace, Paths: []string{letter}}
		w.write(letter, "changed")
		_, work, _ := w.r.files(context.Background(), in)
		ctx, stop := context.WithCancel(context.Background())
		w.e.cut = stop
		_ = work(ctx, &recorder{run: runner.Run{ID: "r1", Restore: &runner.RestoreInfo{}}})
		half := w.read(letter)
		in.Existing = existing
		_, work, _ = w.r.files(context.Background(), in)
		h := &recorder{run: runner.Run{ID: "r2", Restore: &runner.RestoreInfo{}}}
		if err := work(context.Background(), h); err != nil {
			t.Fatal(err)
		}
		if got := w.read(letter); got != "dear owner" {
			t.Errorf("%s: %q", existing, got)
		}
		if got := w.read(filepath.Join(w.docs, "letter (before restore).txt")); got != half || h.run.Restore.Renamed != 1 {
			t.Errorf("%s: kept %q, %d renamed", existing, got, h.run.Restore.Renamed)
		}
	}
}

// Until the daemon is back from a crash, a private file of root's can be the
// owner's, so none is removed.
func TestRestoreAfterCrash(t *testing.T) {
	for _, existing := range []string{Skip, KeepBoth} {
		w := newWorld(t)
		snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
		letter := filepath.Join(w.docs, "letter.txt")
		w.write(letter, "the owner's key")
		if err := os.Chmod(letter, 0o600); err != nil {
			t.Fatal(err)
		}
		w.r.writing(half{RunID: "r1", Snapshot: snap, Paths: []string{w.docs}, From: time.Now().Add(-time.Minute)})
		w.r.died()
		_, work, err := w.r.files(context.Background(), FilesInput{DestinationID: "local", Snapshot: snap, Existing: existing, Paths: []string{letter}})
		if err != nil {
			t.Fatal(err)
		}
		if err := work(context.Background(), &recorder{run: runner.Run{ID: "r2", Restore: &runner.RestoreInfo{}}}); err != nil {
			t.Fatal(err)
		}
		if got := w.read(letter); got != "dear owner" {
			t.Errorf("%s: %q", existing, got)
		}
		if got := w.read(filepath.Join(w.docs, "letter (before restore).txt")); got != "the owner's key" {
			t.Errorf("%s: the owner's is %q", existing, got)
		}
	}
}

// What the owner has changed since a restore was stopped is theirs again.
func TestRestoreAfterStopChanged(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	letter := filepath.Join(w.docs, "letter.txt")
	in := FilesInput{DestinationID: "local", Snapshot: snap, Existing: Skip, Paths: []string{letter}}
	_, work, _ := w.r.files(context.Background(), in)
	ctx, stop := context.WithCancel(context.Background())
	w.e.cut = stop
	_ = work(ctx, &recorder{run: runner.Run{ID: "r1", Restore: &runner.RestoreInfo{}}})
	w.write(letter, "my new letter")
	if err := os.Chtimes(letter, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	_, work, _ = w.r.files(context.Background(), in)
	if err := work(context.Background(), &recorder{run: runner.Run{ID: "r2", Restore: &runner.RestoreInfo{}}}); err != nil {
		t.Fatal(err)
	}
	if got := w.read(letter); got != "my new letter" {
		t.Errorf("%q", got)
	}
}

// A run with files that couldn't be put back, and an app that wasn't started
// after it, says both.
func TestRestoreFilesSaysBoth(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	w.as.keeper = map[string]string{w.docs: notesID}
	w.as.start = errors.New("data among them is a link to / on this server. It was renamed to data.refused")
	w.e.spoilt = []restic.FileError{{Path: "/letter.txt", Message: "lchown letter.txt: operation not permitted"}}
	_, work, err := w.r.files(context.Background(), FilesInput{DestinationID: "local", Snapshot: snap, Existing: Replace, Paths: []string{filepath.Join(w.docs, "letter.txt")}})
	if err != nil {
		t.Fatal(err)
	}
	var e *runner.Ended
	if err := work(context.Background(), &recorder{run: runner.Run{Restore: &runner.RestoreInfo{}}}); !errors.As(err, &e) || e.State != runner.Warnings ||
		!strings.Contains(e.Detail, "1 file couldn't be put back") || !strings.Contains(e.Detail, "data.refused") {
		t.Errorf("%v", err)
	}
}

func TestRestoreApp(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "apps", "app:container:notes", noon, w.notes, notesDef, notesTemplate)
	w.write(filepath.Join(w.notes, "notes.db"), "broken")
	in := AppInput{DestinationID: "local", Snapshot: snap, App: notesID}
	sp, work, err := w.r.appRun(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	x := sp.Restore
	if sp.Key != "restore:app:container:notes" || !reflect.DeepEqual(x.Items, []string{"Notes"}) || !reflect.DeepEqual(x.ItemKinds, []string{"app"}) ||
		!reflect.DeepEqual(x.Aside, []string{"appdata › notes.before-restore"}) || x.Existing != Replace {
		t.Errorf("%+v %+v", sp, x)
	}
	h := record(sp)
	if err := work(context.Background(), h); err != nil {
		t.Fatal(err, h.log)
	}
	if got := w.read(filepath.Join(w.notes, "notes.db")); got != "notes" {
		t.Errorf("put back %q", got)
	}
	if got := w.read(filepath.Join(w.notes+".before-restore", "notes.db")); got != "broken" {
		t.Errorf("set aside %q", got)
	}
	if !reflect.DeepEqual(w.as.stopped, []string{notesID}) || !reflect.DeepEqual(h.run.Restore.Aside, x.Aside) {
		t.Errorf("%q %+v", w.as.stopped, h.run.Restore)
	}

	// A second restore sets aside beside the first; one that fails puts
	// back what was there.
	w.write(filepath.Join(w.notes, "notes.db"), "broken again")
	w.e.Fail = func(op string, _ restic.Repo) error {
		if op == "restore" {
			return &restic.Error{Op: op, Message: "it broke"}
		}
		return nil
	}
	if err := work(context.Background(), record(sp)); !ended(err, runner.Failed) {
		t.Errorf("failed: %v", err)
	}
	if got := w.read(filepath.Join(w.notes, "notes.db")); got != "broken again" {
		t.Errorf("after failing %q", got)
	}
	if got := w.read(filepath.Join(w.notes+".before-restore 2", "notes.db")); got[0] != '<' {
		t.Errorf("left aside %q", got)
	}

	w.e.Fail = nil
	w.as.start = apps.ErrNotRemade
	var e *runner.Ended
	if err := work(context.Background(), record(sp)); !errors.As(err, &e) || e.State != runner.Warnings ||
		e.Detail != "Notes's files are back, but its container couldn't be made again. Add it from its template on the Docker page." {
		t.Errorf("not made again: %v", err)
	}
	w.as.start = nil
	w.as.fail = errors.New("docker: it failed (500)")
	if err := work(context.Background(), record(sp)); !ended(err, runner.Failed) {
		t.Errorf("won't stop: %v", err)
	}

	for _, c := range []struct {
		docker, app string
		status      int
	}{
		{apps.Off, notesID, http.StatusConflict},
		{apps.Down, notesID, http.StatusConflict},
		{apps.On, "photos", http.StatusNotFound},
	} {
		w.as.docker = c.docker
		if _, err := w.r.RestoreApp(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: c.app}); status(err) != c.status {
			t.Errorf("%s %s: %v", c.docker, c.app, err)
		}
	}
}

// A restore writes as root, so it goes nowhere but the owners' files, and
// through no link put in its way.
func TestRestoreFilesStraight(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	outside := t.TempDir()
	in := FilesInput{DestinationID: "local", Snapshot: snap, Existing: Replace, Paths: []string{filepath.Join(w.docs, "Taxes", "2025.pdf")}}
	to := in
	to.Folder = outside
	if _, _, err := w.r.files(context.Background(), to); status(err) != http.StatusBadRequest {
		t.Errorf("outside: %v", err)
	}
	sp, work, err := w.r.files(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	taxes := filepath.Join(w.docs, "Taxes")
	if err := errors.Join(os.MkdirAll(w.docs, 0o755), os.RemoveAll(taxes), os.Symlink(outside, taxes)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.r.files(context.Background(), in); status(err) != http.StatusConflict {
		t.Errorf("through a link: %v", err)
	}
	if err := work(context.Background(), record(sp)); !ended(err, runner.Failed) {
		t.Errorf("through a link made since: %v", err)
	}
	if e, _ := os.ReadDir(outside); len(e) != 0 {
		t.Errorf("wrote %v outside", e)
	}
}

// An app's restore cut short by the server going down goes back to what was
// set aside when the app has stayed stopped, else is left for the owner.
func TestMend(t *testing.T) {
	killed := func(t *testing.T) (*world, string) {
		w := newWorld(t)
		snap := w.backup("local", "apps", "app:container:notes", noon, w.notes, notesDef, notesTemplate)
		w.write(filepath.Join(w.notes, "notes.db"), "mine")
		sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID})
		if err != nil {
			t.Fatal(err)
		}
		// Nothing runs any more once restic is asked to write.
		w.e.Fail = func(op string, _ restic.Repo) error {
			if op == "restore" {
				w.write(filepath.Join(w.notes, "half"), "")
				panic("killed")
			}
			return nil
		}
		func() {
			defer func() { _ = recover() }()
			_ = work(context.Background(), record(sp))
		}()
		w.r = New(w.r.o)
		return w, w.notes + aside
	}
	compose := func(dir string) string { return filepath.Join(dir, "notes.db") }

	w, was := killed(t)
	sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: w.snaps("app:container:notes"), App: notesID})
	if err != nil {
		t.Fatal(err)
	}
	if err := work(context.Background(), record(sp)); !ended(err, runner.Failed) || w.read(compose(was)) != "mine" {
		t.Errorf("restored again before it was put right: %v", err)
	}
	// Only one a service before left is put right, not one going.
	w.r.cut = nil
	if !w.r.Mend(false, func(string) bool { return true }) || !w.r.there(was) {
		t.Error("undid a restore going")
	}
	w.r = New(w.r.o)
	w.fs.gone = true
	if w.r.Mend(false, func(string) bool { return true }) {
		t.Error("done with its disk away")
	}
	w.fs.gone = false
	if !w.r.Mend(false, func(app string) bool { return app == notesID }) || w.read(compose(w.notes)) != "mine" || w.r.there(was) ||
		w.r.there(filepath.Join(w.notes, "half")) || len(w.r.Half()) != 0 || len(w.r.unfinished()) != 0 {
		t.Errorf("not put back: %q %+v", w.read(compose(w.notes)), w.r.unfinished())
	}
	if want := []string{"r1 : Notes was put back as it was before the restore."}; !reflect.DeepEqual(w.rs.amended, want) {
		t.Errorf("%q", w.rs.amended)
	}

	// Started since: both are kept, and said once.
	w, was = killed(t)
	for range 2 {
		if !w.r.Mend(false, func(string) bool { return false }) {
			t.Error("asks again")
		}
	}
	if w.read(compose(was)) != "mine" || !w.r.there(filepath.Join(w.notes, "half")) || len(w.r.Half()) != 1 {
		t.Errorf("not left: %+v", w.r.Half())
	}
	if want := []string{"r1 failed: Notes is half restored. What it had before is still in appdata › notes.before-restore. " +
		"Stop Notes on the Docker page and restore it again. Or go back yourself: move appdata › notes away, and give what it had before its old name."}; !reflect.DeepEqual(w.rs.amended, want) {
		t.Errorf("%q", w.rs.amended)
	}
	w.e.Fail = nil
	if sp, work, err = w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: w.snaps("app:container:notes"), App: notesID}); err != nil {
		t.Fatal(err)
	}
	if err := work(context.Background(), record(sp)); err != nil || len(w.r.Half()) != 0 || w.read(compose(was)) != "mine" {
		t.Errorf("after restoring it again: %v %+v", err, w.r.Half())
	}

	// Cut short while going back.
	w, was = killed(t)
	u := w.r.unfinished()[0]
	if err := os.Rename(w.notes, u.Moved[0].Half); err != nil {
		t.Fatal(err)
	}
	if !w.r.Mend(false, func(string) bool { return true }) || w.read(compose(w.notes)) != "mine" || w.r.there(was) || w.r.there(u.Moved[0].Half) {
		t.Errorf("%q", w.read(compose(w.notes)))
	}
}

// bootAt is this machine, but for a boot device in a folder.
type bootAt struct {
	folders.System
	dir string
}

func (b bootAt) Path(p string) string {
	if strings.HasPrefix(p, "/boot/") {
		return filepath.Join(b.dir, p)
	}
	return p
}

// TestRemakeLost: the server restarts before an app that was put back is made
// again or started, which only Apps knew of.
func TestRemakeLost(t *testing.T) {
	const make, start = "Notes was put back. It starts once the array is started again.", "The server was restarted before that. "
	for _, c := range []struct {
		name string
		// had and has are its containers before and after, old and now its
		// templates on the boot device.
		had, has, old, now string
		start              error
		holds, idle        bool
		amended, left      string
	}{
		{name: "gone", old: "", now: template, start: apps.ErrStays,
			amended: "Notes's files and template are back, but the container wasn't made again. Add it from its template on the Docker page.",
			left:    "Notes's files and template are back, but the container wasn't made again. Add it from its template on the Docker page."},
		{name: "as before", had: "1", has: "1", old: "<Container/>", now: template, start: apps.ErrStays,
			amended: "Notes's files and template are back, but the container wasn't made again. It is set up as it was before. Restore it again.",
			left:    "Notes's files and template are back, but the container wasn't made again. It is set up as it was before. Restore it again."},
		{name: "no template yet", had: "1", has: "1", old: "<Container/>", now: "<Container/>", start: apps.ErrStays,
			amended: "Notes's files are back, but its template isn't. Restore it again."},
		{name: "made", had: "1", has: "2", old: "<Container/>", now: template, start: apps.ErrStays},
		{name: "same, not started", had: "1", has: "1", old: template, now: template, start: apps.ErrStays, idle: true,
			amended: "Notes isn't running. Start it on the Docker page."},
		{name: "same, started", had: "1", has: "1", old: template, now: template, start: apps.ErrStays},
		{name: "still known", old: "", now: template, start: apps.ErrStays, holds: true},
		{name: "told then", old: "", now: template, start: &apps.NotRemade{Why: "No.", Next: "Add it."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.e.Files[notesTemplate], w.e.Files[notesDef+"/app.json"] = template, `{"version":1,"os":"unraid","kind":"container","name":"notes"}`
			w.r.o.Host = bootAt{dir: w.tmp}
			onBoot := func(text string) {
				if text != "" {
					w.write(filepath.Join(w.tmp, notesTemplate), text)
				}
			}
			onBoot(c.old)
			w.as.id, w.as.start = c.had, c.start
			snap := w.backup("local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
			sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID})
			if err != nil {
				t.Fatal(err)
			}
			var e *runner.Ended
			if err := work(context.Background(), record(sp)); !errors.As(err, &e) || errors.Is(c.start, apps.ErrStays) && e.Detail != make {
				t.Fatal(err)
			}

			onBoot(c.now)
			w.as.id, w.as.holds, w.as.idle = c.has, c.holds, c.idle
			w.r = New(w.r.o)
			for range 2 {
				if !w.r.Mend(false, func(string) bool { return true }) {
					t.Error("asks again")
				}
			}
			var want []string
			if c.amended != "" {
				want = []string{"r1 : " + start + c.amended}
			}
			if !reflect.DeepEqual(w.rs.amended, want) {
				t.Errorf("said %q", w.rs.amended)
			}
			half := w.r.Half()
			if c.left == "" && len(half) > 0 || c.left != "" && (len(half) != 1 || w.r.Advice(half[0]) != c.left) {
				t.Errorf("left %+v", half)
			}
			if n := len(w.r.unfinished()); n > 0 != (c.left != "" || c.holds) {
				t.Errorf("%d kept", n)
			}
			if got := w.read(filepath.Join(w.notes, "notes.db")); got != "notes" {
				t.Errorf("its files are %q", got)
			}
			// The owner has seen to it, or Apps has.
			w.as.id, w.as.holds = "3", false
			w.r.Settled(notesID)
			if len(w.r.Half()) != 0 || len(w.r.unfinished()) != 0 {
				t.Errorf("still kept: %+v", w.r.unfinished())
			}
		})
	}
}

// TestRemakeFails: Apps can't make the container once the array is back.
func TestRemakeFails(t *testing.T) {
	w := newWorld(t)
	w.e.Files[notesTemplate], w.e.Files[notesDef+"/app.json"] = template, `{"version":1,"os":"unraid","kind":"container","name":"notes"}`
	w.r.o.Host = bootAt{dir: w.tmp}
	w.as.start = apps.ErrStays
	snap := w.backup("local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
	sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID})
	if err != nil {
		t.Fatal(err)
	}
	_ = work(context.Background(), record(sp))
	w.write(filepath.Join(w.tmp, notesTemplate), template)
	w.r = New(w.r.o)
	w.as.holds = true
	w.r.Mend(false, func(string) bool { return true })
	w.as.holds = false
	w.r.Settled(notesID)
	if len(w.rs.amended) != 0 || len(w.r.Half()) != 1 {
		t.Errorf("said twice %q, or not kept: %+v", w.rs.amended, w.r.Half())
	}
	w.as.start = nil
	if err := work(context.Background(), record(sp)); err != nil || len(w.r.Half()) != 0 {
		t.Errorf("restored again: %v %+v", err, w.r.Half())
	}
}

// An app put back that won't start says why.
func TestRestoreAppWontStart(t *testing.T) {
	w := newWorld(t)
	w.as.start = errors.New("notes couldn't be started again: port is already allocated")
	snap := w.backup("local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
	sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID})
	if err != nil {
		t.Fatal(err)
	}
	var e *runner.Ended
	if err := work(context.Background(), record(sp)); !errors.As(err, &e) ||
		e.Detail != "Notes was put back. notes couldn't be started again: port is already allocated. Start it on the Docker page." {
		t.Errorf("%v", err)
	}
	if len(w.r.unfinished()) != 0 {
		t.Errorf("%+v", w.r.unfinished())
	}
}

func (w *world) settings() string {
	return w.backup("local", "apps", jobs.SettingsTag, noon, "/boot")
}

func TestRestoreSettingsIntoFolder(t *testing.T) {
	w := newWorld(t)
	snap, theirs := w.settings(), w.backupBy("attic", "local", "other", jobs.SystemTag, noon, w.notes)
	folder := filepath.Join(w.tmp, "restored", "boot")
	for _, c := range []struct {
		snap        string
		assignments bool
		want        map[string]string
	}{
		{snap, false, map[string]string{"boot/bzimage": "linux", "boot/config/ident.cfg": `NAME="Tower"`, "boot/config/super.dat": ""}},
		{snap, true, map[string]string{"boot/config/super.dat": "disks"}},
		{theirs, false, map[string]string{strings.TrimPrefix(w.notes, "/") + "/notes.db": "notes"}},
	} {
		if err := os.RemoveAll(folder); err != nil {
			t.Fatal(err)
		}
		sp, work, err := w.r.settings(context.Background(), SettingsInput{DestinationID: "local", Snapshot: c.snap, Folder: folder, Assignments: c.assignments})
		if err != nil {
			t.Fatal(err)
		}
		if err := work(context.Background(), record(sp)); err != nil {
			t.Fatal(err)
		}
		for f, text := range c.want {
			if got := w.read(filepath.Join(folder, f)); got != text && (text != "" || got[0] != '<') {
				t.Errorf("%s is %q", f, got)
			}
		}
		_ = filepath.WalkDir(folder, func(p string, d os.DirEntry, _ error) error {
			if fi, _ := d.Info(); fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("anyone can read %s, %v", p, fi.Mode())
			}
			return nil
		})
	}
	if len(w.boot.put) != 0 {
		t.Errorf("put on the boot device: %v", w.boot.put)
	}
}

// Into a folder everyone can read, the settings are still root's alone, and
// what was in it stays as it was.
func TestRestoreSettingsIntoOpenFolder(t *testing.T) {
	w := newWorld(t)
	mine := filepath.Join(w.docs, "mine.txt")
	w.write(mine, "mine")
	sp, work, err := w.r.settings(context.Background(), SettingsInput{DestinationID: "local", Snapshot: w.settings(), Folder: w.docs})
	if err != nil {
		t.Fatal(err)
	}
	if err := work(context.Background(), record(sp)); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{w.docs: 0o755, mine: 0o644, w.docs + "/boot": 0o700, w.docs + "/boot/config/shares": 0o700, w.docs + "/boot/config/ident.cfg": 0o600} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
}

// Folders are made only when the restore runs, open as a share's are, through
// an exclusive share's link but no other.
func TestMakeFolder(t *testing.T) {
	w := newWorld(t)
	pool, share := filepath.Join(w.tmp, "cache", "photos"), filepath.Join(w.tmp, "user", "photos")
	w.write(filepath.Join(pool, "cat.jpg"), "a cat")
	outside := t.TempDir()
	if err := errors.Join(os.Mkdir(filepath.Dir(share), 0o755), os.Symlink(pool, share), os.Symlink(outside, filepath.Join(pool, "out"))); err != nil {
		t.Fatal(err)
	}
	w.fs.behind = map[string]string{share: pool}
	snap := w.backup("local", "docs", w.docsTag(), noon, w.docs)
	in := FilesInput{DestinationID: "local", Snapshot: snap, Existing: Skip, Paths: []string{filepath.Join(w.docs, "letter.txt")}}
	for _, f := range []string{share + "/out", share + "/out/new", share + "/cat.jpg/new"} {
		in.Folder = f
		if _, _, err := w.r.files(context.Background(), in); status(err) != http.StatusConflict {
			t.Errorf("%s: %v", f, err)
		}
	}
	in.Folder = share + "/put/back"
	sp, work, err := w.r.files(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if w.r.there(share + "/put") {
		t.Error("made before the restore runs")
	}
	if err := work(context.Background(), record(sp)); err != nil || w.read(pool+"/put/back/letter.txt") != "dear owner" {
		t.Errorf("%v, %s", err, w.read(pool+"/put/back/letter.txt"))
	}
	for _, d := range []string{"/put", "/put/back"} {
		if fi, err := os.Stat(pool + d); err != nil || fi.Mode().Perm() != 0o777 {
			t.Errorf("%s: %v %v", d, fi, err)
		}
	}

	// A link put in the way after it was let through leads nowhere.
	in.Folder = share + "/later/new"
	if _, _, err = w.r.files(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, pool+"/later"); err != nil {
		t.Fatal(err)
	}
	if err := w.r.make(in.Folder, false); err == nil {
		t.Error("made through a link")
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("outside the share: %v", left)
	}
}

func TestRestoreSettingsInPlace(t *testing.T) {
	w := newWorld(t)
	snap, theirs, docs := w.settings(), w.backupBy("attic", "local", "other", jobs.SystemTag, noon, "/boot"), w.backup("local", "docs", w.docsTag(), noon, w.docs)
	parts, err := w.r.SettingsParts(context.Background(), "local", snap)
	if want := []Part{{"shares", []string{"/boot/config/shares"}}, {"templates", []string{"/boot/config/plugins/dockerMan/templates-user"}},
		{"plugins", []string{"/boot/config/plugins"}}, {"identity", []string{"/boot/config/ident.cfg"}}, {"assignments", []string{Assignments}}}; err != nil || !reflect.DeepEqual(parts, want) {
		t.Errorf("%+v %v", parts, err)
	}
	for _, c := range []struct {
		in     SettingsInput
		status int
	}{
		{SettingsInput{Snapshot: snap}, http.StatusBadRequest},
		{SettingsInput{Snapshot: snap, Folder: w.docs, Paths: []string{"/boot/config/ident.cfg"}}, http.StatusBadRequest},
		{SettingsInput{Snapshot: snap, Paths: []string{"/boot/bzimage"}}, http.StatusBadRequest},
		{SettingsInput{Snapshot: snap, Paths: []string{"/boot/config/../bzimage"}}, http.StatusBadRequest},
		{SettingsInput{Snapshot: snap, Paths: []string{"/boot/config/plugins/unrest"}}, http.StatusBadRequest},
		{SettingsInput{Snapshot: snap, Paths: []string{Assignments}}, http.StatusBadRequest},
		{SettingsInput{Snapshot: snap, Paths: []string{"/boot/config/gone.cfg"}}, http.StatusNotFound},
		{SettingsInput{Snapshot: snap, Paths: []string{"/etc/passwd"}}, http.StatusNotFound},
		{SettingsInput{Snapshot: snap, Folder: "/etc"}, http.StatusBadRequest},
		{SettingsInput{Snapshot: theirs, Paths: []string{"/boot/config/ident.cfg"}}, http.StatusConflict},
		{SettingsInput{Snapshot: docs, Folder: w.docs}, http.StatusNotFound},
	} {
		c.in.DestinationID = "local"
		if _, err := w.r.RestoreSettings(context.Background(), c.in); status(err) != c.status {
			t.Errorf("%+v: %v", c.in, err)
		}
	}
	for _, c := range []struct {
		assignments bool
		want        map[string]string
	}{
		{false, map[string]string{"/boot/config/ident.cfg": `NAME="Tower"`, "/boot/config/shares/photos.cfg": "shareUseCache"}},
		{true, map[string]string{"/boot/config/ident.cfg": `NAME="Tower"`, "/boot/config/shares/photos.cfg": "shareUseCache", Assignments: "disks"}},
	} {
		w.boot.put = nil
		sp, work, err := w.r.settings(context.Background(), SettingsInput{DestinationID: "local", Snapshot: snap, Assignments: c.assignments,
			Paths: []string{"/boot/config/shares", "/boot/config/ident.cfg", Assignments}})
		if err != nil {
			t.Fatal(err)
		}
		h := record(sp)
		if err := work(context.Background(), h); err != nil || !reflect.DeepEqual(w.boot.put, c.want) || h.run.Restore.Files != int64(len(c.want)) {
			t.Errorf("%v %v %+v", err, w.boot.put, h.run.Restore)
		}
	}
	if left, _ := os.ReadDir(w.r.o.Temp); len(left) != 0 {
		t.Errorf("left behind %v", left)
	}
}

func TestBootDevice(t *testing.T) {
	w := newWorld(t)
	snap := w.settings()
	for assignments, want := range map[bool][]string{
		false: {"bzimage", "config/ident.cfg", "config/plugins/dockerMan/templates-user/my-notes.xml", "config/plugins/unrest/config.json", "config/shares/photos.cfg"},
		true:  {"bzimage", "config/ident.cfg", "config/plugins/dockerMan/templates-user/my-notes.xml", "config/plugins/unrest/config.json", "config/shares/photos.cfg", "config/super.dat"},
	} {
		d, err := w.r.BootDevice(context.Background(), "local", snap, assignments)
		if err != nil || d.Name != "tower-boot-device-2026-11-27.zip" {
			t.Fatalf("%+v %v", d, err)
		}
		var b bytes.Buffer
		if err := d.Write(&b); err != nil {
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
		if !reflect.DeepEqual(names, want) {
			t.Errorf("%q", names)
		}
	}
	if _, err := w.r.BootDevice(context.Background(), "local", w.backup("local", "docs", w.docsTag(), noon, w.docs), false); status(err) != http.StatusNotFound {
		t.Errorf("of a folder's backup: %v", err)
	}
}

const template = `<?xml version="1.0"?><Container version="2"><Name>notes</Name><Repository>example/notes</Repository><Network>host</Network><Privileged>false</Privileged></Container>`

// What an app's backup says goes on the boot device is only ever its own: the
// rest of that runs as root when the server starts.
func TestRestoreAppOnlyItsOwn(t *testing.T) {
	w := newWorld(t)
	w.write(filepath.Join(w.notes, "notes.db"), "mine")
	for _, p := range []string{"/boot/config/go", "/boot/config", "/boot", "/boot/config/plugins/user.scripts", "/boot/config/plugins/dockerMan/templates-user",
		"/boot/config/plugins/dockerMan/templates-user/../../../go", "/etc/cron.d", "/", "/boot/../boot/config/go"} {
		for _, host := range []string{server, "attic"} {
			snap := w.backupBy(host, "local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate, p)
			if _, err := w.r.RestoreApp(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID, Accept: true}); status(err) < 400 || status(err) > 499 {
				t.Errorf("%s of %s: %v", p, host, err)
			}
			_, err := w.r.RestoreFiles(context.Background(), FilesInput{DestinationID: "local", Snapshot: snap, Paths: []string{p}, Existing: Replace})
			if st := status(err); st < 400 || st > 499 {
				t.Errorf("%s of %s as a file: %v", p, host, err)
			}
		}
	}
	w.fs.never = filepath.Join(w.tmp, "system")
	snap := w.backupBy("attic", "local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate, filepath.Join(w.fs.never, "unrest"))
	if _, err := w.r.RestoreApp(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID, Accept: true}); status(err) != http.StatusBadRequest {
		t.Errorf("over the system's own data: %v", err)
	}
	if len(w.rs.specs) != 0 || len(w.as.stopped) != 0 || len(w.boot.put) != 0 || w.read(filepath.Join(w.notes, "notes.db")) != "mine" || w.r.there(w.notes+aside) {
		t.Errorf("queued %d, stopped %q, put %v", len(w.rs.specs), w.as.stopped, w.boot.put)
	}
}

func TestRestoreAppConsent(t *testing.T) {
	w := newWorld(t)
	w.as.asks = true
	w.e.Files[notesTemplate], w.e.Files[notesDef+"/app.json"] = template, `{"version":1,"os":"unraid","kind":"container","name":"notes"}`
	theirs := w.backupBy("attic", "local", "theirs", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
	in := AppInput{DestinationID: "local", Snapshot: theirs, App: notesID}
	_, err := w.r.RestoreApp(context.Background(), in)
	p, _ := problem.From(err)
	if p.Status != http.StatusConflict || p.Type != "problem:needs-consent" || p.Asks == nil || !reflect.DeepEqual(*p.Asks, []string{"This server's own network (host)"}) {
		t.Errorf("%+v", p)
	}
	if len(w.rs.specs) != 0 || len(w.as.stopped) != 0 {
		t.Error("something was done before the owner accepted")
	}
	in.Accept = true
	sp, work, err := w.r.appRun(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := work(context.Background(), record(sp)); err != nil || len(w.as.made) != 1 {
		t.Fatal(err)
	}
	if d := w.as.made[0]; !d.Accepted || string(d.Boot[notesTemplate]) != template {
		t.Errorf("made from %+v", d)
	}
	// Anyone who can write to a destination can say that this server did.
	forged := w.backupBy(server, "local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
	_, err = w.r.RestoreApp(context.Background(), AppInput{DestinationID: "local", Snapshot: forged, App: notesID})
	if p, _ := problem.From(err); p.Type != "problem:needs-consent" {
		t.Errorf("said to be this server's own: %v", err)
	}
	w.as.asks = false
	if _, err := w.r.RestoreApp(context.Background(), AppInput{DestinationID: "local", Snapshot: forged, App: notesID}); err != nil {
		t.Errorf("nothing new asked: %v", err)
	}
	w.as.asks = true
	w.e.Files[notesTemplate] = "<Container"
	if _, err := w.r.RestoreApp(context.Background(), in); status(err) != http.StatusConflict {
		t.Errorf("accepted, but its template can't be read: %v", err)
	}
}

// An app is only made again and started when all of its files are back. An
// owner or a date that couldn't be set doesn't keep it from that.
func TestRestoreAppPartly(t *testing.T) {
	for _, c := range []struct {
		name, message, detail string
		fails                 bool
	}{
		{"a full disk", "write /mnt/cache/appdata/notes/notes.db: no space left on device", "The disk is full, so not all files could be put back. Notes was left as it was.", true},
		{"a bad disk", "open /mnt/cache/appdata/notes/notes.db: input/output error", "1 file couldn't be put back; the log says which. Notes was left as it was.", true},
		{"an owner", "lchown /mnt/disks/usb/notes/notes.db: operation not permitted", "1 file couldn't be put back; the log says which. Its image couldn't be fetched. Apply its template on the Docker page.", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.write(filepath.Join(w.notes, "notes.db"), "mine")
			snap := w.backup("local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
			w.e.spoilt = []restic.FileError{{Path: "/notes/notes.db", Message: c.message}}
			if !c.fails {
				w.as.start = &apps.NotRemade{Why: "Its image couldn't be fetched.", Next: "Apply its template on the Docker page."}
			}
			sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID})
			if err != nil {
				t.Fatal(err)
			}
			err = work(context.Background(), record(sp))
			state, text := runner.Warnings, "notes"
			if c.fails {
				state, text = runner.Failed, "mine"
			}
			var e *runner.Ended
			if !errors.As(err, &e) || e.State != state || e.Detail != c.detail || (w.as.back != nil) != c.fails {
				t.Errorf("%v, Docker was told %v", err, w.as.back)
			}
			if got := w.read(filepath.Join(w.notes, "notes.db")); got != text || w.r.there(w.notes+aside) == c.fails || (len(w.boot.put) == 0) != c.fails {
				t.Errorf("it holds %q, put on the boot device: %v", got, w.boot.put)
			}
			if c.fails && len(w.r.unfinished()) != 0 {
				t.Errorf("left: %+v", w.r.unfinished())
			}
		})
	}
}

// cramped is this machine with little room.
type cramped struct {
	folders.System
	free int64
}

func (c cramped) Room(string) (int64, int64, error) { return 1 << 40, c.free, nil }

// What an app has now is kept beside what comes back, so both have to fit.
func TestRestoreAppRoom(t *testing.T) {
	w := newWorld(t)
	w.write(filepath.Join(w.notes, "notes.db"), "mine")
	snap := w.backup("local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
	for free, fits := range map[int64]bool{4: false, 5: true} {
		w.r.o.Host = cramped{free: free}
		sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID})
		if err != nil {
			t.Fatal(err)
		}
		w.as.stopped = nil
		err = work(context.Background(), record(sp))
		if fits {
			if err != nil {
				t.Errorf("it fits: %v", err)
			}
			continue
		}
		if !ended(err, runner.Failed) || !strings.Contains(err.Error(), "There isn't enough room") || len(w.as.stopped) != 0 {
			t.Errorf("%v, stopped %v", err, w.as.stopped)
		}
	}
}

func TestRestoreAppNoAnswer(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
	w.as.fail = fmt.Errorf("%w: too slow", apps.ErrNoAnswer)
	sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID})
	if err != nil {
		t.Fatal(err)
	}
	if err := work(context.Background(), record(sp)); !ended(err, runner.Failed) || !strings.Contains(err.Error(), "Docker didn't answer, so nothing was put back.") {
		t.Error(err)
	}
}

var plain = strings.Replace(template, ">host<", ">bridge<", 1)

// Another server's app comes back whole when its backup says how, and only
// its files do otherwise.
func TestRestoreAppElsewhere(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	whole := w.backupBy("attic", "local", "theirs", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
	w.e.Files[notesTemplate], w.e.Files[notesDef+"/app.json"] = plain, `{"version":1,"name":"notes"}`
	bare := w.backupBy("attic", "cloud", "theirs", "app:"+notesID, noon, w.notes)
	if _, err := w.r.RestoreApp(ctx, AppInput{DestinationID: "cloud", Snapshot: bare, App: notesID}); status(err) != http.StatusConflict {
		t.Errorf("one that can't be made again: %v", err)
	}
	folder := filepath.Join(w.tmp, "Old", "theirs")
	sp, work, err := w.r.appRun(ctx, AppInput{DestinationID: "cloud", Snapshot: bare, App: notesID, Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	if err := work(ctx, record(sp)); err != nil || w.read(filepath.Join(folder, "notes", "notes.db")) != "notes" || len(w.as.stopped) != 0 || sp.JobName != "theirs" {
		t.Errorf("into a folder: %v, stopped %q, %+v", err, w.as.stopped, sp)
	}
	if sp, work, err = w.r.appRun(ctx, AppInput{DestinationID: "local", Snapshot: whole, App: notesID}); err != nil {
		t.Fatal(err)
	}
	if err := work(ctx, record(sp)); err != nil || w.read(filepath.Join(w.notes, "notes.db")) != "notes" || w.boot.put[notesTemplate] != plain {
		t.Errorf("%v, on the boot device %v", err, w.boot.put)
	}
	if len(w.as.made) != 1 || string(w.as.made[0].App) != `{"version":1,"name":"notes"}` || string(w.as.made[0].Inspect) != "[]" {
		t.Errorf("made from %+v", w.as.made)
	}
}

// An app whose template can't be put back is left as it was, files and all.
func TestRestoreAppBootFails(t *testing.T) {
	w := newWorld(t)
	snap := w.backup("local", "apps", "app:"+notesID, noon, w.notes, notesDef, notesTemplate)
	w.write(filepath.Join(w.notes, "notes.db"), "mine")
	w.boot.fail = errors.New("input/output error")
	sp, work, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: notesID})
	if err != nil {
		t.Fatal(err)
	}
	if err := work(context.Background(), record(sp)); !ended(err, runner.Failed) || w.read(filepath.Join(w.notes, "notes.db")) != "mine" || w.r.there(w.notes+aside) {
		t.Errorf("%v, %q", err, w.read(filepath.Join(w.notes, "notes.db")))
	}
}
