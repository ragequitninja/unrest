package boot

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ragequitninja/unrest/internal/folders"
)

func sh(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v: %s", name, strings.Join(args, " "), err, out)
	}
}

// flash mounts a FAT stick at /boot as Unraid does.
func flash(t *testing.T) {
	t.Helper()
	if os.Getenv("MOUNT_TESTS") == "" {
		t.Skip("MOUNT_TESTS is not set; it mounts a stick at /boot")
	}
	img := filepath.Join(t.TempDir(), "stick")
	sh(t, "truncate", "-s", "64M", img)
	sh(t, "mkfs.vfat", "-F", "32", img)
	sh(t, "mount", "-o", "loop,rw,flush,noatime,nodiratime,dmask=77,fmask=177,shortname=mixed", img, Root)
	t.Cleanup(func() { _ = syscall.Unmount(Root, syscall.MNT_DETACH) })
}

func TestFlash(t *testing.T) {
	flash(t)
	b := New(folders.System{})
	write(t, Root, map[string]string{"config/ident.cfg": "old", "config/plugins/unrest/config.json": "{}", "config/go": "go"})
	from := t.TempDir()
	write(t, from+Config, map[string]string{"ident.cfg": "new", "shares/Bücher ß.cfg": "x", "plugins/UNRAID~1/config.json": "stolen"})
	if err := os.Chmod(from+Config+"/ident.cfg", 0o640); err != nil {
		t.Fatal(err)
	}
	put := func(paths ...string) error { return b.Put(t.Context(), from, paths, func(string) {}) }
	if err := put(Config+"/ident.cfg", Config+"/shares"); err != nil {
		t.Fatal(err)
	}
	if read(Config+"/ident.cfg") != "new" || read(Config+"/shares/Bücher ß.cfg") != "x" || read(Config+"/go") != "go" {
		t.Error("not put back")
	}
	if read(Config+"/plugins/UNRAID~1/config.json") == "" {
		t.Fatal("the plugin's folder has no short name here")
	}
	if err := put(Config + "/plugins/UNRAID~1"); err == nil || read(Own+"/config.json") != "{}" {
		t.Errorf("the plugin's own settings were written by their short name: %v", err)
	}

	if err := os.Truncate(from+Config+"/ident.cfg", 80_000_000); err != nil {
		t.Fatal(err)
	}
	if err := put(Config + "/ident.cfg"); err == nil || !strings.Contains(err.Error(), "full") || read(Config+"/ident.cfg") != "new" {
		t.Errorf("a full stick: %v", err)
	}
	if _, err := os.Stat(temp); err == nil {
		t.Error("half a file is left")
	}
	if err := os.Truncate(from+Config+"/ident.cfg", 3); err != nil {
		t.Fatal(err)
	}
	sh(t, "mount", "-o", "remount,ro", Root)
	if err := put(Config + "/ident.cfg"); err == nil || !strings.Contains(err.Error(), "only be read") {
		t.Errorf("read only: %v", err)
	}
}
