package dest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/crypto/ssh"

	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/product"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
)

// TestInput is the contract's DestinationTest.
type TestInput struct {
	Destination Input  `json:"destination"`
	ID          string `json:"id,omitempty"`
	// Password is used once, to install this server's SSH key.
	Password string `json:"password,omitempty"`
}

// Trust is what the owner is asked to trust before a test goes on.
type Trust struct {
	Kind        string `json:"kind"`
	Fingerprint string `json:"fingerprint"`
}

// probe is one test's details and what it learns on the way.
type probe struct {
	r        *record
	secret   string
	cert     *x509.Certificate
	password string
	// saved tests a destination as it is kept: a changed fingerprint is a
	// failure, not a question.
	saved bool
	trust *Trust
	count int
	free  *int64
}

// Test checks details before they are saved, filling in what is left out
// from the destination with in.ID. Its work's result is the contract's
// DestinationTestResult.
func (s *Store) Test(in TestInput) (operations.Task, error) {
	if err := in.Destination.clean(); err != nil {
		return nil, err
	}
	p := &probe{r: &record{Input: in.Destination.clone()}, password: in.Password}
	if p.r.Kind == S3 {
		p.secret = p.r.S3.SecretAccessKey
	}
	if in.ID != "" {
		s.mu.Lock()
		saved, err := s.find(in.ID)
		var kept record
		if err == nil {
			kept = *saved
		}
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if kept.where() != in.Destination.where() {
			return nil, refuse.Invalid("Where a destination is can't be changed. Add a new one instead.")
		}
		p.r.ID, p.r.KeySaved = kept.ID, kept.KeySaved
		if err := s.fillIn(p, &kept); err != nil {
			return nil, err
		}
	}
	if p.r.Kind == S3 && p.secret == "" {
		return nil, refuse.Invalid("Fill in the secret key.")
	}
	return s.work(p), nil
}

// fillIn takes the saved secret and fingerprint of saved where p leaves
// them out.
func (s *Store) fillIn(p *probe, saved *record) error {
	switch p.r.Kind {
	case S3:
		if p.secret == "" {
			p.secret = saved.secret
		}
		if p.r.S3.Connection == ConnOwn && p.r.S3.Fingerprint == "" {
			p.r.S3.Fingerprint = saved.S3.Fingerprint
		}
	case SSH:
		if p.r.SSH.Fingerprint == "" {
			p.r.SSH.Fingerprint = saved.SSH.Fingerprint
		}
	}
	return nil
}

// TestSaved checks a destination as it is kept.
func (s *Store) TestSaved(id string) (operations.Task, error) {
	s.mu.Lock()
	r, err := s.find(id)
	var kept record
	if err == nil {
		kept = *r
		kept.Input = r.clone()
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	p := &probe{r: &kept, saved: true}
	if kept.Kind == S3 {
		repo, err := s.repo(&kept)
		if err != nil {
			return nil, err
		}
		p.secret = repo.S3.SecretKey
		if kept.S3.Connection == ConnOwn {
			if p.cert, err = readCert(s.certFile(id)); err != nil {
				return nil, err
			}
		}
	}
	return s.work(p), nil
}

func readCert(file string) (*x509.Certificate, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading the trusted certificate: %w", err)
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("the trusted certificate is not PEM")
	}
	return x509.ParseCertificate(block.Bytes)
}

func (s *Store) work(p *probe) operations.Task {
	return func(ctx context.Context, progress func(int, string)) (any, error) {
		existing, err := s.run(ctx, p, progress)
		if p.saved {
			s.Reach(p.r.ID, err)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, s.unavailable(p.r, err)
		}
		if p.trust != nil {
			return map[string]any{"trust": p.trust, "existing": false}, nil
		}
		if p.saved {
			s.reached(p)
		}
		res := map[string]any{"existing": existing}
		if existing {
			res["count"] = p.count
		}
		return res, nil
	}
}

// reached keeps what a test of a saved destination learned, and lets what
// waited for it run.
func (s *Store) reached(p *probe) {
	if p.free != nil {
		_ = s.Record(p.r.ID, func(f *Figures) { f.Free = p.free })
	}
	if s.o.Runner != nil {
		s.o.Runner.Reached(p.r.ID)
	}
}

// lines are a test's four steps, as the page shows them.
func (s *Store) lines(p *probe) [4]string {
	look := "Look for an existing backup"
	if p.r.ExtraOptions != "" {
		look += ", with the extra options"
	}
	switch p.r.Kind {
	case S3:
		connect := "Connect to " + p.r.S3.Address
		if p.r.S3.Connection == ConnHTTP {
			connect += " over HTTP"
		}
		return [4]string{connect, "Sign in with the access key", "Write a test file and read it back", look}
	case SSH:
		signIn := "Sign in as " + p.r.SSH.User + " with this server's key"
		if p.password != "" {
			signIn = "Install this server's key, signing in as " + p.r.SSH.User + " with your password"
		}
		return [4]string{fmt.Sprintf("Connect to %s on port %d", p.r.SSH.Host, p.r.SSH.Port), signIn, "Write a test file and read it back", look}
	}
	return [4]string{"Open " + s.placeLabel(p.r.Disk) + " › " + p.r.Disk.Folder, "Write a test file", "Read it back", look}
}

func (s *Store) placeLabel(d *DiskDetails) string {
	if s.o.Places != nil {
		if pl, ok := s.o.Places.Place(d.Place); ok && pl.Label != "" {
			return pl.Label
		}
	}
	if d.Label != "" {
		return d.Label
	}
	return filepath.Base(d.Place)
}

// run takes p through its steps and reports whether a backup is there.
// It stops early with p.trust set when the owner must trust a fingerprint.
func (s *Store) run(ctx context.Context, p *probe, progress func(int, string)) (bool, error) {
	lines := s.lines(p)
	step := func(i int) { progress(250*i, lines[i]) }
	step(0)
	var err error
	switch p.r.Kind {
	case Disk:
		err = s.testDisk(p, step)
	case S3:
		err = s.testS3(ctx, p, step)
	case SSH:
		err = s.testSSH(ctx, p, step)
	}
	if err != nil || p.trust != nil {
		return false, err
	}
	step(3)
	return s.look(ctx, p)
}

func testName() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "." + product.Name + "-test-" + hex.EncodeToString(b)
}

func testData() []byte {
	b := make([]byte, 4096)
	_, _ = rand.Read(b)
	return b
}

func (s *Store) testDisk(p *probe, step func(int)) error {
	d := p.r.Disk
	if away, why := s.isAway(p.r); away {
		return failed(why, nil)
	}
	if fi, err := os.Stat(s.o.Files.Path(d.Place)); err != nil || !fi.IsDir() {
		return failed("there's no pool or disk at "+d.Place, err)
	}
	dir := p.r.dir()
	on := s.o.Files.Path(dir)
	if _, err := os.Stat(on); errors.Is(err, fs.ErrNotExist) {
		// The backups that were in it would look lost, and new ones start from
		// nothing.
		if p.r.KeySaved != nil {
			return failed("the folder "+dir+" and the backups in it are gone", nil)
		}
		if err := s.makes(dir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(on, 0o700); err != nil {
		return diskWhy(dir, err)
	}
	step(1)
	name := filepath.Join(on, testName())
	data := testData()
	if err := writeSynced(name, data); err != nil {
		_ = os.Remove(name)
		return diskWhy(dir, err)
	}
	step(2)
	got, err := os.ReadFile(name)
	_ = os.Remove(name)
	if err != nil {
		return diskWhy(dir, err)
	}
	if !bytes.Equal(got, data) {
		return failed("what was written didn't read back the same", nil)
	}
	entries, _ := os.ReadDir(filepath.Join(on, "snapshots"))
	p.count = len(entries)
	return nil
}

func (s *Store) makes(dir string) error {
	if s.o.Places == nil {
		return nil
	}
	return s.o.Places.Makes(dir)
}

func writeSynced(name string, data []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func diskWhy(dir string, err error) error {
	switch {
	case errors.Is(err, syscall.EROFS):
		return failed("the disk is read-only", err)
	case errors.Is(err, syscall.ENOSPC):
		return failed("the disk is full", err)
	case errors.Is(err, fs.ErrPermission):
		return failed("this server can't write to "+dir, err)
	}
	return failed(dir+" can't be written to", err)
}

func (s *Store) testS3(ctx context.Context, p *probe, step func(int)) error {
	d := p.r.S3
	var roots *x509.CertPool
	if d.Connection == ConnOwn {
		if p.cert == nil {
			certs, err := s.presented(ctx, d.Address)
			if err != nil {
				return err
			}
			fp := certFingerprint(certs[0])
			if !sameFingerprint(d.Fingerprint, fp) {
				p.trust = &Trust{Kind: "certificate", Fingerprint: fp}
				return nil
			}
			p.cert = certs[0]
		}
		roots = x509.NewCertPool()
		roots.AddCert(p.cert)
	}
	if rem := s.o.Remote; rem != nil {
		step(1)
		step(2)
		return rem.Fail(d.Address)
	}
	if err := s.dialS3(ctx, d, roots); err != nil {
		return err
	}
	step(1)
	c := s.s3Client(d, p.secret, roots)
	folder := d.prefix()
	held, err := c.keys(ctx, folder+"snapshots/")
	if err != nil {
		return s3Why(d, err, false)
	}
	p.count = len(held)
	step(2)
	key := folder + testName()
	data := testData()
	if _, err := c.do(ctx, "PUT", key, nil, data); err != nil {
		return s3Why(d, err, true)
	}
	got, err := c.do(ctx, "GET", key, nil, nil)
	if _, derr := c.do(ctx, "DELETE", key, nil, nil); err == nil && derr != nil {
		err = derr
	}
	if err != nil {
		return s3Why(d, err, true)
	}
	if !bytes.Equal(got, data) {
		return failed("what was written didn't read back the same", nil)
	}
	return nil
}

func (s *Store) testSSH(ctx context.Context, p *probe, step func(int)) error {
	d := p.r.SSH
	key, err := s.hostKey(ctx, d)
	if err != nil {
		return err
	}
	fp := ssh.FingerprintSHA256(key)
	switch {
	case d.Fingerprint == fp:
	case p.saved:
		return &reachError{reason: restic.HostKey}
	default:
		p.trust = &Trust{Kind: "host_key", Fingerprint: fp}
		return nil
	}
	p.r.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	step(1)
	if s.o.Remote != nil {
		step(2)
		return nil
	}
	if p.password != "" {
		if err := s.installKey(ctx, d, key, p.password); err != nil {
			return err
		}
	}
	signer, err := s.signer()
	if err != nil {
		return err
	}
	c, err := s.signIn(ctx, d, key, ssh.PublicKeys(signer))
	if reasonOf(err) == restic.Auth && p.password != "" {
		return failed("the key was added, but "+d.Host+" still refuses it: check that only "+d.User+" can write to its home folder and .ssh", err)
	}
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	step(2)
	f, err := openSFTP(c)
	if err != nil {
		return err
	}
	defer f.close()
	if err := f.mkdirAll(d.Folder); err != nil {
		return failed(d.Folder+" can't be made on "+d.Host, err)
	}
	name := path.Join(d.Folder, testName())
	data := testData()
	if err := f.writeFile(name, data, 0o600); err != nil {
		_ = f.remove(name)
		return failed(d.User+" can't write to "+d.Folder+" on "+d.Host, err)
	}
	got, err := f.readFile(name)
	_ = f.remove(name)
	if err != nil {
		return failed(d.User+" can't read "+d.Folder+" on "+d.Host, err)
	}
	if !bytes.Equal(got, data) {
		return failed("what was written didn't read back the same", nil)
	}
	held, err := f.names(path.Join(d.Folder, "snapshots"))
	if err != nil {
		return err
	}
	p.count = len(held)
	if free, ok := f.free(d.Folder); ok {
		p.free = &free
	}
	return nil
}

// look asks restic whether a backup is there, with the owner's extra
// options. Without the destination's own key, a backup that the key
// doesn't open is still one there.
func (s *Store) look(ctx context.Context, p *probe) (bool, error) {
	tmp, err := s.tempDir()
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	keyFile := filepath.Join(tmp, "key")
	if p.r.ID != "" && fileExists(s.keyFile(p.r.ID)) {
		keyFile = s.keyFile(p.r.ID)
	} else if err := writeFile(keyFile, []byte(newKey()+"\n")); err != nil {
		return false, err
	}
	certFile := filepath.Join(tmp, "ca.pem")
	if p.cert != nil {
		if err := writeFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.cert.Raw})); err != nil {
			return false, err
		}
	}
	knownHosts := s.knownHostsFile()
	if p.r.Kind == SSH && !p.saved {
		knownHosts = filepath.Join(tmp, "known_hosts")
		if err := s.writeKnownHosts([]*record{p.r}, knownHosts); err != nil {
			return false, err
		}
	}
	_, err = s.o.Restic.Open(ctx, s.repoWith(p.r, keyFile, p.secret, certFile, knownHosts))
	confirmed := p.r.KeySaved != nil
	switch restic.KindOf(err) {
	case restic.NoRepository:
		if !confirmed {
			return false, nil
		}
	case restic.WrongPassword:
		if !confirmed {
			return true, nil
		}
	}
	return err == nil, err
}
