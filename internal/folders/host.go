package folders

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Host is this machine as the package reads it. Paths are the host's own;
// Path says where to find one.
type Host interface {
	Path(p string) string
	// Mounts is /proc/self/mountinfo.
	Mounts() (string, error)
	// Room is the size and free space of the file system holding p.
	Room(p string) (size, free int64, err error)
}

// System is this machine.
type System struct{}

// Path implements Host.
func (System) Path(p string) string { return p }

// Mounts implements Host.
func (System) Mounts() (string, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	return string(b), err
}

// Room implements Host.
func (System) Room(p string) (size, free int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return 0, 0, err
	}
	bs := int64(st.Bsize)
	return int64(st.Blocks) * bs, int64(st.Bavail) * bs, nil
}

// Fake is a host for tests: its files under Root, its mount table in
// mountinfo and its file systems' room from Statfs.
type Fake struct {
	Root   string
	Statfs func(p string) (size, free int64, err error)

	mu        sync.Mutex
	mountinfo string
}

// SetMounts replaces the mount table.
func (f *Fake) SetMounts(mountinfo string) {
	f.mu.Lock()
	f.mountinfo = mountinfo
	f.mu.Unlock()
}

// Path implements Host.
func (f *Fake) Path(p string) string { return filepath.Join(f.Root, filepath.FromSlash(p)) }

// Mounts implements Host.
func (f *Fake) Mounts() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mountinfo, nil
}

// Room implements Host.
func (f *Fake) Room(p string) (int64, int64, error) {
	if f.Statfs == nil {
		return 0, 0, errors.ErrUnsupported
	}
	return f.Statfs(p)
}
