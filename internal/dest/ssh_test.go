package dest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// sshServer is an SSH server for one user, backup, whose password is pw,
// running the system's sftp-server in home.
type sshServer struct {
	addr string
	key  ssh.PublicKey
	home string
}

func sftpServer(t *testing.T) string {
	for _, p := range []string{"/usr/libexec/sftp-server", "/usr/lib/openssh/sftp-server", "/usr/lib/ssh/sftp-server"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skip("no sftp-server here")
	return ""
}

func newSSHServer(t *testing.T, home string) *sshServer {
	t.Helper()
	bin := sftpServer(t)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	hostKey, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == "backup" && string(pw) == "pw" {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			b, _ := os.ReadFile(filepath.Join(home, ".ssh/authorized_keys"))
			if c.User() == "backup" && bytes.Contains(b, []byte(strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))))) {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	cfg.AddHostKey(hostKey)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go serveSSH(conn, cfg, bin, home)
		}
	}()
	return &sshServer{addr: l.Addr().String(), key: hostKey.PublicKey(), home: home}
}

func serveSSH(conn net.Conn, cfg *ssh.ServerConfig, bin, home string) {
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, reqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range reqs {
				if req.Type != "subsystem" || !strings.HasSuffix(string(req.Payload), "sftp") {
					_ = req.Reply(false, nil)
					continue
				}
				_ = req.Reply(true, nil)
				cmd := exec.Command(bin)
				cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = home, ch, ch, ch.Stderr()
				_ = cmd.Run()
				_, _ = ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, 0))
				_ = ch.Close()
			}
		}()
	}
}

func TestSSH(t *testing.T) {
	home := t.TempDir()
	srv := newSSHServer(t, home)
	w := newWorld(t)
	w.s.o.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "nas.test:22" {
			return nil, &net.DNSError{Err: "no such host", Name: addr, IsNotFound: true}
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.addr)
	}
	ctx := context.Background()
	in := Input{Name: "Old NAS", Kind: SSH, SSH: &SSHDetails{Host: "nas.test", User: "backup", Folder: "backups/tower"}}
	fp := ssh.FingerprintSHA256(srv.key)

	res, msgs, err := runWork(w.s.Test(TestInput{Destination: in, Password: "pw"}))
	if err != nil || res["trust"].(*Trust).Fingerprint != fp || len(msgs) != 1 || msgs[0] != "Connect to nas.test on port 22" {
		t.Fatalf("%v %q %v", res, msgs, err)
	}
	in.SSH.Fingerprint = fp
	if _, _, err := runWork(w.s.Test(TestInput{Destination: in})); detail(err) != "Signing in as backup was refused." {
		t.Errorf("no key there yet: %v", err)
	}
	if _, _, err := runWork(w.s.Test(TestInput{Destination: in, Password: "nope"})); detail(err) != "The password for backup was refused." {
		t.Errorf("a wrong password: %v", err)
	}
	res, msgs, err = runWork(w.s.Test(TestInput{Destination: in, Password: "pw"}))
	if err != nil || res["existing"] != false || msgs[1] != "Install this server's key, signing in as backup with your password" {
		t.Fatalf("%v %q %v", res, msgs, err)
	}
	pub, _ := w.s.SSHKey()
	if b, _ := os.ReadFile(filepath.Join(home, ".ssh/authorized_keys")); string(b) != pub+"\n" || !strings.HasSuffix(pub, " unrest") {
		t.Errorf("authorized_keys %q", b)
	}
	if fi, err := os.Stat(filepath.Join(home, "backups/tower")); err != nil || !fi.IsDir() {
		t.Errorf("the folder: %v", err)
	}
	// Installing twice adds the key once.
	if _, _, err := runWork(w.s.Test(TestInput{Destination: in, Password: "pw"})); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".ssh/authorized_keys")); strings.Count(string(b), "unrest") != 1 {
		t.Errorf("authorized_keys %q", b)
	}

	out, err := w.s.Create(ctx, NewInput{Input: in})
	if err != nil {
		t.Fatal(err)
	}
	id := out.Destination.ID
	if _, err := w.s.ConfirmKey(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	repo, _ := w.s.Repo(id)
	if repo.SFTP.IdentityFile != w.s.identityFile() || repo.SFTP.Port != 22 || repo.SFTP.Folder != "backups/tower" {
		t.Errorf("%+v", repo.SFTP)
	}
	if b, _ := os.ReadFile(repo.SFTP.KnownHostsFile); !strings.HasPrefix(string(b), "nas.test ssh-ed25519 ") {
		t.Errorf("known hosts %q", b)
	}
	if _, _, err := runWork(w.s.TestSaved(id)); err != nil {
		t.Fatal(err)
	}
	if d, _ := w.s.Get(id); d.Free == nil || *d.Free <= 0 {
		t.Errorf("free %+v", d.Figures)
	}
	tower := filepath.Join(home, "backups/tower")
	key := filepath.Join(tower, "keys", strings.Repeat("a", 64))
	for _, p := range []string{filepath.Join(tower, "config"), key} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.s.Clear(ctx, id); err != nil || fileExists(key) || fileExists(filepath.Join(tower, "config")) {
		t.Errorf("clearing: %v", err)
	}

	other := newSSHServer(t, home)
	srv.addr = other.addr
	if _, _, err := runWork(w.s.TestSaved(id)); detail(err) != "The fingerprint of nas.test has changed since it was trusted." {
		t.Errorf("%v", err)
	}
	if d, _ := w.s.Get(id); d.State != Unreachable {
		t.Errorf("%+v", d)
	}
	if res, _, _ := runWork(w.s.Test(TestInput{Destination: in, ID: id})); res["trust"] == nil {
		t.Errorf("asked again under Edit: %v", res)
	}
}
