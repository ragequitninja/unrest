package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
)

// relink puts a link to to in place of the folder at p, which goes to moved.
func relink(t *testing.T, p, moved, to string) {
	t.Helper()
	if err := errors.Join(os.Rename(p, moved), os.Symlink(to, p)); err != nil {
		t.Fatal(err)
	}
}

// A chosen folder that has become a link is read where it leads when that is
// allowed. Any other is left out and told of, and its older backups stay
// however long it takes.
func TestResticLinks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a folder is shown in place of a link on Linux only")
	}
	w, exec := realWorld(t)
	docs, photos, letters := filepath.Join(w.user, "Documents"), filepath.Join(w.user, "Photos"), filepath.Join(w.user, "Letters")
	for p, text := range map[string]string{docs + "/tax.pdf": "receipts", photos + "/cat.jpg": "a cat", letters + "/dear.txt": "dear owner", w.notes + "/notes.db": "notes"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	w.docker.paths = []string{w.notes}
	in := w.folders(docs, photos, letters)
	in.Apps = &[]jobs.App{{ID: notesID, Mode: jobs.ModeStop}}
	disk := w.disk("USB disk", "usb")
	id := w.backup("Files", disk, in)
	w.start()
	run := func() Details {
		runs, err := w.r.RunBackups([]string{id}, true)
		if err != nil {
			t.Fatal(err)
		}
		w.r.settle()
		return w.details(runs[0].ID)
	}
	if d := run(); d.State != Done {
		t.Fatalf("%s %q %+v", d.State, d.Detail, d.Log)
	}

	pool, outside := filepath.Join(w.tmp, "mnt", "pool"), filepath.Join(w.tmp, "etc")
	if err := errors.Join(os.Mkdir(pool, 0o755), os.Mkdir(outside, 0o755)); err != nil {
		t.Fatal(err)
	}
	relink(t, docs, pool+"/Documents", pool+"/Documents")
	relink(t, photos, outside+"/Photos", outside+"/Photos")
	relink(t, letters, pool+"/Letters", pool+"/gone")
	relink(t, w.notes, outside+"/notes", outside+"/notes")
	w.st.reads[docs] = folders.Reading{Behind: pool + "/Documents"}
	if err := os.WriteFile(pool+"/Documents/new.txt", []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	stops := len(w.docker.Calls())
	// Past every date the keep rule holds.
	w.skip(24 * time.Hour)
	d := run()
	if got := strings.Join(states(d.Steps), " "); d.State != Warnings || got != "skipped done skipped skipped" {
		t.Errorf("%s: %s, %+v", d.State, got, d.Log)
	}
	for _, want := range []string{
		"mnt › user › Photos was left out: ", "mnt › user › Photos is a link to somewhere no backup reads. Its older backups are kept.",
		"mnt › user › Letters is a link that leads to nothing. Its older backups are kept.",
		"mnt › user › appdata › notes is a link to somewhere no backup reads.",
	} {
		if !strings.Contains(strings.ReplaceAll(d.Detail, "user ›", "mnt › user ›"), want) && !strings.Contains(d.Detail, strings.ReplaceAll(want, "mnt › ", "")) {
			t.Errorf("%q isn't in %q", want, d.Detail)
		}
	}
	if len(w.docker.Calls()) != stops {
		t.Errorf("the app was stopped for nothing: %q", w.docker.Calls())
	}

	repo := w.repo(disk)
	snaps, err := exec.Snapshots(context.Background(), repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	held := map[string][]restic.Snapshot{}
	for _, s := range snaps {
		held[s.Paths[0]] = append(held[s.Paths[0]], s)
	}
	if len(held[photos]) != 1 || len(held[letters]) != 1 || len(held[w.notes]) != 1 || len(held[docs]) != 2 {
		t.Fatalf("%+v", held)
	}
	last := held[docs][0]
	if held[docs][1].Time.After(last.Time) {
		last = held[docs][1]
	}
	for name, want := range map[string]string{"tax.pdf": "receipts", "new.txt": "new"} {
		var b bytes.Buffer
		if err := exec.Dump(context.Background(), repo, last.ID, filepath.Join(docs, name), &b, ""); err != nil || b.String() != want {
			t.Errorf("%s: %q %v", name, b.String(), err)
		}
	}
	for range 3 {
		w.skip(500 * 24 * time.Hour)
		run()
	}
	snaps, err = exec.Snapshots(context.Background(), repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	left := map[string]int{}
	for _, s := range snaps {
		left[s.Paths[0]]++
	}
	if left[photos] != 1 || left[letters] != 1 || left[w.notes] != 1 || left[docs] == 0 {
		t.Errorf("years later %v", left)
	}
}

// A link inside a folder that is read too is stored as a link, and told of.
func TestResticLinkInside(t *testing.T) {
	w, _ := realWorld(t)
	data := filepath.Join(w.notes, "data")
	to := filepath.Join(w.tmp, "mnt", "pool", "data")
	if err := errors.Join(os.MkdirAll(to, 0o755), os.WriteFile(w.notes+"/notes.db", []byte("notes"), 0o600), os.Symlink(to, data)); err != nil {
		t.Fatal(err)
	}
	w.docker.paths = []string{w.notes, data}
	w.st.reads[data] = folders.Reading{Behind: to}
	id := w.backup("Notes", w.disk("USB disk", "usb"), w.app())
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	d := w.details(runs[0].ID)
	want := "user › appdata › notes › data is a link inside user › appdata › notes, so what it leads to isn't backed up. Choose the folder it leads to as well."
	if d.State != Warnings || d.Detail != want || d.FilesNew != 1 {
		t.Errorf("%s %q, %d files, %+v", d.State, d.Detail, d.FilesNew, d.Log)
	}
}

// The settings are read behind a link too, and what can't be is named.
func TestSettingsLinks(t *testing.T) {
	w := newWorld(t)
	w.r.Host = folders.System{}
	bk := &backing{r: w.r}
	dir, vms, file := filepath.Join(w.tmp, "boot"), filepath.Join(w.tmp, "vms"), filepath.Join(w.tmp, "autostart")
	if err := errors.Join(os.Mkdir(dir, 0o755), os.Symlink(w.user, vms), os.Symlink(filepath.Join(w.tmp, "gone"), file)); err != nil {
		t.Fatal(err)
	}
	paths, behind, broken := bk.settled([]string{dir, vms, file})
	real, _ := filepath.EvalSymlinks(w.user)
	if len(paths) != 2 || paths[0] != dir || paths[1] != vms || len(behind) != 1 || behind[vms] != real {
		t.Errorf("%q %q", paths, behind)
	}
	if len(broken) != 1 || !strings.HasPrefix(broken[0], file+" wasn't backed up") {
		t.Errorf("%q", broken)
	}
}

// A destination's folder that is gone isn't made again: its backups would look
// lost, and new ones start from nothing.
func TestResticDestinationGone(t *testing.T) {
	w, _ := realWorld(t)
	docs := filepath.Join(w.user, "Documents")
	if err := os.WriteFile(docs+"/tax.pdf", []byte("receipts"), 0o600); err != nil {
		t.Fatal(err)
	}
	disk := w.disk("USB disk", "usb")
	id := w.backup("Files", disk, w.folders(docs))
	w.start()
	dir := w.repo(disk).Dir
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	if d := w.details(runs[0].ID); d.State == Done || !strings.Contains(d.Detail, "the backups that were there are gone") {
		t.Errorf("%s %q", d.State, d.Detail)
	}
	task, err := w.ds.TestSaved(disk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := task(context.Background(), func(int, string) {}); err == nil {
		t.Error("testing it found nothing wrong")
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Error("its folder was made again")
	}
}
