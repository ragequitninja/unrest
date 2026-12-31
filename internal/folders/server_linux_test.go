package folders

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/restic"
)

func TestMain(m *testing.M) {
	restic.Reexec()
	os.Exit(m.Run())
}

// shfs is this machine with mergerfs taken for shfs, which is Unraid's own.
type shfs struct{ System }

func (shfs) Mounts() (string, error) {
	s, err := System{}.Mounts()
	return strings.ReplaceAll(s, " fuse.mergerfs ", " fuse.shfs "), err
}

func sh(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v: %s", name, strings.Join(args, " "), err, out)
	}
}

func save(t *testing.T, p string, bytes int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, bytes), 0o666); err != nil {
		t.Fatal(err)
	}
}

// server lays out /mnt as Unraid does: real disks on loop devices, the shares
// over them, and an exclusive share that is a link. It is only for a container
// made for it.
func server(t *testing.T) *Folders {
	t.Helper()
	if os.Getenv("MOUNT_TESTS") == "" {
		t.Skip("MOUNT_TESTS is not set; it changes /mnt and mounts disks there")
	}
	if left, _ := os.ReadDir("/mnt"); len(left) > 0 {
		t.Fatal("/mnt isn't empty")
	}
	images := t.TempDir()
	mounted := []string{}
	t.Cleanup(func() {
		for _, d := range slices.Backward(mounted) {
			_ = syscall.Unmount(d, syscall.MNT_DETACH)
		}
		_ = os.RemoveAll("/mnt/user")
		for _, d := range mounted {
			_ = os.Remove(d)
		}
		_ = os.RemoveAll("/mnt/disks")
	})
	mkdir := func(d string) {
		if err := os.MkdirAll(d, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	mkdir("/mnt/disks")
	sh(t, "mount", "-t", "tmpfs", "-o", "size=1M", "tmpfs", "/mnt/disks")
	mounted = append(mounted, "/mnt/disks")
	for i, d := range []struct{ dir, kind string }{
		{"/mnt/disk1", "xfs"}, {"/mnt/disk2", "ext4"}, {"/mnt/my pool", "btrfs"}, {"/mnt/disks/USB \\ é", "vfat"},
	} {
		img := filepath.Join(images, fmt.Sprint(i))
		sh(t, "truncate", "-s", "400M", img)
		sh(t, "mkfs."+d.kind, img)
		mkdir(d.dir)
		sh(t, "mount", "-o", "loop", img, d.dir)
		mounted = append(mounted, d.dir)
	}
	save(t, "/mnt/disk1/Documents/a.txt", 100)
	save(t, "/mnt/disk2/Documents/b/c.txt", 1000)
	save(t, "/mnt/my pool/Documents/new.txt", 10_000)
	save(t, "/mnt/my pool/media/film.mkv", 5000)
	save(t, "/mnt/disks/USB \\ é/old/x.bin", 7)
	sh(t, "btrfs", "subvolume", "create", "/mnt/my pool/media/series")
	save(t, "/mnt/my pool/media/series/one.mkv", 300)
	sh(t, "btrfs", "subvolume", "create", "/mnt/my pool/media/.snapshots")
	save(t, "/mnt/my pool/media/.snapshots/film.mkv", 5000)
	mkdir("/mnt/user")
	sh(t, "mergerfs", "-o", "allow_other,use_ino,minfreespace=0", "/mnt/disk1:/mnt/disk2:/mnt/my pool", "/mnt/user")
	mounted = append(mounted, "/mnt/user")

	ini := t.TempDir()
	text := "version=\"7.4.1\"\nfsState=\"Started\"\nstartMode=\"Normal\"\n"
	if err := os.MkdirAll(ini+"/var/local/emhttp", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ini+"/var/local/emhttp/var.ini", []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := New(repotest.New(t, t.TempDir()), shfs{}, array.New(ini))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

func TestServer(t *testing.T) {
	f := server(t)
	p := f.Places()
	var got []string
	for _, l := range [][]Place{p.Shares, p.Pools, p.Disks, p.Devices} {
		for _, x := range l {
			got = append(got, x.Path+" "+x.FileSystem)
			if x.Size == 0 && x.FileSystem != "" || x.Free == 0 {
				t.Errorf("%s has no room: %+v", x.Path, x)
			}
		}
	}
	for _, want := range []string{"/mnt/my pool btrfs", "/mnt/disk1 xfs", "/mnt/disk2 ext4", "/mnt/disks/USB \\ é vfat"} {
		if !slices.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	for p, want := range map[string][2]int64{
		"/mnt/user/Documents":       {11_100, 3},
		"/mnt/my pool/Documents":    {10_000, 1},
		"/mnt/user/media":           {5300, 2},
		"/mnt/my pool/media":        {5300, 2},
		"/mnt/disks/USB \\ é/old":   {7, 1},
		"/mnt/my pool/media/series": {300, 1},
	} {
		if bytes, files, err := f.count(t.Context(), p); err != nil || bytes != want[0] || files != want[1] {
			t.Errorf("%s: %d bytes in %d files, %v; want %v", p, bytes, files, err, want)
		}
	}
	if name, part := f.Resolve("/mnt/my pool/Documents"); name != "/mnt/user/Documents" || !part {
		t.Errorf("%s %v", name, part)
	}
	if r := f.Reading("/mnt/user/Documents"); !r.Fuse || r.Behind != "" {
		t.Errorf("%+v", r)
	}
	if r := f.Reading("/mnt/my pool/media"); r.Fuse {
		t.Errorf("%+v", r)
	}
}

// Making folders keeps the parent's owner and mode, through the shares too.
func TestServerMake(t *testing.T) {
	f := server(t)
	if err := os.Chown("/mnt/disk1/Documents", 99, 100); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/mnt/user/Documents/Restored files", "/mnt/disk1/Documents/x"} {
		if _, err := f.Make(p); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st := fi.Sys().(*syscall.Stat_t); st.Uid != 99 || st.Gid != 100 {
			t.Errorf("%s belongs to %d:%d", p, st.Uid, st.Gid)
		}
	}
	for _, p := range []string{"/mnt/user/New", "/mnt/my pool/New", "/mnt/disk2/New"} {
		if _, err := f.Make(p); err == nil {
			t.Errorf("%s would be a new share", p)
		}
	}
	if _, err := f.Make("/mnt/disks/USB \\ é/new"); err != nil {
		t.Error(err)
	}
}

// A disk pulled out leaves its folder, on the file system in memory that
// Unassigned Devices has at /mnt/disks.
func TestServerUnplugged(t *testing.T) {
	f := server(t)
	const disk = "/mnt/disks/USB \\ é"
	if _, ok := f.PlaceAt(disk); !ok || f.DataFolder(disk+"/history") != nil {
		t.Fatalf("not there: %v", f.DataFolder(disk+"/history"))
	}
	sh(t, "umount", disk)
	if fi, err := os.Stat(disk); err != nil || !fi.IsDir() {
		t.Fatal("its folder is gone too")
	}
	if _, ok := f.PlaceAt(disk); ok {
		t.Error("still a place")
	}
	if f.Available(disk+"/old") || f.Target(disk+"/old") == nil || f.DataFolder(disk+"/history") == nil {
		t.Error("memory would be written to")
	}
	if _, err := f.Make(disk + "/new"); err == nil {
		t.Error("a folder was made in memory")
	}
	if _, _, err := f.count(t.Context(), disk); err == nil {
		t.Error("measured as empty")
	}
}

// Close lets go of the disks at once, however much there is to measure, and
// they can be unmounted.
func TestServerClose(t *testing.T) {
	f := server(t)
	for i := range 40_000 {
		p := fmt.Sprintf("/mnt/disk2/Documents/many/%d/%d", i/200, i)
		if i%200 == 0 {
			if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(p, nil, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	f.Want("/mnt/user/Documents", "/mnt/disk2/Documents")
	walking := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.walk != ""
	}
	for !walking() {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	if !walking() {
		t.Fatal("it was over too soon to tell")
	}
	start := time.Now()
	f.Close()
	if took := time.Since(start); took > time.Second {
		t.Errorf("letting go took %s", took)
	}
	held := []string{}
	_ = filepath.WalkDir("/proc/self/fd", func(p string, _ fs.DirEntry, _ error) error {
		if to, err := os.Readlink(p); err == nil && strings.HasPrefix(to, "/mnt/") {
			held = append(held, to)
		}
		return nil
	})
	if len(held) > 0 {
		t.Errorf("still open: %q", held)
	}
	sh(t, "umount", "/mnt/user")
	sh(t, "umount", "/mnt/disk2")
	if _, _, _, ok := f.Size("/mnt/user/Documents"); ok {
		t.Error("half a size was kept")
	}
}

// A disk forced off while it is measured isn't smaller for it.
func TestServerForcedOff(t *testing.T) {
	f := server(t)
	const disk = "/mnt/disk2"
	for i := range 20_000 {
		p := fmt.Sprintf("%s/Documents/many/%d/%d", disk, i/100, i)
		if i%100 == 0 {
			_ = os.MkdirAll(filepath.Dir(p), 0o777)
		}
		if err := os.WriteFile(p, nil, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error)
	go func() {
		_, _, err := f.count(t.Context(), disk+"/Documents")
		done <- err
	}()
	time.Sleep(10 * time.Millisecond)
	sh(t, "umount", "-l", disk)
	if err := <-done; err == nil {
		t.Error("measured as whole")
	}
}

// What Reading says of links is what restic reads: a share that is a link, a
// link deep in a share, and a link to a link, all stored under their own names.
func TestServerRestic(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	f := server(t)
	if err := os.Rename("/mnt/my pool/media", "/mnt/my pool/films"); err != nil {
		t.Fatal(err)
	}
	for at, to := range map[string]string{
		"/mnt/disk1/media":              "/mnt/my pool/films",
		"/mnt/user/Documents/b/films":   "../../../my pool/films",
		"/mnt/user/Documents/b/again":   "films",
		"/mnt/user/Documents/b/old usb": "/mnt/disks/USB \\ é/old",
	} {
		if err := os.Symlink(to, at); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/key", []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := restic.New(restic.Settings{Bin: bin, CacheDir: dir + "/cache", TempDir: dir, Cores: 2})
	repo := restic.Repo{Dir: dir + "/repo", PasswordFile: dir + "/key", PackSize: 8, Compression: restic.CompressionAuto}
	if _, err := e.Init(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	for p, files := range map[string]uint64{
		"/mnt/user/media": 3, "/mnt/user/Documents/b/films": 3, "/mnt/user/Documents/b/again": 3, "/mnt/user/Documents/b/old usb": 1,
	} {
		if err := f.Allowed(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		r := f.Reading(p)
		if r.Behind == "" {
			t.Errorf("%s: %+v", p, r)
			continue
		}
		sum, err := e.Backup(t.Context(), repo, []string{p}, restic.BackupOptions{Host: "x", Tags: []string{"t"}, Behind: map[string]string{p: r.Behind}}, nil)
		if err != nil || sum.TotalFiles != files {
			t.Errorf("%s: %+v %v", p, sum, err)
		}
	}
	snaps, err := e.Snapshots(t.Context(), repo, nil)
	if err != nil || len(snaps) != 4 {
		t.Fatalf("%+v %v", snaps, err)
	}
	for _, s := range snaps {
		if !strings.HasPrefix(s.Paths[0], "/mnt/user/") {
			t.Errorf("stored as %q", s.Paths)
		}
	}
}
