// Package dest keeps the destinations: one restic repository each, on a
// disk of this server, in S3-compatible storage or on a server over SSH,
// with its login, its recovery key and its options. Their details are in the
// settings, each secret in a file of its own beside them, and what runs learn
// there in the database. A new destination is not_confirmed, and Repo refuses
// it, until the owner confirms its recovery key is saved.
package dest

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ragequitninja/unrest/internal/folders"

	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/safefile"
)

type Kind string

const (
	Disk Kind = "disk"
	S3   Kind = "s3"
	SSH  Kind = "ssh"
)

// State is the contract's Destination.state.
type State string

const (
	Ready           State = "ready"
	ReceivingBackup State = "receiving_backup"
	ReceivingCopy   State = "receiving_copy"
	CopyingFrom     State = "copying_from"
	RestoringFrom   State = "restoring_from"
	Checking        State = "checking"
	Tidying         State = "tidying"
	Repairing       State = "repairing"
	Away            State = "away"
	Unreachable     State = "unreachable"
	NotConfirmed    State = "not_confirmed"
)

// Why a disk destination is Away, as its Problem.
const (
	NotMounted   = "not mounted"
	ArrayStopped = "the array is stopped"
)

var busyStates = []State{ReceivingBackup, ReceivingCopy, CopyingFrom, RestoringFrom, Checking, Tidying, Repairing}

// Destination is the contract's Destination.
type Destination struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Kind         Kind               `json:"kind"`
	Disk         *DiskDetails       `json:"disk,omitempty"`
	S3           *S3Details         `json:"s3,omitempty"`
	SSH          *SSHDetails        `json:"ssh,omitempty"`
	PackSize     int                `json:"pack_size"`
	Compression  restic.Compression `json:"compression"`
	ExtraOptions string             `json:"extra_options"`
	State        State              `json:"state"`
	Problem      string             `json:"problem,omitempty"`
	LastSeen     *time.Time         `json:"last_seen,omitempty"`
	Capacity     *int64             `json:"capacity,omitempty"`
	KeySaved     *time.Time         `json:"key_saved,omitempty"`
	Figures
}

// Figures are what runs learn about a destination, kept until the next
// one says otherwise.
type Figures struct {
	Stored *int64 `json:"stored,omitempty"`
	// Free is the room left: measured for SSH, read live for a disk.
	Free          *int64     `json:"free,omitempty"`
	Held          int        `json:"held"`
	HeldElsewhere int        `json:"held_elsewhere"`
	LastBackup    *time.Time `json:"last_backup,omitempty"`
	LastCheck     *Check     `json:"last_check,omitempty"`
	TidyDownload  *int64     `json:"tidy_download,omitempty"`
}

// Check is the contract's Check: the last check that ran to the end.
type Check struct {
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
	Percent int       `json:"percent"`
	Read    int64     `json:"read"`
	Damaged int       `json:"damaged,omitempty"`
}

// Place is a pool, an array disk or another disk mounted on this server.
type Place struct {
	// Label is the place as the owner knows it, such as "WD Elements 22 TB".
	Label      string
	USB        bool
	FileSystem string
}

// Places says what is mounted on this server; package folders fills it in.
type Places interface {
	// Place describes the pool or disk at path, false when none is
	// mounted there now.
	Place(path string) (Place, bool)
	// Makes refuses a folder whose making would make a new share.
	Makes(path string) error
}

// Jobs is what the backup and copy jobs say about destinations; package
// jobs fills it in.
type Jobs interface {
	// BackupName is the name of the backup with id, false when this server
	// has none.
	BackupName(id string) (string, bool)
	// Using lists the backups that go to the destination and those copied
	// to it.
	Using(destID string) []Using
	// Detach leaves the backups that go to the destination with none, and
	// removes the copies from or to it.
	Detach(destID string) error
	// Used records backup ids found at a destination, which no backup made
	// here may be given.
	Used(ids []string) error
}

// Using is a backup that ends up at a destination.
type Using struct {
	BackupID string
	Name     string
	// From is the destination it is copied from, empty when it goes there
	// itself.
	From string
}

// Runner is the runner's side of destinations.
type Runner interface {
	// DeleteStored deletes everything stored at the destination.
	DeleteStored(ctx context.Context, destID string) error
	// Reached runs what waited for the destination to be reachable.
	Reached(destID string)
	// Removed forgets the destination.
	Removed(destID string)
}

// Options are a Store's dependencies. Places, Jobs and Runner may be nil:
// then every place counts as mounted, no backup uses a destination, and
// what is stored can't be deleted.
type Options struct {
	// Config keeps what the owner set, Repo what runs learn.
	Config *config.Store
	Repo   *repository.Repository
	// Secrets is the folder of the keys, certificates and known hosts, which
	// ssh and restic read.
	Secrets string
	// Temp is where a test keeps what restic must read from a file.
	Temp   string
	Restic restic.Engine
	Feed   *feed.Feed
	Places Places
	Jobs   Jobs
	Runner Runner
	// Stopped is whether the array is, which is then why a pool isn't there.
	Stopped bool
	// Server is this server's name, for the recovery sheet; Host is the id
	// its backups carry.
	Server, Host string
	// Dial reaches S3 storage and SSH servers; nil dials for real.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Remote, when set, stands in for every S3 storage and SSH server.
	Remote *Remote
	// Files is where disk destinations' folders are; nil is this machine.
	Files folders.Host
	Now   func() time.Time
}

// Remote is what the fake host has in place of the network: a server that
// shows Key and Cert, and takes any login unless Fail has an error for its
// address.
type Remote struct {
	Key  ssh.PublicKey
	Cert *x509.Certificate
	Fail func(addr string) error
}

// Store holds the destinations.
type Store struct {
	o Options

	mu    sync.Mutex
	recs  []*record
	busy  map[string]State
	reach map[string]string // why each one last couldn't be reached
	away  map[string]bool
	// changing takes creating, confirming and removing one at a time.
	changing sync.Mutex
	sshKeyMu sync.Mutex
}

// record is a destination as it is kept. Its S3 secret key is in secret,
// never in Input.
type record struct {
	ID string
	Input
	secret string
	// HostKey is the SSH server's trusted key, as authorized_keys has it.
	HostKey  string
	KeySaved *time.Time
	LastSeen *time.Time
	Figures  Figures
}

// New loads the destinations.
func New(o Options) (*Store, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Dial == nil {
		d := &net.Dialer{Timeout: 20 * time.Second}
		o.Dial = d.DialContext
	}
	if o.Files == nil {
		o.Files = folders.System{}
	}
	s := &Store{o: o, busy: map[string]State{}, reach: map[string]string{}, away: map[string]bool{}}
	var err error
	if s.recs, err = s.load(); err != nil {
		return nil, fmt.Errorf("reading the destinations: %w", err)
	}
	return s, nil
}

func (s *Store) publish(typ, id string) {
	s.o.Feed.Publish(typ, id, map[string]string{"id": id})
}

func (s *Store) find(id string) (*record, error) {
	for _, r := range s.recs {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, refuse.Missing("No destination " + id + ".")
}

func (s *Store) secretDir(id string) string  { return filepath.Join(s.o.Secrets, "destinations", id) }
func (s *Store) keyFile(id string) string    { return filepath.Join(s.secretDir(id), "key") }
func (s *Store) certFile(id string) string   { return filepath.Join(s.secretDir(id), "ca.pem") }
func (s *Store) secretFile(id string) string { return filepath.Join(s.secretDir(id), "s3_secret") }

// writeFile writes a file whole, readable by root only, unless it is as it
// should be: the boot device is written as little as can be.
func writeFile(path string, data []byte) error {
	if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, data) {
		return nil
	}
	return safefile.Write(path, data, 0o600)
}

// writeKey writes a recovery key and reads it back: without it nothing in the
// backups can be read.
func writeKey(path, key string) error {
	if err := writeFile(path, []byte(key+"\n")); err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != key+"\n" {
		return errors.Join(refuse.Conflict("The recovery key couldn't be kept on the boot device. Check the boot device, then try again."), err)
	}
	return nil
}

// tempDir is where a test keeps what restic must read from a file.
func (s *Store) tempDir() (string, error) {
	if err := os.MkdirAll(s.o.Temp, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(s.o.Temp, "dest-")
}

// List returns the destinations in the order they were added.
func (s *Store) List() []Destination {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Destination, 0, len(s.recs))
	for _, r := range s.recs {
		out = append(out, s.view(r))
	}
	return out
}

// Get returns one destination.
func (s *Store) Get(id string) (Destination, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.find(id)
	if err != nil {
		return Destination{}, err
	}
	return s.view(r), nil
}

// view is r as the contract shows it; the caller holds s.mu.
func (s *Store) view(r *record) Destination {
	d := Destination{
		ID: r.ID, Name: r.Name, Kind: r.Kind, PackSize: r.PackSize, Compression: r.Compression,
		ExtraOptions: r.ExtraOptions, KeySaved: r.KeySaved, Figures: r.Figures, State: Ready,
	}
	switch r.Kind {
	case Disk:
		disk := *r.Disk
		d.Disk = &disk
	case S3:
		s3 := *r.S3
		s3.SecretSet = r.secret != ""
		d.S3 = &s3
	case SSH:
		ssh := *r.SSH
		d.SSH = &ssh
	}
	away, why := s.isAway(r)
	switch {
	case r.KeySaved == nil:
		d.State = NotConfirmed
	case s.busy[r.ID] != "":
		d.State = s.busy[r.ID]
	case away:
		d.State, d.Problem = Away, why
		d.LastSeen = r.LastSeen
		if d.LastSeen == nil {
			d.LastSeen = r.Figures.LastBackup
		}
	case s.reach[r.ID] != "":
		d.State, d.Problem = Unreachable, s.reach[r.ID]
	}
	if away {
		d.Stored = nil
	} else if r.Kind == Disk {
		if c, free, err := s.space(r.dir()); err == nil {
			d.Capacity, d.Free = &c, &free
		}
	}
	return d
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// isAway reports whether r is a disk destination whose pool or disk isn't
// mounted now, and why in the owner's words.
func (s *Store) isAway(r *record) (bool, string) {
	if r.Kind != Disk || s.o.Places == nil {
		return false, ""
	}
	if _, ok := s.o.Places.Place(r.Disk.Place); ok {
		return false, ""
	}
	if s.o.Stopped && !strings.HasPrefix(r.Disk.Place, "/mnt/disks/") {
		return true, ArrayStopped
	}
	return true, NotMounted
}

// Recheck looks again at which disks are mounted and publishes the
// destinations that came or went.
func (s *Store) Recheck() {
	s.mu.Lock()
	var changed []*record
	for _, r := range s.recs {
		away, _ := s.isAway(r)
		was, known := s.away[r.ID]
		s.away[r.ID] = away
		// The first look only learns how things are.
		if !known || away == was {
			continue
		}
		changed = append(changed, r)
		if away {
			now := s.o.Now().UTC()
			r.LastSeen = &now
		}
		if err := s.keep(r); err != nil {
			slog.Warn("saving when a destination was last there", "err", err)
		}
	}
	s.mu.Unlock()
	for _, r := range changed {
		s.publish("destination.changed", r.ID)
	}
}

// IDs lists the destinations' ids, in the order they were added.
func (s *Store) IDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, len(s.recs))
	for i, r := range s.recs {
		ids[i] = r.ID
	}
	return ids
}

// Name returns a destination's name, false when there is none with id.
func (s *Store) Name(id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.find(id)
	if err != nil {
		return "", false
	}
	return r.Name, true
}

// Kind returns a destination's kind, false when there is none with id.
func (s *Store) Kind(id string) (Kind, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.find(id)
	if err != nil {
		return "", false
	}
	return r.Kind, true
}

// Folder returns the folder on this server a disk destination keeps its
// backups in, false for any other.
func (s *Store) Folder(id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.find(id)
	if err != nil || r.Kind != Disk {
		return "", false
	}
	return r.dir(), true
}

// LocalFolders lists the folders on this server that disk destinations
// keep their backups in, so that no backup reads them.
func (s *Store) LocalFolders() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.recs {
		if r.Kind == Disk {
			out = append(out, r.dir())
		}
	}
	return out
}

func (r *record) dir() string { return filepath.Join(r.Disk.Place, r.Disk.Folder) }

// Repo returns how restic reaches a destination. It refuses one whose
// recovery key isn't confirmed saved.
func (s *Store) Repo(id string) (restic.Repo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.find(id)
	if err != nil {
		return restic.Repo{}, err
	}
	if r.KeySaved == nil {
		return restic.Repo{}, refuse.Conflict(r.Name + "'s recovery key isn't confirmed saved yet, so nothing uses it.")
	}
	return s.repo(r)
}

// repo is r's restic.Repo with its saved secrets.
func (s *Store) repo(r *record) (restic.Repo, error) {
	if r.Kind == S3 && r.secret == "" {
		return restic.Repo{}, fmt.Errorf("%s has no secret key", r.ID)
	}
	return s.repoWith(r, s.keyFile(r.ID), r.secret, s.certFile(r.ID), s.knownHostsFile()), nil
}

// repoWith is r's restic.Repo with the files and secret given.
func (s *Store) repoWith(r *record, keyFile, secret, certFile, knownHosts string) restic.Repo {
	repo := restic.Repo{PasswordFile: keyFile, PackSize: r.PackSize, Compression: r.Compression, Extra: r.ExtraOptions}
	switch r.Kind {
	case Disk:
		repo.Dir = r.dir()
	case S3:
		repo.S3 = &restic.S3{
			Endpoint: r.S3.Address, Bucket: r.S3.Bucket, Folder: r.S3.Folder, Region: r.S3.Region,
			AccessKey: r.S3.AccessKeyID, SecretKey: secret, PlainHTTP: r.S3.Connection == ConnHTTP,
		}
		if r.S3.Connection == ConnOwn {
			repo.S3.CACert = certFile
		}
	case SSH:
		repo.SFTP = &restic.SFTP{
			Host: r.SSH.Host, Port: r.SSH.Port, User: r.SSH.User, Folder: r.SSH.Folder,
			IdentityFile: s.identityFile(), KnownHostsFile: knownHosts,
		}
	}
	return repo
}

// CanCopy says whether one restic run can open both destinations, as a
// copy needs; when it can't, the error says so in the owner's words.
func (s *Store) CanCopy(from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.find(from)
	if err != nil {
		return err
	}
	b, err := s.find(to)
	if err != nil {
		return err
	}
	if !s.compatible(a, b) {
		return refuse.Conflict(fmt.Sprintf("%s and %s are both S3 storage with different logins, and one copy can't use both. Copy by way of a disk on this server instead.", a.Name, b.Name))
	}
	return nil
}

// compatible mirrors restic's rule: two S3 destinations need the same keys
// and region and no certificate of their own; SSH destinations all share
// this server's key and known hosts. The caller holds s.mu.
func (s *Store) compatible(a, b *record) bool {
	if a.Kind != S3 || b.Kind != S3 || a.ID == b.ID {
		return true
	}
	return a.S3.AccessKeyID == b.S3.AccessKeyID && a.secret == b.secret && a.S3.Region == b.S3.Region &&
		a.S3.Connection != ConnOwn && b.S3.Connection != ConnOwn
}

// Record changes what runs learned about a destination, keeps it and
// publishes the change.
func (s *Store) Record(id string, change func(*Figures)) error {
	s.mu.Lock()
	r, err := s.find(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	change(&r.Figures)
	err = s.keep(r)
	s.mu.Unlock()
	if err == nil {
		s.publish("destination.changed", id)
	}
	return err
}

// SetBusy says what a run is doing at a destination, Ready when it is done.
func (s *Store) SetBusy(id string, st State) {
	s.mu.Lock()
	if st == Ready {
		delete(s.busy, id)
	} else if slices.Contains(busyStates, st) {
		s.busy[id] = st
	}
	s.mu.Unlock()
	s.publish("destination.changed", id)
}

// Reach records how the last attempt to reach a destination went: nil
// when it worked, else restic's or the test's error.
func (s *Store) Reach(id string, err error) {
	s.mu.Lock()
	r, ferr := s.find(id)
	if ferr != nil {
		s.mu.Unlock()
		return
	}
	why := ""
	if err != nil {
		why = s.why(r, err)
	}
	changed := s.reach[id] != why
	if why == "" {
		delete(s.reach, id)
	} else {
		s.reach[id] = why
	}
	s.mu.Unlock()
	if changed {
		s.publish("destination.changed", id)
	}
}

// Why is why a destination couldn't be reached the last time, in the
// owner's words, "" when it could; unlike Problem, also while it is busy.
func (s *Store) Why(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reach[id]
}

// busyNow reports whether a run is using a destination.
func (s *Store) busyNow(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy[id] != ""
}
