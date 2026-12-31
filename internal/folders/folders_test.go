package folders

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

// started is the mount table while the array is started.
var started = []mount{
	{"/boot", "vfat", "/dev/sda1", "8:1", false},
	{"/mnt/disk1", "xfs", "/dev/md1p1", "9:1", false},
	{"/mnt/disk10", "xfs", "/dev/md10p1", "9:10", false},
	{"/mnt/cache", "btrfs", "/dev/mapper/sdb1", "0:41", false},
	{"/mnt/tank", "zfs", "tank", "0:42", false},
	{"/mnt/tank/media", "zfs", "tank/media", "0:43", false},
	{"/mnt/user0", "fuse.shfs", "shfs", "0:44", false},
	{"/mnt/user", "fuse.shfs", "shfs", "0:45", false},
	{"/mnt/user/Photos/remote", "cifs", "//nas/photos", "0:48", false},
	{"/mnt/remotes/nas_films", "cifs", "//nas/films", "0:49", false},
	{"/mnt/disks/wd", "exfat", "/dev/sdc1", "8:33", false},
}

// stopped is what is left once it is stopped.
var stopped = []mount{started[0], started[10]}

func mountinfo(ms []mount) string {
	var b strings.Builder
	for i, m := range ms {
		opts := "rw"
		if m.readOnly {
			opts = "ro"
		}
		fmt.Fprintf(&b, "%d 1 %s / %s %s,noatime shared:%d - %s %s %s\n", 30+i, m.dev, strings.ReplaceAll(m.dir, " ", `\040`), opts, i, m.fstype, m.source, opts)
	}
	return b.String()
}

type arrayState struct {
	state       array.State
	unmountable []string
}

func (a *arrayState) Status() array.Status  { return array.Status{State: a.state} }
func (a *arrayState) Unmountable() []string { return a.unmountable }

type host struct {
	t     *testing.T
	fake  *Fake
	array arrayState
	f     *Folders
}

// newHost is a server with two array disks, a Btrfs cache pool and a ZFS tank
// pool, four shares, media of them exclusive to tank, and a USB disk.
func newHost(t *testing.T) *host {
	t.Helper()
	h := &host{t: t, array: arrayState{state: array.Started}, fake: &Fake{
		Root:   t.TempDir(),
		Statfs: func(string) (int64, int64, error) { return 1000, 500, nil },
	}}
	h.fake.SetMounts(mountinfo(started))
	for _, p := range []string{
		"mnt/user/Photos/2024", "mnt/user/Photos/.zfs/snapshot/s1", "mnt/user/Photos/remote",
		"mnt/user/Documents/Taxes", "mnt/user/appdata/jellyfin", "mnt/user/appdata/paperless", "mnt/user/.Trash",
		"mnt/disk1/Photos/2024", "mnt/cache/Photos", "mnt/cache/appdata/paperless", "mnt/cache/docker/data",
		"mnt/tank/media/films", "mnt/disks/wd/backups", "mnt/disks/wd/old-laptop", "mnt/remotes/nas_films/a",
		"mnt/disk10/unshared",
	} {
		h.mkdir(p)
	}
	if err := os.Symlink("../tank/media", h.fake.Path("/mnt/user/media")); err != nil {
		t.Fatal(err)
	}
	h.write("mnt/user/Photos/a.jpg", 10)
	h.write("mnt/user/Photos/2024/b.jpg", 20)
	h.write("mnt/user/Photos/.zfs/snapshot/s1/a.jpg", 100)
	h.write("mnt/user/Photos/remote/c.jpg", 1000)
	h.write("mnt/cache/docker/docker.img", 5000)
	h.write("mnt/tank/x.iso", 7)
	h.write("mnt/tank/media/films/f.mkv", 9)
	h.file("run/udev/data/b8:33", "E:ID_BUS=usb\nE:ID_VENDOR=WD\nE:ID_VENDOR_ENC=WD\\x20\\x20\\x20\\x20\nE:ID_MODEL=Elements_25A3\nE:ID_MODEL_ENC=Elements\\x2025A3\nE:ID_PART_ENTRY_DISK=8:32\n")
	h.file("sys/dev/block/8:32/size", "42968750000\n")
	f, err := New(repotest.New(t, h.fake.Path("/state")), h.fake, &h.array)
	if err != nil {
		t.Fatal(err)
	}
	h.f = f
	t.Cleanup(f.Close)
	return h
}

func (h *host) stop() {
	h.array.state = array.Stopped
	h.fake.SetMounts(mountinfo(stopped))
}

func (h *host) mkdir(rel string) {
	if err := os.MkdirAll(filepath.Join(h.fake.Root, rel), 0o755); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) file(rel, content string) {
	h.mkdir(filepath.Dir(rel))
	if err := os.WriteFile(filepath.Join(h.fake.Root, rel), []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) write(rel string, n int) { h.file(rel, strings.Repeat("x", n)) }

// idle waits for measuring to end, so nothing writes into the test's
// folder after it.
func (h *host) idle() {
	h.wait(func() bool {
		h.f.mu.Lock()
		defer h.f.mu.Unlock()
		return !h.f.busy
	})
}

func (h *host) wait(cond func() bool) {
	h.t.Helper()
	for end := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			h.t.Fatal("waited too long")
		}
	}
}

func TestPlaces(t *testing.T) {
	h := newHost(t)
	p := h.f.Places()
	names := func(l []Place) (out []string) {
		for _, x := range l {
			out = append(out, x.Name+"="+x.Label+"@"+x.Path)
		}
		return out
	}
	for _, c := range []struct {
		got  []Place
		want []string
	}{
		{p.Shares, []string{"appdata=appdata@/mnt/user/appdata", "Documents=Documents@/mnt/user/Documents", "media=media@/mnt/user/media", "Photos=Photos@/mnt/user/Photos"}},
		{p.Pools, []string{"cache=Cache pool@/mnt/cache", "tank=Tank pool@/mnt/tank"}},
		{p.Disks, []string{"disk1=Array disk 1@/mnt/disk1", "disk10=Array disk 10@/mnt/disk10"}},
		{p.Devices, []string{"wd=WD Elements 25A3 22 TB@/mnt/disks/wd"}},
	} {
		if got := names(c.got); !slices.Equal(got, c.want) {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
	if d := p.Devices[0]; !d.USB || d.FileSystem != "exfat" || d.Size != 1000 || d.Free != 500 {
		t.Errorf("disk %+v", d)
	}
	if !p.Shares[2].Exclusive || p.Shares[3].Exclusive {
		t.Errorf("exclusive: %+v", p.Shares)
	}
	h.wait(func() bool { _, _, _, ok := h.f.Size("/mnt/user/Photos"); return ok })
	h.idle()
	if p := h.f.Places(); p.Shares[3].Size != 30 || p.Shares[3].Files != 2 || p.Shares[3].Measured == nil {
		t.Errorf("measured %+v", p.Shares[3])
	}
	h.stop()
	if p := h.f.Places(); len(p.Shares)+len(p.Disks)+len(p.Pools) != 0 || len(p.Devices) != 1 {
		t.Errorf("the array stopped: %+v", p)
	}
}

func TestResolve(t *testing.T) {
	h := newHost(t)
	for _, c := range []struct {
		in, name string
		part     bool
	}{
		{"/mnt/cache/Photos/2025", "/mnt/user/Photos/2025", true},
		{"/mnt/disk1/Photos", "/mnt/user/Photos", true},
		{"/mnt/tank/media/films", "/mnt/user/media/films", false},
		{"/mnt/cache/media", "/mnt/cache/media", false},
		{"/mnt/cache/vms", "/mnt/cache/vms", false},
		{"/mnt/user/Photos/2024", "/mnt/user/Photos/2024", false},
		{"/mnt/cache", "/mnt/cache", false},
		{"/mnt/disks/wd/backups", "/mnt/disks/wd/backups", false},
		{"/srv/x/", "/srv/x", false},
	} {
		if name, part := h.f.Resolve(c.in); name != c.name || part != c.part {
			t.Errorf("%s: %s %v, want %s %v", c.in, name, part, c.name, c.part)
		}
	}
	h.stop()
	if _, part := h.f.Resolve("/mnt/cache/Photos"); part {
		t.Error("resolved while the array is stopped")
	}
}

func TestReading(t *testing.T) {
	h := newHost(t)
	for p, want := range map[string]Reading{
		"/mnt/user/Photos":      {Fuse: true},
		"/mnt/user/Photos/2024": {Fuse: true},
		"/mnt/user/media":       {Behind: "/mnt/tank/media", Exclusive: true},
		"/mnt/user/media/films": {},
		"/mnt/tank/media":       {},
		"/mnt/disks/wd":         {},
	} {
		if got := h.f.Reading(p); got != want {
			t.Errorf("%s: %+v, want %+v", p, got, want)
		}
	}
}

func TestDescribe(t *testing.T) {
	h := withSeams(newHost(t))
	for p, want := range map[string]About{
		"/mnt/user/Photos":            {Kind: "share", Label: "Photos"},
		"/mnt/user/appdata":           {Kind: "share", Label: "appdata", Apps: []string{"jellyfin", "paperless"}},
		"/mnt/user/appdata/paperless": {Kind: "folder", Label: "appdata/paperless", Apps: []string{"paperless"}},
		"/mnt/cache/Photos":           {Kind: "folder", Label: "Cache pool › Photos", PartOfShare: "Photos"},
		"/mnt/user/Gone":              {Kind: "share", Label: "Gone", Missing: true},
	} {
		if got := h.f.Describe(p); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", p, got, want)
		}
	}
	h.stop()
	if got := h.f.Describe("/mnt/user/Gone"); got.Missing {
		t.Error("said to be missing while the array is stopped")
	}
}

func TestLabel(t *testing.T) {
	h := newHost(t)
	for in, want := range map[string]string{
		"/mnt/user/Documents/Taxes": "Documents/Taxes",
		"/mnt/cache/appdata/plex":   "Cache pool › appdata/plex",
		"/mnt/disk1/Photos":         "Array disk 1 › Photos",
		"/mnt/disks/wd/backups":     "WD Elements 25A3 22 TB › backups",
		"/mnt/disks/stick":          "stick",
		"/mnt/remotes/nas/photos":   "nas › photos",
		"/boot":                     "/boot",
	} {
		if got := h.f.Label(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestWatch(t *testing.T) {
	h := newHost(t)
	was := watchEvery
	watchEvery = 5 * time.Millisecond
	got := make(chan Event, 4)
	h.f.On = func(ev Event) { got <- ev }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { h.f.Watch(ctx); close(done) }()
	defer func() { cancel(); <-done; watchEvery = was }()
	time.Sleep(20 * time.Millisecond)
	h.fake.SetMounts(mountinfo(started[:10]))
	if ev := <-got; ev.Kind != Unmounted || !slices.Equal(ev.Paths, []string{"/mnt/disks/wd"}) {
		t.Errorf("%+v", ev)
	}
	h.fake.SetMounts(mountinfo(started))
	if ev := <-got; ev.Kind != Mounted || !slices.Equal(ev.Paths, []string{"/mnt/disks/wd"}) {
		t.Errorf("%+v", ev)
	}
}

func TestDiskSize(t *testing.T) {
	for n, want := range map[int64]string{22e12: "22 TB", 4000787030016: "4 TB", 1.5e12: "1.5 TB", 500107862016: "500 GB", 64e9: "64 GB"} {
		if got := diskSize(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

// A share is there without a disk that couldn't be mounted, or a pool that is
// missing, and it is said which.
func TestWithout(t *testing.T) {
	h := newHost(t)
	photos, media := "/mnt/user/Photos", "/mnt/user/media"
	if got := h.f.Pools(photos); !slices.Equal(got, []string{"cache"}) {
		t.Fatalf("Photos is on %q", got)
	}
	had := []string{"cache"}
	if got := h.f.Without(photos, had); len(got) != 0 {
		t.Errorf("all there: %q", got)
	}
	h.array.unmountable = []string{"disk2"}
	if got := h.f.Without(photos, had); !slices.Equal(got, []string{"Array disk 2"}) {
		t.Errorf("%q", got)
	}
	// An exclusive share is whole on its pool.
	if got := h.f.Without(media, had); got != nil {
		t.Errorf("exclusive: %q", got)
	}
	h.array.unmountable = nil
	h.fake.SetMounts(mountinfo(slices.DeleteFunc(slices.Clone(started), func(m mount) bool { return within(m.dir, "/mnt/cache") })))
	if got := h.f.Without(photos, had); len(got) != 0 {
		t.Errorf("a pool that was removed: %q", got)
	}
	h.file("boot/config/pools/cache.cfg", "")
	if got := h.f.Without(photos, had); !slices.Equal(got, []string{"Cache pool"}) {
		t.Errorf("a pool that is missing: %q", got)
	}
	if got := h.f.Without(photos, nil); len(got) != 0 {
		t.Errorf("a pool it wasn't on: %q", got)
	}
}
