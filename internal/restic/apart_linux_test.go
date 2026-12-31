package restic

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	Reexec()
	os.Exit(m.Run())
}

// server is a folder laid out as /mnt is, with two pools of their own mounts
// and a user folder whose shares a and b are links to them.
func server(t *testing.T) (*Exec, Repo, string) {
	t.Helper()
	e, dir := engine(t)
	mnt := filepath.Join(dir, "mnt")
	for _, pool := range []string{"p1", "p2"} {
		p := filepath.Join(mnt, pool)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mount("tmpfs", p, "tmpfs", 0, ""); err != nil {
			t.Skip("mounting takes root and CAP_SYS_ADMIN:", err)
		}
		t.Cleanup(func() { _ = syscall.Unmount(p, syscall.MNT_DETACH) })
	}
	writeFiles(t, mnt, map[string]string{
		"p1/a/one.txt": "1", "p1/a/sub/two.txt": "2", "p2/b/three.txt": "3", "p2/c/deep/four.txt": "4", "p2/c/not/asked.txt": "x",
		"user/plain/five.txt": "5", "user/other/not.txt": "x",
	})
	for name, to := range map[string]string{"a": "../p1/a", "b": "../p2/b", "c": "../p2/c"} {
		if err := os.Symlink(to, filepath.Join(mnt, "user", name)); err != nil {
			t.Fatal(err)
		}
	}
	s := e.settings()
	s.Hostname = "tower-m3xe"
	e.Set(s)
	repo := newRepo(t, dir, "repo", "correct horse")
	if _, err := e.Init(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	return e, repo, mnt
}

func mounts(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The folder behind a link is stored under the link's own path, beside links
// and folders of the same share folder, and nothing is mounted outside restic.
func TestBehind(t *testing.T) {
	e, repo, mnt := server(t)
	ctx, user, before := context.Background(), filepath.Join(mnt, "user"), mounts(t)
	host, _ := os.Hostname()
	paths := []string{filepath.Join(user, "a"), filepath.Join(user, "b"), filepath.Join(user, "c/deep"), filepath.Join(user, "plain"), filepath.Join(mnt, "p2/c/not")}
	s, err := e.Backup(ctx, repo, paths, BackupOptions{
		Tags: []string{"backup:x"}, Host: "tower-m3xe", Time: time.Now(), Behind: map[string]string{paths[0]: filepath.Join(mnt, "p1/a"), paths[1]: filepath.Join(mnt, "p2/b")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	snaps, err := e.Snapshots(ctx, repo, nil)
	slices.Sort(paths)
	if err != nil || len(snaps) != 1 || !slices.Equal(slices.Sorted(slices.Values(snaps[0].Paths)), paths) {
		t.Fatalf("%+v %v", snaps, err)
	}
	for p, want := range map[string]string{
		"user/a/one.txt": "1", "user/a/sub/two.txt": "2", "user/b/three.txt": "3", "user/c/deep/four.txt": "4", "user/plain/five.txt": "5", "p2/c/not/asked.txt": "x",
	} {
		var out bytes.Buffer
		if err := e.Dump(ctx, repo, s.SnapshotID, filepath.Join(mnt, p), &out, ""); err != nil || out.String() != want {
			t.Errorf("%s: %q %v", p, out.String(), err)
		}
	}
	if s.TotalFiles != 6 {
		t.Errorf("%d files", s.TotalFiles)
	}
	if after := mounts(t); after != before {
		t.Errorf("mounts before\n%s\nand after\n%s", before, after)
	}
	if now, _ := os.Hostname(); now != host {
		t.Errorf("the server is now called %s", now)
	}
}

// Links deep in a pool, beside files that are read, and in folders reached by
// two names.
func TestBehindDeeper(t *testing.T) {
	e, repo, mnt := server(t)
	writeFiles(t, mnt, map[string]string{"p1/a/app/conf": "c", "p1/a/app/hidden": "x", "p1/a/app/in/keep": "k", "p2/moved/db": "d", "p2/moved2/log": "l", "p1/a/other/o": "o"})
	for link, to := range map[string]string{"p1/a/app/data": "p2/moved", "p1/a/app/in/logs": "p2/moved2"} {
		if err := os.Symlink(filepath.Join(mnt, to), filepath.Join(mnt, link)); err != nil {
			t.Fatal(err)
		}
	}
	app := filepath.Join(mnt, "user/a/app")
	behind := map[string]string{app + "/data": filepath.Join(mnt, "p2/moved"), app + "/in/logs": filepath.Join(mnt, "p2/moved2")}
	paths := []string{app + "/in/logs", app + "/conf", app + "/data", filepath.Join(mnt, "p1/a/other"), filepath.Join(mnt, "p1/a/app/in/keep")}
	o := BackupOptions{Tags: []string{"backup:x"}, Host: "tower-m3xe", Time: time.Now(), Behind: behind}
	s, err := e.Backup(context.Background(), repo, paths, o, nil)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{"user/a/app/data/db": "d", "user/a/app/in/logs/log": "l", "user/a/app/conf": "c", "p1/a/other/o": "o", "p1/a/app/in/keep": "k"} {
		var out bytes.Buffer
		if err := e.Dump(context.Background(), repo, s.SnapshotID, filepath.Join(mnt, p), &out, ""); err != nil || out.String() != want {
			t.Errorf("%s: %q %v", p, out.String(), err)
		}
	}
	if s.TotalFiles != 5 {
		t.Errorf("%d files", s.TotalFiles)
	}

	// Showing the link would hide the rest of the folder it is in, by
	// whichever name that is read.
	for _, whole := range []string{app, filepath.Join(mnt, "p1/a")} {
		if s, err := e.Backup(context.Background(), repo, append([]string{whole}, paths...), o, nil); err == nil || s.SnapshotID != "" || !strings.Contains(errText(err), "which is read too") {
			t.Errorf("with %s: %+v %v", whole, s, errText(err))
		}
	}
}

// restic writes in the folder that was opened or not at all, and what is
// mounted for it stays its own.
func TestInto(t *testing.T) {
	e, repo, mnt := server(t)
	ctx := context.Background()
	src := filepath.Join(mnt, "p2/c")
	s, err := e.Backup(ctx, repo, []string{src}, BackupOptions{Tags: []string{"backup:x"}, Host: "tower-m3xe", Time: time.Now()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	target := filepath.Join(mnt, "user/a")
	restore := func() (RestoreSummary, error) {
		return e.Restore(ctx, repo, s.SnapshotID, nil, target, RestoreOptions{Root: src, Into: open(t, filepath.Join(mnt, "p1/a"), target)}, nil)
	}
	before := mounts(t)
	if _, err := restore(); err != nil {
		t.Error(errText(err))
	}
	if b, err := os.ReadFile(filepath.Join(mnt, "p1/a/deep/four.txt")); err != nil || string(b) != "4" {
		t.Errorf("%q %v", b, err)
	}
	if err := errors.Join(os.Remove(target), os.Symlink(outside, target)); err != nil {
		t.Fatal(err)
	}
	if _, err := restore(); err == nil || !strings.Contains(errText(err), "was replaced meanwhile") {
		t.Errorf("with a link put in the way: %s", errText(err))
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("wrote %v where the link leads", left)
	}
	if mounts(t) != before {
		t.Error("a mount is left")
	}
	if left, _ := filepath.Glob(filepath.Join(e.settings().TempDir, "into-*")); len(left) != 0 {
		t.Errorf("left %q", left)
	}
}

// open opens the folder dir, to go by name.
func open(t *testing.T, dir, name string) *os.File {
	t.Helper()
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), name)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func errText(err error) string {
	var re *Error
	if errors.As(err, &re) {
		return re.Error() + " " + re.Stderr
	}
	return fmt.Sprint(err)
}

// Killed half way, restic leaves nothing mounted, and the pools can be
// unmounted.
func TestBehindKilled(t *testing.T) {
	e, repo, mnt := server(t)
	big := make([]byte, 64<<20)
	_, _ = rand.Read(big)
	if err := os.WriteFile(filepath.Join(mnt, "p1/a/big"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	s := e.settings()
	s.Bin = slowed(t, s.Bin, 1024)
	e.Set(s)
	before, link := mounts(t), filepath.Join(mnt, "user/a")
	backup := func(ctx context.Context) chan error {
		done := make(chan error, 1)
		go func() {
			_, err := e.Backup(ctx, repo, []string{link}, BackupOptions{
				Tags: []string{"backup:x"}, Host: "tower-m3xe", Time: time.Now(), Behind: map[string]string{link: filepath.Join(mnt, "p1/a")},
			}, nil)
			done <- err
		}()
		return done
	}
	stops := map[string]func(pid int, cancel func()){
		"killed":  func(pid int, _ func()) { _ = syscall.Kill(pid, syscall.SIGKILL) },
		"stopped": func(_ int, cancel func()) { cancel() },
	}
	for _, how := range slices.Sorted(maps.Keys(stops)) {
		ctx, cancel := context.WithCancel(context.Background())
		done := backup(ctx)
		pid := reading(t)
		stops[how](pid, cancel)
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: the backup ended well", how)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: restic goes on", how)
		}
		cancel()
		if after := mounts(t); after != before {
			t.Errorf("%s: mounts before\n%s\nand after\n%s", how, before, after)
		}
	}
	if err := syscall.Unmount(filepath.Join(mnt, "p1"), 0); err != nil {
		t.Errorf("unmounting the pool: %v", err)
	}
}

// reading waits for a restic that makes a backup to be one second at work, and
// returns its process.
func reading(t *testing.T) int {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		// Other packages' tests run restic at the same time.
		out, _ := exec.Command("pgrep", "-P", strconv.Itoa(os.Getpid()), "-f", "--", "--time").Output()
		for line := range strings.Lines(string(out)) {
			pid, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil {
				continue
			}
			if exe, _ := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe"); strings.Contains(exe, "restic") {
				time.Sleep(time.Second)
				return pid
			}
		}
	}
	t.Fatal("restic didn't start")
	return 0
}
