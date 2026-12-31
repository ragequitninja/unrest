package boot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/refuse"
)

const (
	stick    = "36 22 8:1 / /boot rw,noatime - vfat /dev/sda1 rw,fmask=0177,dmask=0077,shortname=mixed,flush\n"
	internal = "36 22 0:40 / /boot rw,noatime - zfs flash/boot rw,xattr\n"
)

func device(t *testing.T) (*Boot, *folders.Fake) {
	t.Helper()
	h := &folders.Fake{Root: t.TempDir()}
	h.SetMounts(stick)
	write(t, h.Path("/boot"), map[string]string{
		"bzimage": "kernel", "changes.txt": "x", "previous/bzimage": "old kernel", "logs/syslog": "x", "System Volume Information/x": "x", ".Trashes/x": "x",
		".git/index": "x", ".git123/index": "x", ".gitattributes": "x", "tower-v7.4.1-boot-backup-20261201-0900.zip": "zip", "tower-v7.2.0-flash-backup-20251201-0900.zip": "zip",
		"config/ident.cfg": "NAME=\"Tower\"", "config/super.dat": "disks", "config/forcesync": "", "config/plugins/other/other.txz": "package",
		"config/plugins/unrest/config.json": "{}", "config/plugins/unrest/secrets/destinations/usb/key": "KEY",
		"config/plugins/unrest/.gitignore": "secrets/", "config/plugins/unrest/unrest-2026.12.29.txz": "package",
		"config/plugins/unrest/restic_0.20.0_linux_amd64.bz2": "restic",
	})
	return New(h), h
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func read(name string) string {
	b, _ := os.ReadFile(name)
	return string(b)
}

func TestSource(t *testing.T) {
	for _, mounts := range []string{stick, internal} {
		b, h := device(t)
		h.SetMounts(mounts)
		s, err := b.Source()
		if err != nil || !slices.Equal(s.Paths, []string{"/boot"}) {
			t.Fatalf("%+v %v", s, err)
		}
		slices.Sort(s.Exclude)
		if want := []string{
			"/boot/.Trashes", "/boot/.git", "/boot/.git123", "/boot/System Volume Information",
			"/boot/config/plugins/unrest/restic_0.20.0_linux_amd64.bz2", "/boot/config/plugins/unrest/unrest-2026.12.29.txz",
			"/boot/logs", "/boot/previous", "/boot/tower-v7.2.0-flash-backup-20251201-0900.zip", "/boot/tower-v7.4.1-boot-backup-20261201-0900.zip",
		}; !slices.Equal(s.Exclude, want) {
			t.Errorf("left out %q", s.Exclude)
		}
		write(t, h.Path("/"), map[string]string{"etc/libvirt/qemu/vm.xml": "x", "var/lib/docker/unraid-autostart": "plex\n"})
		if s, err = b.Source(); err != nil || !slices.Equal(s.Paths, []string{"/boot", "/etc/libvirt/qemu", "/var/lib/docker/unraid-autostart"}) {
			t.Errorf("%+v %v", s, err)
		}
	}
}

func TestSourceGone(t *testing.T) {
	b, h := device(t)
	h.SetMounts("")
	if _, err := b.Source(); refuse.Problem(err).Status != 503 {
		t.Errorf("not mounted: %v", err)
	}
	h.SetMounts(stick)
	if err := os.RemoveAll(h.Path("/boot/config")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Source(); refuse.Problem(err).Status != 503 {
		t.Errorf("empty: %v", err)
	}
	if _, _, err := b.Size(); err == nil {
		t.Error("it has a size")
	}
}

func TestSize(t *testing.T) {
	b, h := device(t)
	bytes, files, err := b.Size()
	if err != nil || files != 10 {
		t.Errorf("%d bytes in %d files, %v", bytes, files, err)
	}
	write(t, h.Path("/boot"), map[string]string{"new": "12345"})
	if again, _, _ := b.Size(); again != bytes {
		t.Error("read again at once")
	}
}

func TestAllowed(t *testing.T) {
	for p, ok := range map[string]bool{
		"/boot/config/ident.cfg":                       true,
		"/boot/config/plugins/dockerMan":               true,
		"/boot/config/plugins/unrest-other/x.cfg":      true,
		"/boot/config":                                 false,
		"/boot/bzimage":                                false,
		"/boot/config/../bzimage":                      false,
		"/boot/configs/x":                              false,
		"/etc/passwd":                                  false,
		"config/ident.cfg":                             false,
		"/boot/config/plugins/unrest":                  false,
		"/boot/config/plugins/unrest.plg":              false,
		"/boot/config/plugins/unrest/config.json":      false,
		"/boot/config/plugins/unrest. ./secrets/x/key": false,
		"/boot/config/Plugins/UNREST/secrets/usb/key":  false,
		"/boot/config/plugins/unrest/../dynamix/x.cfg": false,
	} {
		if err := Allowed(p); (err == nil) != ok {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestPut(t *testing.T) {
	b, h := device(t)
	from := t.TempDir()
	write(t, from+"/boot/config", map[string]string{
		"ident.cfg": "NAME=\"Old\"", "shares/new/deep/a.cfg": "a", "forcesync": "x", "untouched.cfg": "not asked for",
		"plugins/dynamix/dynamix.cfg": "d", "plugins/unrest/config.json": "from the backup", "plugins/unrest.plg": "older",
	})
	if err := os.Symlink("/etc/passwd", from+"/boot/config/plugins/link"); err != nil {
		t.Fatal(err)
	}
	var wrote []string
	paths := []string{"/boot/config/ident.cfg", "/boot/config/shares", "/boot/config/forcesync", "/boot/config/plugins"}
	if err := b.Put(t.Context(), from, paths, func(p string) { wrote = append(wrote, p) }); err != nil {
		t.Fatal(err)
	}
	if want := []string{"/boot/config/ident.cfg", "/boot/config/shares/new/deep/a.cfg", "/boot/config/plugins/dynamix/dynamix.cfg"}; !slices.Equal(wrote, want) {
		t.Errorf("wrote %q", wrote)
	}
	for p, want := range map[string]string{
		"ident.cfg": "NAME=\"Old\"", "shares/new/deep/a.cfg": "a", "super.dat": "disks", "untouched.cfg": "", "plugins/link": "", "plugins/other/other.txz": "package",
		"plugins/unrest/config.json": "{}", "plugins/unrest/restoring.tmp": "", "plugins/unrest.plg": "",
	} {
		if got := read(h.Path("/boot/config/" + p)); got != want {
			t.Errorf("%s has %q, want %q", p, got, want)
		}
	}
	for _, p := range []string{"/boot/bzimage", "/boot/config/plugins/unrest/config.json"} {
		if err := b.Put(t.Context(), from, []string{"/boot/config/ident.cfg", p}, func(string) { t.Error("something was written") }); err == nil {
			t.Errorf("%s was allowed", p)
		}
	}
}

func TestPutRefused(t *testing.T) {
	b, h := device(t)
	from := t.TempDir()
	write(t, from+"/boot/config", map[string]string{"ident.cfg": "new", "linked/x.cfg": "new"})
	put := func(p string) error {
		return b.Put(t.Context(), from, []string{p}, func(p string) { t.Errorf("wrote %s", p) })
	}
	h.SetMounts("")
	if err := put("/boot/config/ident.cfg"); refuse.Problem(err).Status != 503 {
		t.Errorf("into memory: %v", err)
	}
	h.SetMounts(strings.Replace(stick, "/dev/sda1 rw", "/dev/sda1 ro", 1))
	if err := put("/boot/config/ident.cfg"); refuse.Problem(err).Status != 409 {
		t.Errorf("read only: %v", err)
	}
	h.SetMounts(internal)
	out := t.TempDir()
	if err := os.Symlink(out, h.Path("/boot/config/linked")); err != nil {
		t.Fatal(err)
	}
	if err := put("/boot/config/linked/x.cfg"); refuse.Problem(err).Status != 409 {
		t.Errorf("through a link: %v", err)
	}
	if left, _ := os.ReadDir(out); len(left) != 0 {
		t.Errorf("written where the link leads: %v", left)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.Put(ctx, from, []string{"/boot/config/ident.cfg"}, func(string) { t.Error("written after it was stopped") }); err == nil {
		t.Error("it went on")
	}
}

// Connect's repository can hold the keys from before .gitignore was there.
func TestUploaded(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	b, h := device(t)
	_ = os.RemoveAll(h.Path("/boot/.git"))
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", h.Path("/boot"), "-c", "user.name=x", "-c", "user.email=x@example.net"}, args...)...)
		c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	check := func(when string, want bool) {
		t.Helper()
		if got := b.Uploaded(t.Context()); got != want {
			t.Errorf("%s: %v", when, got)
		}
	}
	const keys = "config/plugins/unrest/secrets"
	check("without Connect", false)
	git("init", "-q")
	check("a new repository", false)
	git("add", "-A")
	git("commit", "-q", "-m", "one")
	check("with .gitignore", false)
	git("add", "-f", keys)
	check("added", true)
	git("commit", "-q", "-m", "two")
	git("rm", "-r", "-q", "--cached", keys)
	git("commit", "-q", "-m", "three")
	check("in its history", true)
}
