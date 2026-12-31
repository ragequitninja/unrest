// Package config keeps what the owner set up in one file on the boot device,
// written only when it changes. Each package keeps a section of its own.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/safefile"
)

const (
	file = "config.json"
	// aside is a copy of a file that can't be read, for the owner.
	aside = "config.json.damaged"

	version = 1
)

// Sections, by the package that keeps each.
const (
	Server       = "server"
	DataFolder   = "data_folder"
	Settings     = "settings"
	Paused       = "paused"
	Destinations = "destinations"
	Backups      = "backups"
	Copies       = "copies"
	UsedIDs      = "used_backup_ids"
)

// Store is the file.
type Store struct {
	dir string

	mu   sync.Mutex
	doc  map[string]json.RawMessage
	lost *Lost
}

// Lost is why the owner's settings can't be read.
type Lost struct {
	// Why is a clause in the owner's words.
	Why string
	Err error
}

func (l *Lost) Error() string { return fmt.Sprintf("%s: %v", l.Why, l.Err) }

func (l *Lost) Unwrap() error { return l.Err }

// Open reads the file in dir; one that isn't there is empty. The error, a
// *Lost, is for one that can't be read. The store with it is empty and refuses
// to be written, as that would be over the owner's setup.
func Open(dir string) (*Store, error) {
	s := &Store{dir: dir}
	doc, lost := read(dir)
	if lost == nil {
		s.doc = doc
		return s, nil
	}
	s.doc, s.lost = map[string]json.RawMessage{}, lost
	return s, lost
}

func read(dir string) (map[string]json.RawMessage, *Lost) {
	b, err := os.ReadFile(filepath.Join(dir, file))
	if errors.Is(err, fs.ErrNotExist) {
		// A new server has no keys yet.
		if left, _ := filepath.Glob(filepath.Join(dir, "secrets", "destinations", "*", "key")); len(left) > 0 {
			return nil, &Lost{file + " is gone, though the recovery keys beside it are there", err}
		}
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, &Lost{file + " can't be read", err}
	}
	var doc map[string]json.RawMessage
	var v int
	if err = json.Unmarshal(b, &doc); err == nil {
		err = json.Unmarshal(doc["version"], &v)
	}
	switch {
	case err != nil:
		if old, rerr := os.ReadFile(filepath.Join(dir, aside)); rerr != nil || !bytes.Equal(old, b) {
			err = errors.Join(err, safefile.Write(filepath.Join(dir, aside), b, 0o600))
		}
		return nil, &Lost{file + " is damaged", err}
	case v > version:
		return nil, &Lost{file + " was made by a newer release of the plugin", fmt.Errorf("version %d", v)}
	}
	return doc, nil
}

// Lost is what Open's error was.
func (s *Store) Lost() *Lost { return s.lost }

// Dir is the folder the file is in.
func (s *Store) Dir() string { return s.dir }

// Read decodes a section into v, reporting whether it is there.
func (s *Store) Read(section string, v any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.doc[section]
	if !ok {
		return false, nil
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("reading the settings' %s: %w", section, err)
	}
	return true, nil
}

// Write keeps the sections given, all or none of them; a nil one is removed.
func (s *Store) Write(sections map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lost != nil {
		return refuse.Conflict("The settings can't be read, so nothing is changed. What needs attention says what to do.")
	}
	doc := maps.Clone(s.doc)
	doc["version"] = json.RawMessage(fmt.Sprint(version))
	for k, v := range sections {
		if v == nil {
			delete(doc, k)
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("saving the settings: %w", err)
		}
		doc[k] = b
	}
	if maps.EqualFunc(doc, s.doc, func(a, b json.RawMessage) bool { return bytes.Equal(compact(a), compact(b)) }) {
		return nil
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err == nil {
		err = safefile.Write(filepath.Join(s.dir, file), append(b, '\n'), 0o600)
	}
	if err != nil {
		return fmt.Errorf("saving the settings: %w", err)
	}
	s.doc = doc
	return nil
}

func compact(b json.RawMessage) []byte {
	var out bytes.Buffer
	if json.Compact(&out, b) != nil {
		return b
	}
	return out.Bytes()
}
