package dest

import (
	"cmp"
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
)

// Created is the contract's DestinationCreated.
type Created struct {
	Destination Destination `json:"destination"`
	// RecoveryKey is the key made for a new backup there, shown this once.
	RecoveryKey string       `json:"recovery_key,omitempty"`
	Held        []HeldBackup `json:"held,omitempty"`
}

// HeldBackup is the contract's HeldBackup.
type HeldBackup struct {
	BackupID   string       `json:"backup_id"`
	Name       string       `json:"name"`
	Host       string       `json:"host"`
	ThisServer bool         `json:"this_server"`
	Holds      []HeldSource `json:"holds"`
	Count      int          `json:"count"`
	First      time.Time    `json:"first"`
	Last       time.Time    `json:"last"`
}

// HeldSource is the contract's HeldSource.
type HeldSource struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// taken refuses a name or a place another destination has; the caller
// holds s.mu.
func (s *Store) taken(in *Input, except string) error {
	for _, r := range s.recs {
		if r.ID == except {
			continue
		}
		if strings.EqualFold(r.Name, in.Name) {
			return refuse.Conflict("There's already a destination called " + r.Name + ".")
		}
		if r.where() == in.where() {
			return refuse.Conflict(r.Name + " is already a destination there.")
		}
	}
	return nil
}

// Create adds a destination: a new backup there, not confirmed until the
// owner has saved its recovery key, or with in.RecoveryKey the backup
// already there, ready at once.
func (s *Store) Create(ctx context.Context, in NewInput) (Created, error) {
	if err := in.clean(); err != nil {
		return Created{}, err
	}
	if in.Kind == S3 && in.S3.SecretAccessKey == "" {
		return Created{}, refuse.Invalid("Fill in the secret key.")
	}
	s.changing.Lock()
	defer s.changing.Unlock()
	s.mu.Lock()
	err := s.taken(&in.Input, "")
	id := slug(in.Name)
	// Keys left there by a destination the settings no longer have may be the
	// only ones there are.
	used := func(id string) bool {
		_, err := os.Lstat(s.secretDir(id))
		return err == nil || slices.ContainsFunc(s.recs, func(r *record) bool { return r.ID == id })
	}
	for n := 2; err == nil && used(id); n++ {
		id = slug(in.Name) + "-" + strconv.Itoa(n)
	}
	s.mu.Unlock()
	if err != nil {
		return Created{}, err
	}
	r := &record{ID: id, Input: in.clone()}
	if r.Kind == Disk {
		if err := s.makes(r.dir()); err != nil {
			return Created{}, err
		}
	}
	if err := s.trusted(ctx, r, nil, s.certFile(id)); err != nil {
		return Created{}, err
	}
	if err := s.writeSecrets(r); err != nil {
		_ = os.RemoveAll(s.secretDir(id))
		return Created{}, err
	}
	out := Created{}
	if in.RecoveryKey != "" {
		snaps, err := s.connect(ctx, r, s.keyFile(id), s.certFile(id), in.RecoveryKey)
		if err == nil {
			err = s.found(r, snaps)
		}
		if err != nil {
			_ = os.RemoveAll(s.secretDir(id))
			return Created{}, err
		}
		out.Held = s.held(snaps)
	} else {
		out.RecoveryKey = newKey()
		if err := writeKey(s.keyFile(id), out.RecoveryKey); err != nil {
			_ = os.RemoveAll(s.secretDir(id))
			return Created{}, err
		}
	}
	s.mu.Lock()
	s.recs = append(s.recs, r)
	if err := errors.Join(s.keep(r), s.save()); err != nil {
		s.recs = s.recs[:len(s.recs)-1]
		s.mu.Unlock()
		_ = os.RemoveAll(s.secretDir(id))
		return Created{}, err
	}
	out.Destination = s.view(r)
	s.mu.Unlock()
	s.publish("destination.changed", id)
	return out, nil
}

// Open returns the work of looking at the backup already at in with its
// recovery key, without adding a destination; its result is the contract's
// OpenedDestination.
func (s *Store) Open(in NewInput) (operations.Task, error) {
	if err := in.clean(); err != nil {
		return nil, err
	}
	switch {
	case in.RecoveryKey == "":
		return nil, refuse.Invalid("Fill in the recovery key.")
	case in.Kind == S3 && in.S3.SecretAccessKey == "":
		return nil, refuse.Invalid("Fill in the secret key.")
	}
	r := &record{Input: in.clone()}
	if r.Kind == S3 {
		r.S3.SecretAccessKey, r.secret = "", r.S3.SecretAccessKey
	}
	return func(ctx context.Context, progress func(int, string)) (any, error) {
		progress(0, "Opening the backup there")
		tmp, err := s.tempDir()
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		cert := filepath.Join(tmp, "ca.pem")
		if err := s.trusted(ctx, r, nil, cert); err != nil {
			return nil, err
		}
		snaps, err := s.connect(ctx, r, filepath.Join(tmp, "key"), cert, in.RecoveryKey)
		if err != nil {
			return nil, err
		}
		held := s.held(snaps)
		slices.SortStableFunc(held, func(a, b HeldBackup) int { return b.Last.Compare(a.Last) })
		return map[string]any{"held": held}, nil
	}, nil
}

// trusted checks that the server r names still shows the fingerprint the
// owner trusted, and keeps what it showed: the SSH host key, or the
// certificate saved to certFile. saved is the destination
// as it was, whose trust stands while the fingerprint is unchanged.
func (s *Store) trusted(ctx context.Context, r, saved *record, certFile string) error {
	switch {
	case r.Kind == SSH:
		if saved != nil && r.SSH.Fingerprint == saved.SSH.Fingerprint {
			r.HostKey = saved.HostKey
			return nil
		}
		if r.SSH.Fingerprint == "" {
			return refuse.Invalid("Test it first, and trust the server's fingerprint.")
		}
		key, err := s.hostKey(ctx, r.SSH)
		if err != nil {
			return s.unavailable(r, err)
		}
		if ssh.FingerprintSHA256(key) != r.SSH.Fingerprint {
			return refuse.Conflict(r.SSH.Host + " doesn't show the trusted fingerprint. Test it again.")
		}
		r.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	case r.Kind == S3 && r.S3.Connection == ConnOwn:
		if saved != nil && saved.S3.Connection == ConnOwn && sameFingerprint(r.S3.Fingerprint, saved.S3.Fingerprint) {
			return nil
		}
		if r.S3.Fingerprint == "" {
			return refuse.Invalid("Test it first, and trust its certificate.")
		}
		certs, err := s.presented(ctx, r.S3.Address)
		if err != nil {
			return s.unavailable(r, err)
		}
		if !sameFingerprint(r.S3.Fingerprint, certFingerprint(certs[0])) {
			return refuse.Conflict(r.S3.Address + " doesn't show the trusted certificate. Test it again.")
		}
		r.S3.Fingerprint = certFingerprint(certs[0])
		return writeFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs[0].Raw}))
	case r.Kind == Disk && s.o.Places != nil:
		pl, ok := s.o.Places.Place(r.Disk.Place)
		if !ok {
			return refuse.Invalid("There's no pool or disk at " + r.Disk.Place + " now.")
		}
		r.Disk.Label, r.Disk.USB, r.Disk.FileSystem = pl.Label, pl.USB, pl.FileSystem
	}
	return nil
}

// writeSecrets moves r's S3 secret key, when it has a new one, out of its
// details and into its file.
func (s *Store) writeSecrets(r *record) error {
	if r.Kind != S3 {
		return nil
	}
	if secret := r.S3.SecretAccessKey; secret != "" {
		r.S3.SecretAccessKey, r.secret = "", secret
		if err := writeFile(s.secretFile(r.ID), []byte(secret+"\n")); err != nil {
			return fmt.Errorf("saving the secret key: %w", err)
		}
	}
	if r.S3.Connection != ConnOwn {
		_ = os.Remove(s.certFile(r.ID))
	}
	return nil
}

// connect opens the backup already at r with the key the owner typed, keeps
// the key that opened it in keyFile, and returns the snapshots there.
func (s *Store) connect(ctx context.Context, r *record, keyFile, certFile, typed string) ([]restic.Snapshot, error) {
	tmp, err := s.tempDir()
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	known := filepath.Join(tmp, "known_hosts")
	if err := s.writeKnownHosts([]*record{r}, known); err != nil {
		return nil, err
	}
	if r.Kind == SSH {
		if _, err := s.signer(); err != nil {
			return nil, err
		}
	}
	repo := s.repoWith(r, keyFile, r.secret, certFile, known)
	for _, key := range keyGuesses(typed) {
		if err = writeKey(keyFile, key); err != nil {
			return nil, err
		}
		if _, err = s.o.Restic.Open(ctx, repo); restic.KindOf(err) != restic.WrongPassword {
			break
		}
	}
	switch restic.KindOf(err) {
	case restic.WrongPassword:
		return nil, refuse.Invalid("That recovery key doesn't open the backup there.")
	case restic.NoRepository:
		return nil, refuse.Conflict("There's no backup there to connect to.")
	}
	if err != nil {
		return nil, s.unavailable(r, err)
	}
	snaps, err := s.o.Restic.Snapshots(ctx, repo, nil)
	if err != nil {
		return nil, s.unavailable(r, err)
	}
	return snaps, nil
}

// found has r hold snaps, and records the backups they are of.
func (s *Store) found(r *record, snaps []restic.Snapshot) error {
	now := s.o.Now().UTC()
	r.KeySaved = &now
	r.Figures.Held, r.Figures.HeldElsewhere = s.Count(snaps)
	if n := len(snaps); n > 0 {
		last := snaps[n-1].Time.UTC()
		r.Figures.LastBackup = &last
	}
	return s.Found(snaps)
}

// Found records the ids of the backups snaps are of, so that no backup made
// here is given one.
func (s *Store) Found(snaps []restic.Snapshot) error {
	if s.o.Jobs == nil {
		return nil
	}
	var ids []string
	for _, sn := range snaps {
		if id := runOf(sn).backup; id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return s.o.Jobs.Used(ids)
}

// Count is how many backups snaps are, and how many of them another server
// made.
func (s *Store) Count(snaps []restic.Snapshot) (held, elsewhere int) {
	seen := map[backupRun]bool{}
	for _, sn := range snaps {
		k := runOf(sn)
		if seen[k] {
			continue
		}
		seen[k] = true
		held++
		if k.host != s.o.Host {
			elsewhere++
		}
	}
	return held, elsewhere
}

func (s *Store) backupName(id string) (string, bool) {
	if s.o.Jobs == nil {
		return "", false
	}
	return s.o.Jobs.BackupName(id)
}

// backupRun is one run of a backup: a snapshot of each of its sources,
// all taking the run's start as their time. It is what the owner counts
// as a backup.
type backupRun struct {
	backup, host string
	at           int64
}

func runOf(sn restic.Snapshot) backupRun {
	k := backupRun{at: sn.Time.Unix(), host: sn.Host}
	for _, t := range sn.Tags {
		if b, ok := strings.CutPrefix(t, "backup:"); ok {
			k.backup = b
			break
		}
	}
	return k
}

// held groups snapshots, oldest first, by the server and the backup they are
// of, counting its runs; those without a backup's tag are left out.
func (s *Store) held(snaps []restic.Snapshot) []HeldBackup {
	out := []HeldBackup{}
	at := map[backupRun]int{}
	seen := map[backupRun]bool{}
	for _, sn := range snaps {
		k := runOf(sn)
		if k.backup == "" {
			continue
		}
		of := backupRun{backup: k.backup, host: k.host}
		i, ok := at[of]
		if !ok {
			h := HeldBackup{BackupID: k.backup, Name: k.backup, Host: k.host, ThisServer: k.host == s.o.Host, Holds: []HeldSource{}, First: sn.Time.UTC()}
			if name, known := s.backupName(k.backup); known && h.ThisServer {
				h.Name = name
			}
			i = len(out)
			at[of] = i
			out = append(out, h)
		}
		if src, ok := sourceOf(sn); ok && !slices.Contains(out[i].Holds, src) {
			out[i].Holds = append(out[i].Holds, src)
		}
		if !seen[k] {
			seen[k] = true
			out[i].Count++
			out[i].Last = sn.Time.UTC()
		}
	}
	rank := map[string]int{"settings": 0, "system": 0, "app": 1, "folder": 2}
	for _, h := range out {
		slices.SortStableFunc(h.Holds, func(a, b HeldSource) int {
			return cmp.Or(rank[a.Kind]-rank[b.Kind], strings.Compare(a.Name, b.Name))
		})
	}
	return out
}

// sourceOf is what a snapshot is of, by its tags.
func sourceOf(sn restic.Snapshot) (HeldSource, bool) {
	src := HeldSource{}
	if len(sn.Paths) > 0 {
		src.Name = sn.Paths[0]
	}
	for _, t := range sn.Tags {
		switch {
		case t == jobs.SettingsTag:
			src.Kind = "settings"
			return src, true
		case t == jobs.SystemTag:
			src.Kind = "system"
			return src, true
		case strings.HasPrefix(t, "app:"):
			return HeldSource{Kind: "app", Name: strings.TrimPrefix(strings.TrimPrefix(t, "app:"), "container:")}, true
		case strings.HasPrefix(t, jobs.VMPrefix):
			return HeldSource{Kind: "vm", Name: strings.TrimPrefix(t, jobs.VMPrefix)}, true
		case strings.HasPrefix(t, "folder:"):
			src.Kind = "folder"
		}
	}
	return src, src.Kind != ""
}

// Update changes a destination's name, login and advanced options; where
// it is stays. A secret left out is kept.
func (s *Store) Update(ctx context.Context, id string, in Input) (Destination, error) {
	if err := in.clean(); err != nil {
		return Destination{}, err
	}
	s.changing.Lock()
	defer s.changing.Unlock()
	s.mu.Lock()
	old, err := s.find(id)
	var kept record
	if err == nil {
		kept = *old
		kept.Input = old.clone()
		err = s.taken(&in, id)
	}
	s.mu.Unlock()
	if err != nil {
		return Destination{}, err
	}
	if kept.Kind != in.Kind || kept.where() != in.where() {
		return Destination{}, refuse.Invalid("Where a destination is can't be changed. Add a new one instead.")
	}
	r := kept
	r.Input = in.clone()
	switch {
	case r.Kind == Disk:
		r.Disk.Label, r.Disk.USB, r.Disk.FileSystem = kept.Disk.Label, kept.Disk.USB, kept.Disk.FileSystem
	case r.Kind == SSH && r.SSH.Fingerprint == "":
		r.SSH.Fingerprint = kept.SSH.Fingerprint
	case r.Kind == S3 && r.S3.Connection == ConnOwn && r.S3.Fingerprint == "":
		r.S3.Fingerprint = kept.S3.Fingerprint
	}
	if err := s.trusted(ctx, &r, &kept, s.certFile(id)); err != nil {
		return Destination{}, err
	}
	if err := s.writeSecrets(&r); err != nil {
		return Destination{}, err
	}
	s.mu.Lock()
	*old = r
	err = s.save()
	_, waited := s.reach[id]
	delete(s.reach, id)
	d := s.view(old)
	s.mu.Unlock()
	if err != nil {
		return Destination{}, err
	}
	s.publish("destination.changed", id)
	if waited && s.o.Runner != nil {
		s.o.Runner.Reached(id)
	}
	return d, nil
}

// Remove returns the work of removing a destination: its definition and
// secrets go, the jobs that use it let it go, and with deleteStored what
// is stored there is deleted first.
func (s *Store) Remove(id string, deleteStored bool) (operations.Task, error) {
	s.mu.Lock()
	r, err := s.find(id)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if deleteStored && s.o.Runner == nil {
		return nil, refuse.Conflict("What is stored there can't be deleted from here yet.")
	}
	if s.busyNow(id) {
		return nil, refuse.Conflict(r.Name + " is in use now. Remove it once that has finished.")
	}
	return func(ctx context.Context, progress func(int, string)) (any, error) {
		s.changing.Lock()
		defer s.changing.Unlock()
		if deleteStored && r.KeySaved != nil {
			progress(0, "Deleting what is stored at "+r.Name)
			if err := s.o.Runner.DeleteStored(ctx, id); err != nil {
				return nil, err
			}
		}
		if s.o.Jobs != nil {
			if err := s.o.Jobs.Detach(id); err != nil {
				return nil, err
			}
		}
		s.mu.Lock()
		s.recs = slices.DeleteFunc(s.recs, func(x *record) bool { return x.ID == id })
		delete(s.busy, id)
		delete(s.reach, id)
		delete(s.away, id)
		err := errors.Join(s.save(), s.o.Repo.Q().DeleteDestination(ctx, id))
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if s.o.Runner != nil {
			s.o.Runner.Removed(id)
		}
		if err := os.RemoveAll(s.secretDir(id)); err != nil {
			return nil, fmt.Errorf("removing %s's secrets: %w", id, err)
		}
		s.publish("destination.removed", id)
		return nil, nil
	}, nil
}

// RecoveryKey returns a destination's recovery key.
func (s *Store) RecoveryKey(id string) (string, error) {
	s.mu.Lock()
	_, err := s.find(id)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(s.keyFile(id))
	if err != nil {
		return "", fmt.Errorf("reading %s's recovery key: %w", id, err)
	}
	if key := strings.TrimSpace(string(b)); key != "" {
		return key, nil
	}
	return "", refuse.Conflict("The recovery key on the boot device is empty. Use the one that was saved.")
}

// ConfirmKey records that the owner saved the recovery key, or with
// passphrase replaces it with their own, and makes the new backup there.
// It takes the chunker parameters of the first destination it can open,
// so that copies between any two store each file once. When it fails, the key
// the owner was shown stays the one.
func (s *Store) ConfirmKey(ctx context.Context, id, passphrase string) (Destination, error) {
	s.changing.Lock()
	defer s.changing.Unlock()
	s.mu.Lock()
	r, err := s.find(id)
	var kept record
	var others []*record
	if err == nil {
		kept = *r
		for _, o := range s.recs {
			if o.ID != id && o.KeySaved != nil && s.compatible(o, r) {
				others = append(others, o)
			}
		}
	}
	s.mu.Unlock()
	if err != nil {
		return Destination{}, err
	}
	if kept.KeySaved != nil {
		return Destination{}, refuse.Conflict("Its recovery key is already confirmed.")
	}
	if away, why := s.isAway(&kept); away {
		return Destination{}, refuse.Conflict(kept.Name + " can't be set up now: " + why + ".")
	}
	// A backup made with a key that isn't the one shown could never be opened.
	key, err := s.RecoveryKey(id)
	if err != nil || !isMade(key) {
		return Destination{}, errors.Join(refuse.Conflict("The recovery key of "+kept.Name+" can't be read from the boot device any more. Remove "+kept.Name+" and add it again."), err)
	}
	made := false
	if passphrase = strings.TrimSpace(passphrase); passphrase != "" {
		if utf8.RuneCountInString(passphrase) < 20 {
			return Destination{}, refuse.Invalid("Your passphrase needs at least 20 characters.")
		}
		if err := writeKey(s.keyFile(id), passphrase); err != nil {
			return Destination{}, err
		}
		defer func() {
			if !made {
				if err := writeKey(s.keyFile(id), key); err != nil {
					slog.Error("putting back a recovery key", "destination", id, "err", err)
				}
			}
		}()
	}
	repo, err := s.repo(&kept)
	if err != nil {
		return Destination{}, err
	}
	_, err = s.o.Restic.Open(ctx, repo)
	switch k := restic.KindOf(err); {
	case err == nil || k == restic.WrongPassword:
		return Destination{}, refuse.Conflict("There's already a backup there. Connect to it instead, with its recovery key.")
	case k != restic.NoRepository:
		return Destination{}, s.unavailable(&kept, err)
	}
	if err := s.initRepo(ctx, &kept, repo, others); err != nil {
		return Destination{}, err
	}
	made = true
	s.mu.Lock()
	now := s.o.Now().UTC()
	r.KeySaved = &now
	err = s.save()
	d := s.view(r)
	s.mu.Unlock()
	if err != nil {
		return Destination{}, err
	}
	s.publish("destination.changed", id)
	return d, nil
}

func (s *Store) initRepo(ctx context.Context, r *record, repo restic.Repo, others []*record) error {
	if r.Kind == Disk {
		if err := s.makes(r.dir()); err != nil {
			return err
		}
	}
	if len(others) == 0 {
		_, err := s.o.Restic.Init(ctx, repo)
		return s.unavailableOrNil(r, err)
	}
	for _, o := range others {
		if away, _ := s.isAway(o); away {
			continue
		}
		from, err := s.repo(o)
		if err != nil {
			continue
		}
		if _, err := s.o.Restic.Open(ctx, from); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		_, err = s.o.Restic.InitFrom(ctx, repo, from)
		return s.unavailableOrNil(r, err)
	}
	return refuse.Conflict(others[0].Name + " can't be reached now. A new destination is set up to match it, so that copies between them store each file once. Try again when it can be reached.")
}

func (s *Store) unavailableOrNil(r *record, err error) error {
	if err == nil {
		return nil
	}
	return s.unavailable(r, err)
}

// Measure asks an SSH server how much room is left there and keeps it;
// the runner calls it after a run.
func (s *Store) Measure(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	kept, err := s.copyOf(id)
	if err != nil || kept.Kind != SSH || kept.HostKey == "" || s.o.Remote != nil {
		return err
	}
	f, done, err := s.sftpTo(ctx, &kept)
	if err != nil {
		return err
	}
	defer done()
	if free, ok := f.free(kept.SSH.Folder); ok {
		return s.Record(id, func(fg *Figures) { fg.Free = &free })
	}
	return nil
}

func (s *Store) copyOf(id string) (record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.find(id)
	if err != nil {
		return record{}, err
	}
	return *r, nil
}

// sftpTo signs in to a destination's server with this server's key.
func (s *Store) sftpTo(ctx context.Context, r *record) (*sftpClient, func(), error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(r.HostKey))
	if err != nil {
		return nil, nil, err
	}
	signer, err := s.signer()
	if err != nil {
		return nil, nil, err
	}
	c, err := s.signIn(ctx, r.SSH, key, ssh.PublicKeys(signer))
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	f, err := openSFTP(c)
	if err != nil {
		stop()
		_ = c.Close()
		return nil, nil, err
	}
	return f, func() {
		f.close()
		stop()
		_ = c.Close()
	}, nil
}
