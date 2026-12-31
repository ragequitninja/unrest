package folders

import (
	"os"
	"strings"
	"testing"

	"github.com/ragequitninja/unrest/internal/refuse"
)

type seams struct{}

func (seams) BackupFolders(id string) []string {
	if id == "docs" {
		return []string{"/mnt/user/Documents"}
	}
	return nil
}

func (seams) DestinationFolders() []string { return []string{"/mnt/disks/wd/backups"} }

func (seams) Never() []string {
	return []string{"/mnt/cache/docker/docker.img", "/mnt/cache/docker/data", "/var/lib/docker"}
}

func (seams) StateFolders() []AppFolder {
	return []AppFolder{{"/mnt/user/appdata/jellyfin", "jellyfin"}, {"/mnt/cache/appdata/paperless", "paperless"}}
}

func withSeams(h *host) *host {
	h.f.Backups, h.f.Destinations, h.f.Apps = seams{}, seams{}, seams{}
	h.f.Own = []string{"/mnt/cache/system/plugin"}
	return h
}

func TestList(t *testing.T) {
	h := withSeams(newHost(t))
	for _, c := range []struct {
		path    string
		purpose Purpose
		backup  string
		self    Reason
		want    string
	}{
		{"/mnt", ForBackup, "", ChooseDeeper, "appdata:app_data Documents media Photos Cache pool:choose_deeper Tank pool:choose_deeper Array disk 1:choose_deeper Array disk 10:choose_deeper WD Elements 25A3 22 TB:choose_deeper nas_films:remote"},
		{"/mnt/user", ForBackup, "", ChooseDeeper, "appdata:app_data Documents media Photos"},
		{"/mnt/cache", ForBackup, "", ChooseDeeper, "appdata:app_data docker Photos:part_of_share"},
		{"/mnt/cache/docker", ForBackup, "", "", "data:system_data"},
		{"/mnt/user/Documents", ForBackup, "", "", "Taxes"},
		{"/mnt/user/Documents", ForBackup, "docs", InBackup, "Taxes:in_backup"},
		{"/mnt/user/media", ForBackup, "", "", "films"},
		{"/mnt/tank/media", ForBackup, "", "", "films"},
		{"/mnt/user/Photos", ForBackup, "", "", "2024 remote:remote"},
		{"/mnt/remotes/nas_films", ForBackup, "", Remote, "a:remote"},
		{"/mnt/disks/wd", ForRestore, "", ChooseDeeper, "backups:holds_backups old-laptop"},
		{"/mnt/user/Documents", ForRestore, "docs", "", "Taxes"},
		{"/mnt/user/Documents", ForData, "", NotOnDisk, "Taxes:not_on_disk"},
		{"/mnt/cache", ForData, "", ChooseDeeper, "appdata docker Photos"},
	} {
		l, err := h.f.List(c.path, c.purpose, c.backup)
		if err != nil {
			t.Fatalf("%s: %v", c.path, err)
		}
		var got []string
		for _, x := range l.Folders {
			g := x.Name
			if x.Reason != "" {
				g += ":" + string(x.Reason)
			}
			if (x.Reason != "") != (x.Text != "") {
				t.Errorf("%s: %+v", x.Path, x)
			}
			got = append(got, g)
		}
		if strings.Join(got, " ") != c.want || l.Reason != c.self || l.Path != c.path {
			t.Errorf("%s for %s: %s, %q", c.path, c.purpose, l.Reason, got)
		}
	}
	for _, c := range []struct {
		path   string
		status int
	}{
		{"mnt/user/Photos", 400}, {"/mnt/user/Photos/../Documents", 400}, {"/etc", 400}, {"/mnt/user0/Photos", 400},
		{"/mnt/user/Nothing", 404}, {"/mnt/user/Photos/a.jpg", 404}, {"/mnt/disks/stick", 409}, {"/mnt/gone/x", 409},
	} {
		if _, err := h.f.List(c.path, ForBackup, ""); refuse.Problem(err).Status != c.status {
			t.Errorf("%s: %v, want %d", c.path, err, c.status)
		}
	}
	h.stop()
	if _, err := h.f.List("/mnt/user/Photos", ForBackup, ""); refuse.Problem(err).Status != 409 {
		t.Errorf("the array stopped: %v", err)
	}
}

func TestMake(t *testing.T) {
	h := withSeams(newHost(t))
	f, err := h.f.Make("/mnt/user/Documents/Restored")
	if err != nil || f.Name != "Restored" || f.Path != "/mnt/user/Documents/Restored" || !f.Pickable {
		t.Fatalf("%+v %v", f, err)
	}
	if fi, err := os.Stat(h.fake.Path(f.Path)); err != nil || !fi.IsDir() {
		t.Fatal(err)
	}
	if f, err := h.f.Make("/mnt/disks/wd/backups/inside"); err != nil || f.Reason != HoldsBackups {
		t.Errorf("%+v %v", f, err)
	}
	for p, status := range map[string]int{
		"/mnt/user/Documents/Restored": 409,
		"/srv/new":                     400,
		"/mnt/user/Fresh":              400,
		"/mnt/cache/Fresh":             400,
		"/mnt/disk1/Fresh":             400,
		"/mnt/user/Documents/x/y":      404,
		"/mnt/user/Documents/a:b":      400,
		"/mnt/user/Documents/CON.txt":  400,
		"/mnt/user/Documents/.hidden":  400,
		"/mnt/user/Documents/trail.":   400,
		"/mnt/user/Documents/tab\tx":   400,
		"/mnt/disks/stick/new":         409,
	} {
		if _, err := h.f.Make(p); refuse.Problem(err).Status != status {
			t.Errorf("%s: %v, want %d", p, err, status)
		}
	}
}

func TestRefused(t *testing.T) {
	h := withSeams(newHost(t))
	h.mkdir("mnt/cache/system")
	h.mkdir("mnt/user/system")
	for _, c := range []struct {
		p                     string
		backup, restore, data bool
	}{
		{"/mnt/user/Documents", true, true, false},
		{"/mnt/cache/system", true, true, true},
		{"/mnt/cache/fresh/x", true, false, false},
		{"/mnt/user/fresh", true, false, false},
		{"/mnt/user/Documents/fresh/x", true, true, false},
		{"/mnt/cache/Photos/fresh/x", true, true, true},
		{"/mnt/disks/wd/fresh", true, true, true},
		{"/mnt/remotes/nas_films/a", true, false, false},
		{"/mnt/cache/system/plugin", false, false, true},
		{"/mnt/cache/docker/data", false, false, false},
		{"/etc", false, false, false},
		{"/mnt/user/../../etc", false, false, false},
		{"/mnt/cache", false, false, false},
		{"/mnt/disks/wd/backups/data", false, false, false},
	} {
		for what, got := range map[string][2]any{
			"backup": {h.f.Allowed(c.p), c.backup}, "restore": {h.f.Target(c.p), c.restore}, "data": {h.f.DataFolder(c.p), c.data},
		} {
			if err, _ := got[0].(error); (err == nil) != got[1].(bool) {
				t.Errorf("%s for %s: %v", c.p, what, err)
			}
		}
	}
	for p, want := range map[string]string{
		"/mnt/user/Documents": "/mnt/user", "/mnt/user/Documents/a": "/mnt/user/Documents", "/mnt/cache/x": "/mnt/cache",
		"/var/lib/docker/volumes/db/_data": "/var/lib/docker/volumes", "/mnt": "", "/mnt/cache": "", "/etc/passwd": "",
	} {
		if root, _ := h.f.Root(p); root != want {
			t.Errorf("%s is in %q", p, root)
		}
	}
}
