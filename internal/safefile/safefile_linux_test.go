package safefile

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sh(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v: %s", name, strings.Join(args, " "), err, out)
	}
}

// unraid is how Unraid mounts /boot.
const unraid = "rw,flush,noatime,nodiratime,dmask=77,fmask=177,shortname=mixed"

// flash mounts a FAT stick and returns its image and
// where it is. The image is on a file system that can copy it in an instant.
func flash(t *testing.T, options string) (img, at string) {
	t.Helper()
	if os.Getenv("MOUNT_TESTS") == "" {
		t.Skip("MOUNT_TESTS is not set; it takes root, xfsprogs, dosfstools and mtools")
	}
	dir := t.TempDir()
	disk, at := filepath.Join(dir, "disk"), filepath.Join(dir, "boot")
	sh(t, "mkdir", disk, at)
	sh(t, "truncate", "-s", "2G", disk+".img")
	sh(t, "mkfs.xfs", "-q", disk+".img")
	sh(t, "mount", "-o", "loop", disk+".img", disk)
	t.Cleanup(func() { _ = syscall.Unmount(disk, syscall.MNT_DETACH) })
	img = disk + "/stick"
	sh(t, "truncate", "-s", "64M", img)
	sh(t, "mkfs.vfat", "-F", "32", img)
	sh(t, "mount", "-o", "loop,"+options, img, at)
	t.Cleanup(func() { _ = syscall.Unmount(at, syscall.MNT_DETACH) })
	return img, at
}

// onDevice is a file as the image has it, whatever is still in memory.
func onDevice(img, name string) string {
	out, _ := exec.Command("mtype", "-i", img, "::"+name).Output()
	return string(out)
}

func text(i int) string { return strings.Repeat(fmt.Sprintf("NAME=\"Tower %04d\"\n", i), 3000) }

// The two moments that chance hardly ever hits: right after the rename, and
// right after Write. Closing a file syncs it when mounted with flush, which
// would hide the second.
func TestOrder(t *testing.T) {
	for _, options := range []string{unraid, "rw"} {
		t.Run(options, func(t *testing.T) {
			img, at := flash(t, options)
			path := at + "/config.json"
			t.Cleanup(func() { renamed = func() {} })
			for i := range 5 {
				if err := Write(path, []byte(text(i)), 0o600); err != nil {
					t.Fatal(err)
				}
				if got := onDevice(img, "config.json"); got != text(i) {
					t.Errorf("write %d isn't on the device", i)
				}
				renamed = func() {
					// Give the device what is on its way there.
					time.Sleep(50 * time.Millisecond)
					if got := onDevice(img, "config.json"); got != text(i) && got != text(i+1) {
						t.Errorf("%d bytes on the device after rename %d", len(got), i+1)
					}
				}
			}
		})
	}
}

// Whenever the power goes, the file is whole: the old one or the new one, and
// the new one once Write has returned.
func TestPowerCut(t *testing.T) {
	img, at := flash(t, unraid)
	path := at + "/config/ident.cfg"
	if err := Write(path, []byte(text(0)), 0o600); err != nil {
		t.Fatal(err)
	}
	if onDevice(img, "config/ident.cfg") != text(0) {
		t.Fatal("the first one isn't on the device")
	}
	stop, done := make(chan struct{}), make(chan int)
	go func() {
		for n := 0; ; n++ {
			select {
			case <-stop:
				done <- n
				return
			default:
			}
			if out, err := exec.Command("cp", "--reflink=always", img, fmt.Sprintf("%s.%d", img, n)).CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
			time.Sleep(3 * time.Millisecond)
		}
	}()
	for i := 1; i <= 400; i++ {
		if err := Write(path, []byte(text(i)), 0o600); err != nil {
			t.Error(err)
		}
		if i%20 == 0 && onDevice(img, "config/ident.cfg") != text(i) {
			t.Errorf("%d isn't on the device after Write", i)
		}
	}
	close(stop)
	n := <-done
	seen, last := map[string]bool{}, ""
	for i := range n {
		got := onDevice(fmt.Sprintf("%s.%d", img, i), "config/ident.cfg")
		first, _, _ := strings.Cut(got, "\n")
		if got == "" || got != strings.Repeat(first+"\n", 3000) {
			t.Errorf("cut %d: %d bytes, starting %q", i, len(got), first)
		} else if first < last {
			t.Errorf("cut %d: %s came back after %s", i, first, last)
		}
		seen[first], last = true, first
	}
	if len(seen) < 100 {
		t.Errorf("only %d of the files were caught in %d cuts", len(seen), n)
	}
	t.Logf("%d cuts, %d different files", n, len(seen))
}

func TestFull(t *testing.T) {
	img, at := flash(t, unraid)
	path := at + "/config.json"
	if err := Write(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, bytes.Repeat([]byte("x"), 80_000_000), 0o600); !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("a full stick: %v", err)
	}
	holds(t, path, "old")
	has(t, at, "config.json")
	if got := onDevice(img, "config.json"); got != "old" {
		t.Errorf("the device has %q", got)
	}
	if err := Write(path, []byte("new"), 0o600); err != nil || onDevice(img, "config.json") != "new" {
		t.Errorf("the next one: %v", err)
	}
}
