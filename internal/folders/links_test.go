package folders

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ragequitninja/unrest/internal/refuse"
)

func (h *host) link(to, at string) {
	h.t.Helper()
	if err := os.Symlink(to, h.fake.Path(at)); err != nil {
		h.t.Fatal(err)
	}
}

// withLinks adds links of every kind an owner, or an app, can leave in a
// share.
func withLinks(h *host) *host {
	h.mkdir("mnt/tank/moved/deep")
	h.mkdir("etc/ssh")
	h.write("mnt/tank/moved/a.txt", 3)
	h.link("/mnt/tank/moved", "/mnt/user/Documents/moved")
	h.link("moved", "/mnt/user/Documents/again")
	h.link("../media/films", "/mnt/user/Documents/films")
	h.link("/mnt/user/Photos/2024", "/mnt/user/Documents/album")
	h.link("round2", "/mnt/user/Documents/round")
	h.link("round", "/mnt/user/Documents/round2")
	h.link("/mnt/tank/nothing", "/mnt/user/Documents/dangling")
	h.link("/mnt/disks/stick/x", "/mnt/user/Documents/away")
	h.link("/etc", "/mnt/user/Documents/out")
	h.link("../../../etc/ssh", "/mnt/user/Documents/out2")
	h.link("/mnt/disks/wd/backups", "/mnt/user/Documents/store")
	h.link("/mnt/user/Documents/a.txt", "/mnt/user/Documents/file")
	h.write("mnt/user/Documents/a.txt", 1)
	return h
}

func TestFollow(t *testing.T) {
	h := withLinks(newHost(t))
	for p, want := range map[string]real{
		"/mnt/user/Documents":            {path: "/mnt/user/Documents", there: true},
		"/mnt/user/Documents/no/such":    {path: "/mnt/user/Documents/no/such"},
		"/mnt/user/media":                {path: "/mnt/tank/media", self: true, there: true},
		"/mnt/user/media/films":          {path: "/mnt/tank/media/films", there: true},
		"/mnt/user/media/none":           {path: "/mnt/tank/media/none"},
		"/mnt/user/Documents/moved":      {path: "/mnt/tank/moved", self: true, linked: true, there: true},
		"/mnt/user/Documents/moved/deep": {path: "/mnt/tank/moved/deep", linked: true, there: true},
		"/mnt/user/Documents/again":      {path: "/mnt/tank/moved", self: true, linked: true, there: true},
		"/mnt/user/Documents/films":      {path: "/mnt/tank/media/films", self: true, linked: true, there: true},
		"/mnt/user/Documents/dangling":   {path: "/mnt/tank/nothing", self: true, linked: true},
		"/mnt/user/Documents/out2":       {path: "/etc/ssh", self: true, linked: true, there: true},
		"/mnt":                           {path: "/mnt", there: true},
		"/":                              {path: "/", there: true},
	} {
		if got := h.f.follow(p); got != want {
			t.Errorf("%s: %+v, want %+v", p, got, want)
		}
	}
	if got := h.f.follow("/mnt/user/Documents/round/x"); got.err == nil || got.there {
		t.Errorf("a loop: %+v", got)
	}
}

// Behind is set for every link a backup may read through, and for no other.
func TestReadingLinks(t *testing.T) {
	h := withSeams(withLinks(newHost(t)))
	for p, want := range map[string]Reading{
		"/mnt/user/Documents/moved":      {Behind: "/mnt/tank/moved"},
		"/mnt/user/Documents/moved/deep": {},
		"/mnt/user/Documents/again":      {Behind: "/mnt/tank/moved"},
		"/mnt/user/Documents/films":      {Behind: "/mnt/tank/media/films"},
		"/mnt/user/Documents/album":      {Behind: "/mnt/user/Photos/2024", Fuse: true},
		"/mnt/user/Documents/dangling":   {},
		"/mnt/user/Documents/away":       {},
		"/mnt/user/Documents/out":        {},
		"/mnt/user/Documents":            {Fuse: true},
	} {
		if got := h.f.Reading(p); got != want {
			t.Errorf("%s: %+v, want %+v", p, got, want)
		}
	}
	// The disk is gone, and an empty folder is where it was.
	h.mkdir("mnt/disks/stick/x")
	if got := h.f.Reading("/mnt/user/Documents/away"); got.Behind != "" {
		t.Errorf("a disk that isn't mounted: %+v", got)
	}
}

func TestAllowedLinks(t *testing.T) {
	h := withSeams(withLinks(newHost(t)))
	h.mkdir("mnt/disks/stick/x")
	for p, want := range map[string]string{
		"/mnt/user/Documents/moved":      "",
		"/mnt/user/Documents/moved/deep": "",
		"/mnt/user/Documents/again":      "",
		"/mnt/user/media":                "",
		"/mnt/user/Documents/gone":       "",
		"/mnt/user/appdata/paperless":    "",
		"/mnt/user/Documents/round":      "Documents/round is a link that leads back to itself, so there is nothing in it to read. Remove the link and put the folder back, or take it out of the backup.",
		"/mnt/user/Documents/dangling":   "Documents/dangling is a link to Tank pool › nothing, which isn't there any more. Put that folder back, or take this one out of the backup.",
		"/mnt/user/Documents/away":       "Documents/away is a link to stick › x, which isn't there now because its disk isn't mounted. Mount the disk, or take the folder out of the backup.",
		"/mnt/user/Documents/out":        "Documents/out is a link to /etc now, which isn't in a share, a pool or a disk. Put the folder itself back, or take it out of the backup.",
		"/mnt/user/Documents/out/ssh":    "Documents/out/ssh is reached by a link to /etc/ssh now, which isn't in a share, a pool or a disk. Put the folder itself back, or take it out of the backup.",
		"/mnt/user/Documents/store":      "Documents/store can't be backed up. Backups are stored here. Take it out of the backup, or choose another folder.",
		"/mnt/user/Documents/a.txt":      "Documents/a.txt is a file. Choose the folder it is in.",
		"/mnt/user/Documents/file":       "Documents/file is a file. Choose the folder it is in.",
		"/mnt/cache/docker/data":         "Cache pool › docker/data can't be backed up. This is the system's own data. Take it out of the backup, or choose another folder.",
		"/mnt/user0/Photos":              "/mnt/user0/Photos isn't in a share, a pool or a disk. Choose a folder in one.",
		"/mnt/addons/x":                  "/mnt/addons/x isn't in a share, a pool or a disk. Choose a folder in one.",
		"/mnt/rootshare/x":               "/mnt/rootshare/x isn't in a share, a pool or a disk. Choose a folder in one.",
	} {
		got := ""
		if err := h.f.Allowed(p); err != nil {
			got = refuse.Words(err)
		}
		if got != want {
			t.Errorf("%s:\n %s\nwant\n %s", p, got, want)
		}
	}
	// What an app brings can be a file, but is judged as folders are otherwise.
	for p, want := range map[string]bool{"/mnt/user/Documents/a.txt": true, "/mnt/user/Documents/file": true, "/mnt/user/Documents/store": false, "/mnt/user/Documents/out": false} {
		if err := h.f.AllowedPart(p); (err == nil) != want {
			t.Errorf("%s as a part: %v", p, err)
		}
	}
}

func TestPickable(t *testing.T) {
	h := withSeams(withLinks(newHost(t)))
	h.mkdir("mnt/user/system/libvirt")
	h.mkdir("mnt/cache/system/libvirt")
	for p, want := range map[string]string{
		"/mnt/user/Documents":         "",
		"/mnt/user/Documents/moved":   "",
		"/mnt/cache/Photos":           "",
		"/mnt/remotes/nas_films":      "",
		"/mnt/user/Photos/remote":     "",
		"/mnt/user/appdata":           "Add the containers instead",
		"/mnt/user/appdata/paperless": "Add the containers instead",
		"/mnt/cache/appdata":          "Add the containers instead",
		"/mnt/user/system":            "Docker's, the VM manager's",
		"/mnt/cache/system/other":     "Docker's, the VM manager's",
		"/mnt/user/Gone":              "There is no share Gone.",
		"/mnt/user/Gone/x":            "There is no share Gone.",
		"/mnt/user/Documents/gone":    "There is no folder Documents/gone.",
		"/mnt/disks/stick/x":          "stick isn't mounted.",
		"/mnt/cache":                  "Choose a folder in it.",
	} {
		err := h.f.Pickable(p)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(refuse.Words(err), want) {
			t.Errorf("%s: %v, want %q", p, err, want)
		}
	}
	h.file("boot/config/docker.cfg", "DOCKER_APP_CONFIG_PATH=\"/mnt/user/Documents/\"\r\n")
	if h.f.Pickable("/mnt/user/Documents") == nil || h.f.Pickable("/mnt/user/appdata") != nil {
		t.Error("appdata isn't where the owner put it")
	}
}

// Nothing is written where a link leads, or where it would be a new share.
func TestNoWriting(t *testing.T) {
	h := withSeams(withLinks(newHost(t)))
	for p, want := range map[string]string{
		"/mnt/user/Documents/moved":     "there is a link on the way",
		"/mnt/user/Documents/moved/new": "there is a link on the way",
		"/mnt/user/Documents/round":     "there is a link on the way",
		"/mnt/user/media/new":           "",
		"/mnt/user/Fresh":               "would become",
		"/mnt/user/Fresh/a/b":           "would become",
		"/mnt/tank/Fresh":               "would become",
		"/mnt/disk1/Documents/new":      "",
	} {
		err := h.f.Target(p)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(refuse.Words(err), want) {
			t.Errorf("%s: %v, want %q", p, err, want)
		}
	}
	if _, err := h.f.Make("/mnt/user/Documents/moved/new"); refuse.Problem(err).Status != 409 {
		t.Errorf("made below a link: %v", err)
	}
	if _, err := os.Lstat(h.fake.Path("/mnt/tank/moved/new")); err == nil {
		t.Error("it is there")
	}
	if f, err := h.f.Make("/mnt/user/media/new"); err != nil || f.Path != "/mnt/user/media/new" {
		t.Errorf("in an exclusive share: %+v %v", f, err)
	}
	if _, err := os.Stat(h.fake.Path("/mnt/tank/media/new")); err != nil {
		t.Error(err)
	}
}

// An empty folder where a disk or a pool should be is never taken for it.
func TestNotMounted(t *testing.T) {
	h := withSeams(withLinks(newHost(t)))
	without := func(dirs ...string) {
		h.fake.SetMounts(mountinfo(slices.DeleteFunc(slices.Clone(started), func(m mount) bool { return slices.Contains(dirs, m.dir) })))
	}
	refused := func(p string) {
		t.Helper()
		if h.f.Available(p) {
			t.Errorf("%s is said to be there", p)
		}
		if h.f.Target(p) == nil || h.f.DataFolder(p) == nil {
			t.Errorf("%s would be written to", p)
		}
		if _, err := h.f.List(p, ForBackup, ""); err == nil {
			t.Errorf("%s is listed", p)
		}
		if _, _, err := h.f.count(t.Context(), p); err == nil {
			t.Errorf("%s was measured", p)
		}
	}
	without("/mnt/disks/wd")
	refused("/mnt/disks/wd/old-laptop")
	if _, ok := h.f.PlaceAt("/mnt/disks/wd"); ok {
		t.Error("a place for a destination without its disk")
	}

	// Unassigned Devices has a file system in memory on /mnt/disks.
	ram := append(slices.Clone(started[:10]), mount{"/mnt/disks", "tmpfs", "tmpfs", "0:60", false})
	h.fake.SetMounts(mountinfo(ram))
	refused("/mnt/disks/wd/old-laptop")
	h.fake.SetMounts(mountinfo(append(ram, mount{"/mnt/disks/wd", "tmpfs", "tmpfs", "0:61", false})))
	refused("/mnt/disks/wd/old-laptop")
	if p := h.f.Places(); len(p.Devices) != 0 {
		t.Errorf("devices in memory: %+v", p.Devices)
	}

	// The exclusive share's pool failed to mount, and its folder is empty.
	without("/mnt/tank", "/mnt/tank/media")
	refused("/mnt/user/media")
	refused("/mnt/user/media/films")
	if got := h.f.Reading("/mnt/user/media"); got.Behind != "" {
		t.Errorf("read from memory: %+v", got)
	}
	if p := h.f.Places(); len(p.Shares) != 3 {
		t.Errorf("shares: %+v", p.Shares)
	}
	if err := h.f.Pickable("/mnt/user/media"); err == nil || refuse.Words(err) != "The share media is on the tank pool, which isn't mounted." {
		t.Error(err)
	}

	// The shares' own file system is gone, and /mnt/user is a folder in memory.
	without("/mnt/user")
	refused("/mnt/user/Documents")
	h.idle()
}

func TestReadOnly(t *testing.T) {
	h := withSeams(newHost(t))
	ms := slices.Clone(started)
	ms[10].readOnly = true
	h.fake.SetMounts(mountinfo(ms))
	const p = "/mnt/disks/wd/old-laptop"
	if h.f.Target(p) == nil || h.f.DataFolder(p) == nil {
		t.Error("a disk that can only be read would be written to")
	}
	if err := h.f.Pickable(p); err != nil {
		t.Error(err)
	}
}
