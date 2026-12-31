package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
)

// TestWritesFormat compares what a backup of the settings, a container and a
// folder gives restic with the same three in the sample of the format, which
// a script made.
func TestWritesFormat(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	ctx, tmp := context.Background(), t.TempDir()
	if out, err := exec.Command("tar", "-xf", "../../contract/sample.tar", "-C", tmp).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	key := filepath.Join(tmp, "key")
	if err := os.WriteFile(key, []byte("2345 6789 ABCD EFGH JKLM NPQR STUV WXYZ\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sample := restic.Repo{Dir: filepath.Join(tmp, "sample"), PasswordFile: key}
	e := restic.New(restic.Settings{Bin: bin, CacheDir: filepath.Join(tmp, "cache"), TempDir: tmp})
	all, err := e.Snapshots(ctx, sample, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := time.Date(2026, 1, 11, 3, 0, 0, 0, time.UTC)
	want := shapes(t, slices.DeleteFunc(all, func(s restic.Snapshot) bool { return s.Host != "tower-m3xe" || !s.Time.Equal(last) }), "/mnt/user/Documents")
	if len(want) != 3 {
		t.Fatalf("the sample has %q", want)
	}

	b := up(t, t.TempDir(), false, time.Millisecond)
	start := "/var/lib/docker/unraid-autostart"
	for p, text := range map[string]string{start: "plex\n", "/etc/libvirt/qemu/win.xml": "<domain/>"} {
		if err := os.MkdirAll(filepath.Dir(b.host.Path(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(b.host.Path(p), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var made struct{ ID string }
	if code := b.call("POST", "/backups", `{"name":"Nightly","settings":true,"apps":[{"id":"container:plex","mode":"stop","skip":["/mnt/cache/transcode"]}],"folders":["/mnt/user/documents"],"destination_id":"usb-disk"}`, &made); code != 201 {
		t.Fatalf("a backup: %d", code)
	}
	if r := b.ended(b.backup(made.ID).ID); r.State != "done" {
		t.Fatalf("%+v", r)
	}
	repo := restic.Repo{Dir: "/mnt/disks/Elements/backups", PasswordFile: b.host.Path("/boot/config/plugins/unrest/secrets/destinations/usb-disk/key")}
	snaps, err := b.host.Restic.Snapshots(ctx, repo, []string{jobs.BackupTag(made.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if got := shapes(t, snaps, "/mnt/user/documents"); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("it writes\n%q, and the format has\n%q", got, want)
	}

	const file = "/var/lib/unrest/apps/plex/"
	i := slices.IndexFunc(all, func(s restic.Snapshot) bool {
		return s.Time.Equal(last) && slices.Contains(s.Tags, "app:container:plex")
	})
	for _, name := range []string{"app.json", "inspect.json"} {
		var theirs bytes.Buffer
		if err := e.Dump(ctx, sample, all[i].ID, file+name, &theirs, ""); err != nil {
			t.Fatal(err)
		}
		ours, err := os.ReadFile(b.host.Path(file + name))
		if err != nil {
			t.Fatal(err)
		}
		var x, y any
		if err := json.Unmarshal(theirs.Bytes(), &x); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(ours, &y); err != nil {
			t.Fatal(err)
		}
		if name == "app.json" {
			lacks(t, "app.json", x, y)
		} else if l, ok := y.([]any); !ok || len(l) != 1 {
			t.Errorf("inspect.json %s", ours)
		}
	}
}

var (
	hostID   = regexp.MustCompile(`^[a-z0-9-]+-[a-z2-7]{4}$`)
	backupID = regexp.MustCompile(`^backup:[a-z0-9-]+-[a-z2-7]{4}$`)
)

// shapes are the snapshots of one run, by source tag, with their paths, docs
// being the folder's.
func shapes(t *testing.T, snaps []restic.Snapshot, docs string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, s := range snaps {
		if !hostID.MatchString(s.Host) || !s.Time.Equal(snaps[0].Time) || !s.Time.Equal(s.Time.Truncate(time.Second)) {
			t.Errorf("host %s, time %s, and %s", s.Host, s.Time, snaps[0].Time)
		}
		var source []string
		ids := 0
		for _, tag := range s.Tags {
			switch {
			case backupID.MatchString(tag):
				ids++
			case tag == "folder:"+jobs.FolderKey(docs):
				source = append(source, "folder")
			default:
				source = append(source, tag)
			}
		}
		if ids != 1 {
			t.Errorf("tags %q", s.Tags)
		}
		var paths []string
		for _, p := range s.Paths {
			if p == docs {
				p = "the folder"
			}
			paths = append(paths, p)
		}
		slices.Sort(source)
		slices.Sort(paths)
		out[strings.Join(source, " ")] = paths
	}
	return out
}

// lacks fails for each field of want that got doesn't have as the same type.
func lacks(t *testing.T, at string, want, got any) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, _ := got.(map[string]any)
		for k, v := range w {
			if x, ok := g[k]; ok {
				lacks(t, at+"."+k, v, x)
			} else if k != "icon" && k != "webui" {
				t.Errorf("%s has no %s", at, k)
			}
		}
	case []any:
		g, _ := got.([]any)
		if len(g) == 0 {
			t.Errorf("%s is %v", at, got)
			return
		}
		for _, x := range g {
			lacks(t, at+"[]", w[0], x)
		}
	case string:
		if _, ok := got.(string); !ok || (at == "app.json.os" || at == "app.json.kind" || at == "app.json.name" || at == "app.json.template") && got != want {
			t.Errorf("%s is %v, not %v", at, got, want)
		}
	case bool:
		if _, ok := got.(bool); !ok {
			t.Errorf("%s is %v", at, got)
		}
	case float64:
		if _, ok := got.(float64); !ok || at == "app.json.version" && got != want {
			t.Errorf("%s is %v, not %v", at, got, want)
		}
	}
}
