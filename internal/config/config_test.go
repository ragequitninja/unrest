package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugin")
	open := func() *Store {
		t.Helper()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if err := s.Write(map[string]any{Server: "tower-m3xe", Backups: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, file)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(name, old, old); err != nil {
		t.Fatal(err)
	}
	s = open()
	if err := s.Write(map[string]any{Backups: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(name); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("written though nothing changed: %v, %v", fi.ModTime(), err)
	}
	if err := s.Write(map[string]any{Backups: nil}); err != nil {
		t.Fatal(err)
	}
	s = open()
	var server string
	if ok, err := s.Read(Server, &server); !ok || err != nil || server != "tower-m3xe" {
		t.Errorf("server %q, %v, %v", server, ok, err)
	}
	if ok, _ := s.Read(Backups, new([]string)); ok {
		t.Error("a removed section is still there")
	}
}

// Settings that can't be read are never written over, and aren't taken for
// those of a new server.
func TestLost(t *testing.T) {
	for _, text := range []string{"", "{", "\x00\x00\x00", `{"backups":[]}`, `{"version": 2}`} {
		dir := t.TempDir()
		name := filepath.Join(dir, file)
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(dir)
		if err == nil || s.Lost() == nil {
			t.Fatalf("%q was read", text)
		}
		if err := s.Write(map[string]any{Server: "x"}); err == nil {
			t.Errorf("%q: written over", text)
		}
		if b, _ := os.ReadFile(name); string(b) != text {
			t.Errorf("%q is now %q", text, b)
		}
		if b, err := os.ReadFile(filepath.Join(dir, aside)); text != `{"version": 2}` && (err != nil || string(b) != text) {
			t.Errorf("%q kept aside as %q, %v", text, b, err)
		}
	}

	dir := t.TempDir()
	if _, err := Open(dir); err != nil {
		t.Errorf("a new server: %v", err)
	}
	key := filepath.Join(dir, "secrets", "destinations", "usb", "key")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Error("keys without the settings they go with look like a new server")
	}
}
