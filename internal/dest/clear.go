package dest

import (
	"context"
	"crypto/x509"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ragequitninja/unrest/internal/refuse"
)

// files are what a destination's folder holds, by paths relative to it.
type files struct {
	// list names what is in a folder there, nothing when it isn't.
	list   func(dir string) ([]string, error)
	remove func(name string) error
	close  func()
}

// own is how restic names its files but config.
var own = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Clear removes what is left of a repository from which everything was
// deleted, so that its folder can be used again with another key. It leaves one
// that is in use.
func (s *Store) Clear(ctx context.Context, id string) error {
	r, err := s.copyOf(id)
	if err != nil {
		return err
	}
	if r.Kind != Disk && s.o.Remote != nil {
		return nil
	}
	f, err := s.files(ctx, &r)
	if err != nil {
		return err
	}
	defer f.close()
	for _, dir := range []string{"snapshots", "locks"} {
		names, err := f.list(dir)
		if err != nil {
			return err
		}
		if len(names) > 0 {
			return refuse.Conflict("another server is using " + r.Name)
		}
	}
	// It opens until its keys are gone, so that it can be tried again.
	for _, dir := range []string{"index", "keys"} {
		names, err := f.list(dir)
		if err != nil {
			return err
		}
		for _, n := range names {
			if own.MatchString(n) {
				if err := f.remove(path.Join(dir, n)); err != nil {
					return err
				}
			}
		}
	}
	if err := f.remove("config"); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) files(ctx context.Context, r *record) (files, error) {
	switch r.Kind {
	case Disk:
		return files{
			list: func(dir string) ([]string, error) {
				es, err := os.ReadDir(filepath.Join(r.dir(), dir))
				if errors.Is(err, fs.ErrNotExist) {
					return nil, nil
				}
				var out []string
				for _, e := range es {
					out = append(out, e.Name())
				}
				return out, err
			},
			remove: func(name string) error { return os.Remove(filepath.Join(r.dir(), name)) },
			close:  func() {},
		}, nil
	case S3:
		var roots *x509.CertPool
		if r.S3.Connection == ConnOwn {
			cert, err := readCert(s.certFile(r.ID))
			if err != nil {
				return files{}, err
			}
			roots = x509.NewCertPool()
			roots.AddCert(cert)
		}
		c := s.s3Client(r.S3, r.secret, roots)
		folder := r.S3.prefix()
		return files{
			list: func(dir string) ([]string, error) {
				keys, err := c.keys(ctx, folder+dir+"/")
				for i := range keys {
					keys[i] = strings.TrimPrefix(keys[i], folder+dir+"/")
				}
				return keys, err
			},
			remove: func(name string) error {
				_, err := c.do(ctx, "DELETE", folder+name, nil, nil)
				return err
			},
			close: func() {},
		}, nil
	}
	f, done, err := s.sftpTo(ctx, r)
	if err != nil {
		return files{}, err
	}
	return files{
		list:   func(dir string) ([]string, error) { return f.names(path.Join(r.SSH.Folder, dir)) },
		remove: func(name string) error { return f.remove(path.Join(r.SSH.Folder, name)) },
		close:  done,
	}, nil
}
