package restore

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
)

// Links an app or a user of a share can put where a restore writes as root,
// at, above and below the folder put back, lead it nowhere.
func TestResticPlantedLinks(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	ctx := context.Background()
	w := newWorld(t)
	tmp, err := filepath.EvalSymlinks(w.tmp)
	if err != nil {
		t.Fatal(err)
	}
	share := filepath.Join(tmp, "user", "docs")
	papers := filepath.Join(share, "work", "papers")
	e := restic.New(restic.Settings{Bin: bin, CacheDir: filepath.Join(tmp, "cache"), TempDir: tmp})
	repo := restic.Repo{Dir: filepath.Join(tmp, "repo"), PasswordFile: filepath.Join(tmp, "key")}
	w.write(repo.PasswordFile, "correct horse")
	places := []string{"user/other", "boot/config", "etc"}
	lay := func() {
		for _, d := range append([]string{"user/docs"}, places...) {
			if err := os.RemoveAll(filepath.Join(tmp, d)); err != nil {
				t.Fatal(err)
			}
		}
		w.write(filepath.Join(papers, "sub", "go"), "theirs")
		w.write(filepath.Join(papers, "a.txt"), "a")
		for _, d := range places {
			w.write(filepath.Join(tmp, d, "go"), "the server's")
		}
	}
	lay()
	if _, err := e.Init(ctx, repo); err != nil {
		t.Fatal(err)
	}
	s, err := e.Backup(ctx, repo, []string{papers}, restic.BackupOptions{Tags: []string{jobs.BackupTag("m"), "folder:x"}, Host: server, Time: noon}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.ds.repos, w.fs.tmp, w.rs.e, w.r.o.Restic = map[string]restic.Repo{"local": repo}, tmp, e, e
	for _, c := range []struct {
		name string
		// link is what is planted in the share, and to where it leads.
		link, to, existing string
		status             int
	}{
		{"to another share, itself", "work/papers", "user/other", Replace, http.StatusConflict},
		{"to the boot device, itself", "work/papers", "boot/config", Replace, http.StatusConflict},
		{"outside, itself", "work/papers", "etc", KeepBoth, http.StatusConflict},
		{"to another share, above", "work", "user/other", KeepBoth, http.StatusConflict},
		{"to the boot device, above", "work", "boot/config", Replace, http.StatusConflict},
		{"outside, above", "work", "etc", Skip, http.StatusConflict},
		{"to another share, below", "work/papers/sub", "user/other", Replace, 0},
		{"to the boot device, below", "work/papers/sub", "boot/config", KeepBoth, 0},
		{"outside, below", "work/papers/sub", "etc", Skip, 0},
		{"a file, below", "work/papers/sub/go", "etc/go", Replace, 0},
		{"a file kept, below", "work/papers/sub/go", "etc/go", KeepBoth, 0},
	} {
		lay()
		in := FilesInput{DestinationID: "local", Snapshot: s.SnapshotID, Existing: c.existing, Paths: []string{papers}}
		sp, work, err := w.r.files(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(share, c.link)
		if err := errors.Join(os.RemoveAll(link), os.Symlink(filepath.Join(tmp, c.to), link)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.r.files(ctx, in); status(err) != c.status {
			t.Errorf("%s: %v", c.name, err)
		}
		// This one was let through before there was a link.
		h := record(sp)
		if err := work(ctx, h); (c.status != 0) != ended(err, runner.Failed) {
			t.Errorf("%s, planted since: %v %q", c.name, err, h.log)
		}
		for _, d := range places {
			left, _ := os.ReadDir(filepath.Join(tmp, d))
			if got := w.read(filepath.Join(tmp, d, "go")); got != "the server's" || len(left) != 1 {
				t.Errorf("%s: %s holds %v, go is %q", c.name, d, left, got)
			}
		}
		if got := w.read(filepath.Join(papers, "sub", "go")); c.status == 0 && c.existing != Skip && got != "theirs" {
			t.Errorf("%s: put back %q", c.name, got)
		}
		if _, err := os.Readlink(link + " (before restore)"); c.status == 0 && c.existing == KeepBoth && err != nil {
			t.Errorf("%s: the link wasn't kept: %v", c.name, err)
		}
	}
}
