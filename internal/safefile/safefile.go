// Package safefile replaces files so that a power cut leaves the old one or
// the new one, whole, on the FAT of a boot stick too.
package safefile

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// suffix marks a file that isn't whole. With the dot before it, nothing that
// looks for settings by name or extension takes it for one.
const suffix = ".unfinished"

// mu keeps two writes from sharing a temporary file, or clearing away one in
// use.
var mu sync.Mutex

// renamed is called between the rename and the sync after it, for a test to
// look at the device.
var renamed = func() {}

// Write replaces the file at path with data, making the folders missing above
// it. Once it returns nil the file is on the device. On an error the old file
// is still there, unless only the last sync failed. It clears away what a power
// cut left of earlier writes in the folder.
func Write(path string, data []byte, mode fs.FileMode) error {
	mu.Lock()
	defer mu.Unlock()
	dir, name := filepath.Split(path)
	left, _ := os.ReadDir(filepath.Clean(dir))
	for _, e := range left {
		if strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), suffix) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	return replace(path, filepath.Join(dir, "."+name+suffix), bytes.NewReader(data), mode, time.Now())
}

// Copy is Write for a file read from r and last changed at mod, for where a
// strange file beside path would do harm: until it is whole it is at temp,
// which is on the same file system and any old one there replaced.
func Copy(path, temp string, r io.Reader, mode fs.FileMode, mod time.Time) error {
	mu.Lock()
	defer mu.Unlock()
	return replace(path, temp, r, mode, mod)
}

func replace(path, temp string, r io.Reader, mode fs.FileMode, mod time.Time) (err error) {
	made, err := mkdirs(filepath.Dir(path))
	if err != nil {
		return err
	}
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(temp)
		}
	}()
	if _, err := io.Copy(f, r); err != nil {
		return err
	}
	// FAT has one mode for all of its files, and refuses others.
	_ = f.Chmod(mode)
	_ = os.Chtimes(temp, time.Time{}, mod)
	if err := f.Sync(); err != nil {
		return err
	}
	// Neither holding the old file open nor the second Sync is redundant. On
	// FAT, renaming over a file changes in memory alone where its name leads.
	// On the device the name goes on leading to the old file's clusters until
	// the new file is synced again; syncing the folder doesn't do it. And those
	// clusters are marked free on the device as soon as nothing has the old
	// file open. Without the two a power cut leaves a name that leads to
	// nothing, even long after this has returned.
	if old, err := os.Open(path); err == nil {
		defer func() { _ = old.Close() }()
	}
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	renamed()
	if err := f.Sync(); err != nil {
		return err
	}
	for _, dir := range append(made, filepath.Dir(path), filepath.Dir(temp)) {
		if err := syncDir(dir); err != nil {
			return err
		}
	}
	return nil
}

// mkdirs makes dir and what is missing above it, and returns the folders that
// have new ones in them.
func mkdirs(dir string) (changed []string, err error) {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil || d == filepath.Dir(d) {
			break
		}
		changed = append(changed, filepath.Dir(d))
	}
	return changed, os.MkdirAll(dir, 0o700)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported) {
		// Some file systems have no such thing.
		err = nil
	}
	return errors.Join(err, d.Close())
}
