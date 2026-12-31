package safefile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func has(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s has %q, want %q", dir, got, want)
	}
}

func holds(t *testing.T, path, want string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != want {
		t.Errorf("%s: %q %v, want %q", path, b, err, want)
	}
}

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	path := filepath.Join(dir, "config.json")
	for _, text := range []string{"first", "", "a longer one", "short"} {
		if err := Write(path, []byte(text), 0o640); err != nil {
			t.Fatal(err)
		}
		holds(t, path, text)
		has(t, dir, "config.json")
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("%v %v", fi.Mode(), err)
	}
}

// What a power cut left, of this file or of another, isn't taken for one and
// goes with the next write.
func TestLeftover(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{".config.json.unfinished": "half of a much longer fi", ".key.unfinished": "ke", ".gitignore": "secrets/", "x.unfinished": "the owner's"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Write(filepath.Join(dir, "config.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	holds(t, filepath.Join(dir, "config.json"), "{}")
	has(t, dir, ".gitignore", "config.json", "x.unfinished")
}

func TestCopy(t *testing.T) {
	dir := t.TempDir()
	path, temp := filepath.Join(dir, "to", "a.cfg"), filepath.Join(dir, "temp")
	mod := time.Date(2026, 3, 4, 5, 6, 8, 0, time.UTC)
	if err := Copy(path, temp, strings.NewReader("old"), 0o600, mod); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(mod) {
		t.Errorf("%v %v", fi, err)
	}
	broken := errors.New("broken")
	if err := Copy(path, temp, iotest.ErrReader(broken), 0o600, mod); !errors.Is(err, broken) {
		t.Error(err)
	}
	holds(t, path, "old")
	has(t, dir, "to")
}

// A folder in the way is an error, and nothing is left beside it.
func TestInTheWay(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "x", "y"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Write(filepath.Join(dir, "x"), []byte("a"), 0o600); err == nil {
		t.Error("it replaced a folder")
	}
	has(t, dir, "x")
}
