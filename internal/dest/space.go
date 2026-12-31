package dest

import (
	"os"
	"path/filepath"
)

// space is the size of the file system holding dir and the room left on
// it, read at the nearest folder that is there.
func (s *Store) space(dir string) (capacity, free int64, err error) {
	for {
		if _, err := os.Stat(s.o.Files.Path(dir)); err == nil || filepath.Dir(dir) == dir {
			return s.o.Files.Room(dir)
		}
		dir = filepath.Dir(dir)
	}
}
