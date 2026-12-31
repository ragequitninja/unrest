package restore

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/restic"
)

const sampleKey = "2345 6789 ABCD EFGH JKLM NPQR STUV WXYZ"

// TestReadsFormat reads the sample repository of the format, which restic and
// a script made, as tower-m3xe would.
func TestReadsFormat(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	w := newWorld(t)
	if out, err := exec.Command("tar", "-xf", "../../contract/sample.tar", "-C", w.tmp).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	key := filepath.Join(w.tmp, "sample.key")
	w.write(key, sampleKey+"\n")
	e := restic.New(restic.Settings{Bin: bin, CacheDir: filepath.Join(w.tmp, "cache"), TempDir: w.tmp})
	w.ds.list, w.ds.repos = w.ds.list[1:2], map[string]restic.Repo{"local": {Dir: filepath.Join(w.tmp, "sample"), PasswordFile: key}}
	w.js.backups = nil
	w.rs.e, w.r.o.Restic, w.r.o.Server = e, e, "tower-m3xe"
	ctx := context.Background()

	w.fs.tmp = "/mnt"
	srcs, err := w.r.Sources(ctx)
	w.fs.tmp = w.tmp
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, s := range srcs {
		k := fmt.Sprintf("%s %s in place %v", s.Kind, s.Name, s.InPlace)
		for _, h := range s.Holders {
			got[k] = append(got[k], fmt.Sprintf("%s of %s, here %v", h.BackupID, h.Host, h.ThisServer))
		}
	}
	want := map[string][]string{
		"settings settings in place true":          {"nightly-k7qd of tower-m3xe, here true"},
		"system system in place false":             {"home of cellar, here false"},
		"app container:plex in place true":         {"nightly-k7qd of tower-m3xe, here true"},
		"app paperless in place true":              {"nightly-b6wz of attic-p5rn, here false"},
		"folder /mnt/user/Documents in place true": {"nightly-k7qd of tower-m3xe, here true", "nightly-b6wz of attic-p5rn, here false"},
		"folder /mnt/cache/projects in place true": {"projects-x2fm of tower-m3xe, here true"},
		"folder /srv/photos in place false":        {"home of cellar, here false"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sources\n%q, want\n%q", got, want)
	}

	day := time.Date(2026, 1, 11, 3, 0, 0, 0, time.UTC)
	dates, err := w.r.Dates(ctx, "local", "nightly-k7qd", "folder:cc26e6c4c085f0cb", "tower-m3xe")
	if err != nil || len(dates) != 2 || !dates[0].Time.Equal(day) || !dates[1].Time.Equal(day.AddDate(0, 0, -1)) {
		t.Fatalf("%+v %v", dates, err)
	}
	folder := filepath.Join(w.tmp, "back")
	sp, work, err := w.r.files(ctx, FilesInput{DestinationID: "local", Snapshot: dates[1].ID, Existing: Skip, Paths: []string{"/mnt/user/Documents"}, Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	if err := work(ctx, record(sp)); err != nil || !w.r.there(filepath.Join(folder, "Documents", "old.txt")) || w.r.there(filepath.Join(folder, "Documents", "letters", "landlord.txt")) {
		t.Errorf("10 January: %v", err)
	}

	set, err := w.r.Dates(ctx, "local", "nightly-k7qd", "unraid:settings", "tower-m3xe")
	if err != nil || len(set) != 2 {
		t.Fatalf("settings %+v %v", set, err)
	}
	if parts, err := w.r.SettingsParts(ctx, "local", set[0].ID); err != nil || len(parts) == 0 {
		t.Errorf("parts %+v %v", parts, err)
	}
	d, err := w.r.BootDevice(ctx, "local", set[0].ID, false)
	var zip bytes.Buffer
	if err == nil {
		err = d.Write(&zip)
	}
	if err != nil || !bytes.HasPrefix(zip.Bytes(), []byte("PK")) || bytes.Contains(zip.Bytes(), []byte("super.dat")) {
		t.Errorf("the boot device: %v, %d bytes", err, zip.Len())
	}

	theirs, err := w.r.Dates(ctx, "local", "home", "system", "cellar")
	if err != nil || len(theirs) != 2 {
		t.Fatalf("another system's settings %+v %v", theirs, err)
	}
	if _, err := w.r.RestoreSettings(ctx, SettingsInput{DestinationID: "local", Snapshot: theirs[0].ID, Paths: []string{"/srv/system"}}); status(err) != http.StatusConflict {
		t.Errorf("another system's settings in place: %v", err)
	}
	if sp, work, err = w.r.settings(ctx, SettingsInput{DestinationID: "local", Snapshot: theirs[0].ID, Folder: filepath.Join(w.tmp, "cellar")}); err != nil {
		t.Fatal(err)
	}
	if err := work(ctx, record(sp)); err != nil || !w.r.there(filepath.Join(w.tmp, "cellar", "srv", "system")) {
		t.Errorf("into a folder: %v", err)
	}

	// The stack is another server's, so the owner is asked before it is made.
	stack, err := w.r.Dates(ctx, "local", "nightly-b6wz", "app:paperless", "attic-p5rn")
	if err != nil || len(stack) != 2 {
		t.Fatalf("stack %+v %v", stack, err)
	}
	snap, err := w.r.find(ctx, "local", stack[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	def, err := w.r.definition(ctx, snap, "paperless", []string{"/boot/config/plugins/compose.manager/projects/paperless"})
	if err != nil || len(def.Boot) == 0 || !bytes.Contains(def.App, []byte(`"compose"`)) {
		t.Errorf("%+v %v", def, err)
	}
}
