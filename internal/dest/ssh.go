package dest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/ragequitninja/unrest/internal/product"
	"github.com/ragequitninja/unrest/internal/restic"
)

func (s *Store) identityFile() string   { return filepath.Join(s.o.Secrets, "ssh", "id_ed25519") }
func (s *Store) knownHostsFile() string { return filepath.Join(s.o.Secrets, "ssh", "known_hosts") }

// signer returns this server's SSH key, made the first time it is needed.
func (s *Store) signer() (ssh.Signer, error) {
	s.sshKeyMu.Lock()
	defer s.sshKeyMu.Unlock()
	b, err := os.ReadFile(s.identityFile())
	if errors.Is(err, fs.ErrNotExist) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(priv, product.Name)
		if err != nil {
			return nil, err
		}
		b = pem.EncodeToMemory(block)
		sp, err := ssh.NewPublicKey(pub)
		if err != nil {
			return nil, err
		}
		line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + product.Name + "\n"
		if err := writeFile(s.identityFile()+".pub", []byte(line)); err != nil {
			return nil, fmt.Errorf("saving the SSH key: %w", err)
		}
		if err := writeFile(s.identityFile(), b); err != nil {
			return nil, fmt.Errorf("saving the SSH key: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("reading the SSH key: %w", err)
	}
	return ssh.ParsePrivateKey(b)
}

// SSHKey returns this server's public SSH key, as authorized_keys takes it.
func (s *Store) SSHKey() (string, error) {
	if _, err := s.signer(); err != nil {
		return "", err
	}
	b, err := os.ReadFile(s.identityFile() + ".pub")
	if err != nil {
		return "", fmt.Errorf("reading the SSH key: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// writeKnownHosts writes the trusted host keys of recs to path, for the
// ssh restic runs.
func (s *Store) writeKnownHosts(recs []*record, path string) error {
	var b bytes.Buffer
	for _, r := range recs {
		if r.Kind != SSH || r.HostKey == "" {
			continue
		}
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(r.HostKey))
		if err != nil {
			return fmt.Errorf("%s's host key: %w", r.ID, err)
		}
		b.WriteString(knownhosts.Line([]string{knownhosts.Normalize(r.SSH.addr())}, key) + "\n")
	}
	if err := writeFile(path, b.Bytes()); err != nil {
		return fmt.Errorf("saving the known hosts: %w", err)
	}
	return nil
}

// hostKeyAlgorithms put ed25519 first: its fingerprint is the one an owner
// is most likely to check against.
var hostKeyAlgorithms = []string{
	ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
}

var errStop = errors.New("stopped after the host key")

// hostKey connects to an SSH server and returns its host key, signing in
// as nobody.
func (s *Store) hostKey(ctx context.Context, d *SSHDetails) (ssh.PublicKey, error) {
	if rem := s.o.Remote; rem != nil {
		return rem.Key, rem.Fail(d.Host)
	}
	var key ssh.PublicKey
	_, err := s.sshClient(ctx, d, &ssh.ClientConfig{
		User:              d.User,
		HostKeyAlgorithms: hostKeyAlgorithms,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			key = k
			return errStop
		},
	})
	if key != nil {
		return key, nil
	}
	return nil, err
}

// signIn signs in to an SSH server whose host key is trusted, with auth.
func (s *Store) signIn(ctx context.Context, d *SSHDetails, trusted ssh.PublicKey, auth ...ssh.AuthMethod) (*ssh.Client, error) {
	algos := []string{trusted.Type()}
	if trusted.Type() == ssh.KeyAlgoRSA {
		// ssh-rsa as an algorithm is SHA-1, which servers refuse now.
		algos = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	c, err := s.sshClient(ctx, d, &ssh.ClientConfig{
		User:              d.User,
		Auth:              auth,
		HostKeyAlgorithms: algos,
		HostKeyCallback:   ssh.FixedHostKey(trusted),
	})
	if err != nil && strings.Contains(err.Error(), "unable to authenticate") {
		return nil, &reachError{reason: restic.Auth, err: err}
	}
	if err != nil && strings.Contains(err.Error(), "host key mismatch") {
		return nil, &reachError{reason: restic.HostKey, err: err}
	}
	return c, err
}

func (s *Store) sshClient(ctx context.Context, d *SSHDetails, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	conn, err := s.o.Dial(ctx, "tcp", d.addr())
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(30 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	c, chans, reqs, err := ssh.NewClientConn(conn, d.addr(), cfg)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

// installKey signs in with a password and adds this server's key to the
// account's authorized_keys, over SFTP so that accounts without a shell
// work too. The password goes no further.
func (s *Store) installKey(ctx context.Context, d *SSHDetails, trusted ssh.PublicKey, password string) error {
	answer := func(_, _ string, questions []string, _ []bool) ([]string, error) {
		a := make([]string, len(questions))
		for i := range a {
			a[i] = password
		}
		return a, nil
	}
	c, err := s.signIn(ctx, d, trusted, ssh.Password(password), ssh.KeyboardInteractive(answer))
	if reasonOf(err) == restic.Auth {
		return failed("the password for "+d.User+" was refused", err)
	}
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	pub, err := s.SSHKey()
	if err != nil {
		return err
	}
	f, err := openSFTP(c)
	if err != nil {
		return err
	}
	defer f.close()
	if err := f.mkdir(".ssh", 0o700); err != nil && !f.exists(".ssh") {
		return failed("this server's key can't be added to .ssh in "+d.User+"'s home folder", err)
	}
	have, err := f.readFile(".ssh/authorized_keys")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return failed("this server's key can't be added to .ssh/authorized_keys", err)
	}
	fields := strings.Fields(pub)
	for _, line := range strings.Split(string(have), "\n") {
		if w := strings.Fields(line); len(w) >= 2 && w[1] == fields[1] {
			return nil
		}
	}
	if len(have) > 0 && !bytes.HasSuffix(have, []byte("\n")) {
		have = append(have, '\n')
	}
	if err := f.writeFile(".ssh/authorized_keys", append(have, pub+"\n"...), 0o600); err != nil {
		return failed("this server's key can't be added to .ssh/authorized_keys", err)
	}
	return nil
}
