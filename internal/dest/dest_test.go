package dest

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/restic"
)

type fakePlaces map[string]Place

func (f fakePlaces) Makes(string) error { return nil }

func (f fakePlaces) Place(p string) (Place, bool) {
	pl, ok := f[p]
	return pl, ok
}

type fakeJobs struct {
	names    map[string]string
	using    []Using
	detached []string
	used     []string
}

func (f *fakeJobs) BackupName(id string) (string, bool) {
	n, ok := f.names[id]
	return n, ok
}
func (f *fakeJobs) Using(string) []Using { return f.using }
func (f *fakeJobs) Detach(id string) error {
	f.detached = append(f.detached, id)
	return nil
}

func (f *fakeJobs) Used(ids []string) error {
	f.used = append(f.used, ids...)
	return nil
}

type fakeRunner struct{ deleted, reached, removed []string }

func (f *fakeRunner) DeleteStored(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return nil
}
func (f *fakeRunner) Reached(id string) { f.reached = append(f.reached, id) }
func (f *fakeRunner) Removed(id string) { f.removed = append(f.removed, id) }

type world struct {
	s      *Store
	rs     *restic.Fake
	places fakePlaces
	jobs   *fakeJobs
	runner *fakeRunner
	mnt    string
	dir    string
	db     *repotest.Store
}

func newWorld(t *testing.T) *world {
	t.Helper()
	mnt := t.TempDir()
	usb := filepath.Join(mnt, "disks", "wd")
	pool := filepath.Join(mnt, "tank")
	for _, d := range []string{usb, pool} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w := &world{
		rs:     &restic.Fake{},
		places: fakePlaces{usb: {Label: "WD Elements 22 TB", USB: true, FileSystem: "xfs"}, pool: {Label: "Tank pool", FileSystem: "zfs"}},
		jobs:   &fakeJobs{names: map[string]string{"this-server": "This server"}},
		runner: &fakeRunner{},
		mnt:    mnt,
		dir:    t.TempDir(),
	}
	w.s = w.open(t)
	return w
}

// open opens the destinations kept in w.dir; again is a restart.
func (w *world) open(t *testing.T) *Store {
	t.Helper()
	w.db = repotest.Open(t, w.dir)
	s, err := New(Options{Config: w.db.Config, Repo: w.db.Repo, Secrets: filepath.Join(w.dir, "config", "secrets"), Temp: filepath.Join(w.dir, "tmp"),
		Restic: w.rs, Feed: w.db.Feed, Places: w.places, Jobs: w.jobs, Runner: w.runner, Server: "Tower", Host: "tower-k7qd"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// kept is what the settings and the database hold.
func (w *world) kept(t *testing.T) string {
	t.Helper()
	var b []byte
	for _, f := range []string{"config/config.json", "state.db", "state.db-wal"} {
		data, err := os.ReadFile(filepath.Join(w.dir, f))
		if err != nil && f != "state.db-wal" {
			t.Fatal(err)
		}
		b = append(b, data...)
	}
	return string(b)
}

func (w *world) disk(name, place, folder string) Input {
	return Input{Name: name, Kind: Disk, Disk: &DiskDetails{Place: filepath.Join(w.mnt, place), Folder: folder}}
}

// runWork runs an operation's work, returning its result and the progress
// messages it gave, or the error that kept it from starting.
func runWork(work operations.Task, err error) (map[string]any, []string, error) {
	if err != nil {
		return nil, nil, err
	}
	var msgs []string
	res, err := work(context.Background(), func(_ int, m string) { msgs = append(msgs, m) })
	got, _ := res.(map[string]any)
	return got, msgs, err
}

func detail(err error) string {
	if err == nil {
		return ""
	}
	return refuse.Words(err)
}

func TestNewKey(t *testing.T) {
	k := newKey()
	if !regexp.MustCompile(`^([2-9A-HJ-NP-Z]{4} ){7}[2-9A-HJ-NP-Z]{4}$`).MatchString(k) || newKey() == k {
		t.Errorf("%q", k)
	}
	for _, c := range []struct {
		typed string
		want  []string
	}{
		{"k7qf9mzd2xwpht4r88cnvj3elb6yqa5s", []string{"K7QF 9MZD 2XWP HT4R 88CN VJ3E LB6Y QA5S", "k7qf9mzd2xwpht4r88cnvj3elb6yqa5s"}},
		{" K7QF 9MZD 2XWP HT4R 88CN VJ3E LB6Y QA5S ", []string{"K7QF 9MZD 2XWP HT4R 88CN VJ3E LB6Y QA5S"}},
		{"my own long passphrase here", []string{"my own long passphrase here"}},
	} {
		if got := keyGuesses(c.typed); !slices.Equal(got, c.want) {
			t.Errorf("%q: %q", c.typed, got)
		}
	}
}

func TestHardGate(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	out, err := w.s.Create(ctx, NewInput{Input: w.disk("USB disk", "disks/wd", "backups")})
	if err != nil {
		t.Fatal(err)
	}
	d := out.Destination
	if d.ID != "usb-disk" || d.State != NotConfirmed || d.PackSize != 32 || d.Compression != "auto" || len(out.RecoveryKey) != 39 ||
		d.Disk.Label != "WD Elements 22 TB" || !d.Disk.USB || d.Capacity == nil {
		t.Fatalf("%+v %q", d, out.RecoveryKey)
	}
	if _, err := w.s.Repo(d.ID); refuse.Problem(err).Status != http.StatusConflict {
		t.Errorf("an unconfirmed destination's repo: %v", err)
	}
	if k, _ := w.s.RecoveryKey(d.ID); k != out.RecoveryKey {
		t.Errorf("key %q", k)
	}
	if fi, err := os.Stat(w.s.keyFile(d.ID)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", fi, err)
	}

	got, err := w.s.ConfirmKey(ctx, d.ID, "")
	if err != nil || got.State != Ready || got.KeySaved == nil {
		t.Fatalf("%+v %v", got, err)
	}
	repo, err := w.s.Repo(d.ID)
	if err != nil || repo.Dir != filepath.Join(w.mnt, "disks/wd/backups") || repo.PackSize != 32 {
		t.Fatalf("%+v %v", repo, err)
	}
	if _, err := w.s.ConfirmKey(ctx, d.ID, ""); err == nil {
		t.Error("confirmed twice")
	}

	// The second takes the first's chunker parameters.
	out2, err := w.s.Create(ctx, NewInput{Input: w.disk("Tank", "tank", "backups")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.ConfirmKey(ctx, out2.Destination.ID, "short"); err == nil {
		t.Error("a short passphrase")
	}
	if _, err := w.s.ConfirmKey(ctx, out2.Destination.ID, "a passphrase of my own, long enough"); err != nil {
		t.Fatal(err)
	}
	if k, _ := w.s.RecoveryKey(out2.Destination.ID); k != "a passphrase of my own, long enough" {
		t.Errorf("own passphrase %q", k)
	}
	calls := w.rs.Calls()
	if !slices.Contains(calls, "init local:"+repo.Dir) || !slices.Contains(calls, "open local:"+repo.Dir) ||
		!slices.Contains(calls, "init local:"+filepath.Join(w.mnt, "tank/backups")) {
		t.Errorf("%q", calls)
	}
	if strings.Contains(w.kept(t), out.RecoveryKey) {
		t.Error("a recovery key in the settings or the database")
	}
	if ids := w.s.IDs(); !slices.Equal(ids, []string{"usb-disk", "tank"}) {
		t.Errorf("%q", ids)
	}
	if f := w.s.LocalFolders(); len(f) != 2 {
		t.Errorf("%q", f)
	}
}

func TestCreateRefuses(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.s.Create(ctx, NewInput{Input: w.disk("USB disk", "disks/wd", "backups")}); err != nil {
		t.Fatal(err)
	}
	extra := w.disk("Other", "tank", "x")
	extra.ExtraOptions = "--password-file /x"
	noPlace := w.disk("Other", "nowhere", "x")
	for name, c := range map[string]struct {
		in   Input
		want string
	}{
		"same name":    {w.disk("usb DISK", "tank", "b"), "There's already a destination called USB disk."},
		"same place":   {w.disk("Other", "disks/wd", "backups/"), "USB disk is already a destination there."},
		"taken option": {extra, "--password-file is set by this server itself, so it can't be an extra option."},
		"no name":      {w.disk(" ", "tank", "b"), "Give it a name."},
		"no place":     {noPlace, "There's no pool or disk at " + filepath.Join(w.mnt, "nowhere") + " now."},
		"no folder":    {w.disk("Other", "tank", "/"), "Choose a folder on it."},
		"http on b2": {Input{Name: "B2", Kind: S3, S3: &S3Details{Provider: "b2", Address: "s3.x", Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s", Connection: ConnHTTP}},
			"Only MinIO or another can use a certificate of its own or HTTP."},
		"two kinds": {Input{Name: "X", Kind: Disk, Disk: &DiskDetails{Place: "/mnt/x", Folder: "b"}, SSH: &SSHDetails{Host: "h", User: "u", Folder: "f"}},
			"Fill in where it is, for its kind only."},
		"ssh untrusted": {Input{Name: "NAS", Kind: SSH, SSH: &SSHDetails{Host: "nas", User: "u", Folder: "f"}}, "Test it first, and trust the server's fingerprint."},
	} {
		if _, err := w.s.Create(ctx, NewInput{Input: c.in}); detail(err) != c.want {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestConnect(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	dir := filepath.Join(w.mnt, "disks/wd/old")
	w.rs.Password = func(string) string { return "any" }
	old := restic.Repo{Dir: dir, PasswordFile: w.s.keyFile("old-backups")}
	if _, err := w.rs.Init(ctx, old); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 3, 2, 3, 0, 0, 0, time.UTC)
	// Films' one run read two folders.
	for i, c := range []struct {
		host, path string
		day        int
		tags       []string
	}{
		{"tower-k7qd", "/boot", 0, []string{"backup:this-server", "folder:boot", "unraid:settings"}},
		{"tower-k7qd", "/mnt/user/appdata", 1, []string{"backup:this-server", "app:container:plex"}},
		{"tower-k7qd", "/boot", 1, []string{"backup:this-server", "folder:boot", "unraid:settings"}},
		{"other-server", "/mnt/user/films", 2, []string{"backup:films", "folder:ab"}},
		{"other-server", "/mnt/user/clips", 2, []string{"backup:films", "folder:cd"}},
	} {
		if _, err := w.rs.Backup(ctx, old, []string{c.path}, restic.BackupOptions{Tags: c.tags, Host: c.host, Time: day.AddDate(0, 0, c.day)}, nil); err != nil {
			t.Fatal(i, err)
		}
	}

	// A test without the key finds a backup there.
	res, msgs, err := runWork(w.s.Test(TestInput{Destination: w.disk("Old backups", "disks/wd", "old")}))
	if err != nil || res["existing"] != true || res["count"] != 0 {
		t.Errorf("%v %v", res, err)
	}
	if !slices.Equal(msgs, []string{"Open WD Elements 22 TB › old", "Write a test file", "Read it back", "Look for an existing backup"}) {
		t.Errorf("%q", msgs)
	}

	out, err := w.s.Create(ctx, NewInput{Input: w.disk("Old backups", "disks/wd", "old"), RecoveryKey: "any"})
	if err != nil {
		t.Fatal(err)
	}
	d := out.Destination
	if d.State != Ready || d.KeySaved == nil || d.Held != 3 || d.HeldElsewhere != 1 || !d.LastBackup.Equal(day.AddDate(0, 0, 2)) || out.RecoveryKey != "" {
		t.Errorf("%+v", d)
	}
	want := []HeldBackup{
		{BackupID: "this-server", Name: "This server", Host: "tower-k7qd", ThisServer: true, Count: 2, First: day, Last: day.AddDate(0, 0, 1),
			Holds: []HeldSource{{"settings", "/boot"}, {"app", "plex"}}},
		{BackupID: "films", Name: "films", Host: "other-server", Count: 1, First: day.AddDate(0, 0, 2), Last: day.AddDate(0, 0, 2),
			Holds: []HeldSource{{"folder", "/mnt/user/clips"}, {"folder", "/mnt/user/films"}}},
	}
	if !reflect.DeepEqual(out.Held, want) {
		t.Errorf("%+v", out.Held)
	}
	if !slices.Equal(w.jobs.used, []string{"this-server", "films"}) {
		t.Errorf("ids in use: %q", w.jobs.used)
	}

	// Looking at it adds nothing.
	before := w.s.IDs()
	res, _, err = runWork(w.s.Open(NewInput{Input: w.disk("Tank", "disks/wd", "old"), RecoveryKey: "any"}))
	if err != nil {
		t.Fatal(err)
	}
	if held := res["held"].([]HeldBackup); len(held) != 2 || held[0].BackupID != "films" {
		t.Errorf("%+v", held)
	}
	if left, _ := os.ReadDir(filepath.Join(w.dir, "tmp")); len(left) != 0 || !slices.Equal(w.s.IDs(), before) {
		t.Errorf("left behind: %v, %q", left, w.s.IDs())
	}
	if _, err := w.s.Open(NewInput{Input: w.disk("Tank", "disks/wd", "old")}); detail(err) != "Fill in the recovery key." {
		t.Errorf("%v", err)
	}

	// A key that doesn't open it.
	w.rs.Fail = func(op string, _ restic.Repo) error {
		if op == "open" {
			return &restic.Error{Op: op, Kind: restic.WrongPassword}
		}
		return nil
	}
	if _, err := w.s.Create(ctx, NewInput{Input: w.disk("Tank", "tank", "b"), RecoveryKey: "wrong"}); detail(err) != "That recovery key doesn't open the backup there." {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(w.s.secretDir("tank")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused one's secrets: %v", err)
	}
}

func TestAwayAndFigures(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	out, _ := w.s.Create(ctx, NewInput{Input: w.disk("USB disk", "disks/wd", "backups")})
	id := out.Destination.ID
	if _, err := w.s.ConfirmKey(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	stored := int64(1360)
	if err := w.s.Record(id, func(f *Figures) { f.Stored, f.Held = &stored, 13 }); err != nil {
		t.Fatal(err)
	}
	w.s.SetBusy(id, ReceivingBackup)
	w.s.Reach(id, &restic.Error{Kind: restic.Unreachable, Reason: restic.Network})
	if d, _ := w.s.Get(id); d.State != ReceivingBackup || d.Problem != "" || *d.Stored != 1360 || d.Held != 13 {
		t.Errorf("%+v", d)
	}
	if why := w.s.Why(id); why == "" {
		t.Error("no why while busy")
	}
	w.s.Reach(id, nil)
	w.s.SetBusy(id, Ready)

	w.s.Recheck()
	delete(w.places, filepath.Join(w.mnt, "disks/wd"))
	w.s.Recheck()
	d, _ := w.s.Get(id)
	if d.State != Away || d.Problem != "not mounted" || d.LastSeen == nil || d.Stored != nil || d.Free != nil {
		t.Errorf("%+v", d)
	}
	if _, _, err := runWork(w.s.TestSaved(id)); detail(err) != "Not mounted." {
		t.Errorf("%v", err)
	}

	// Reloaded after a restart.
	if d, _ := w.open(t).Get(id); d.Held != 13 || d.KeySaved == nil || d.State != Away || d.LastSeen == nil {
		t.Errorf("reloaded: %+v", d)
	}
}

func TestTestSaved(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	out, _ := w.s.Create(ctx, NewInput{Input: w.disk("USB disk", "disks/wd", "backups")})
	id := out.Destination.ID
	// Not confirmed: the folder is empty.
	if res, _, err := runWork(w.s.TestSaved(id)); err != nil || res["existing"] != false {
		t.Errorf("%v %v", res, err)
	}
	if _, err := w.s.ConfirmKey(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if res, _, err := runWork(w.s.TestSaved(id)); err != nil || res["existing"] != true || !slices.Contains(w.runner.reached, id) {
		t.Errorf("%v %v", res, err)
	}
	w.rs.Fail = func(op string, _ restic.Repo) error {
		return &restic.Error{Op: op, Kind: restic.NoRepository}
	}
	if _, _, err := runWork(w.s.TestSaved(id)); detail(err) != "The backups that were there are gone." {
		t.Errorf("%v", err)
	}
	if d, _ := w.s.Get(id); d.State != Unreachable || d.Problem != "the backups that were there are gone" {
		t.Errorf("%+v", d)
	}
}

func TestUpdateAndRemove(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	in := Input{Name: "B2", Kind: S3, S3: &S3Details{Provider: "b2", Address: "s3.eu-central-003.backblazeb2.com", Bucket: "b", Folder: "/server/", AccessKeyID: "a1", SecretAccessKey: "k9Xw2vQh7LmT3pRz8sNd4fYb6cJe1aGu"}}
	out, err := w.s.Create(ctx, NewInput{Input: in})
	if err != nil {
		t.Fatal(err)
	}
	id := out.Destination.ID
	if s3 := out.Destination.S3; !s3.SecretSet || s3.SecretAccessKey != "" || s3.Folder != "server" || s3.Connection != ConnHTTPS {
		t.Errorf("%+v", s3)
	}

	in.S3.SecretAccessKey = ""
	in.S3.AccessKeyID = "a2"
	in.PackSize, in.ExtraOptions = 128, "-o s3.connections=8"
	d, err := w.s.Update(ctx, id, in)
	if err != nil || d.S3.AccessKeyID != "a2" || !d.S3.SecretSet || d.PackSize != 128 {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := w.s.ConfirmKey(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	repo, _ := w.s.Repo(id)
	if repo.S3.SecretKey != "k9Xw2vQh7LmT3pRz8sNd4fYb6cJe1aGu" || repo.Extra != "-o s3.connections=8" {
		t.Errorf("%+v", repo.S3)
	}
	if repo, err := w.open(t).Repo(id); err != nil || repo.S3.SecretKey != "k9Xw2vQh7LmT3pRz8sNd4fYb6cJe1aGu" || repo.S3.AccessKey != "a2" {
		t.Errorf("after a restart: %+v %v", repo.S3, err)
	}
	if strings.Contains(w.kept(t), "k9Xw2vQh7LmT3pRz8sNd4fYb6cJe1aGu") {
		t.Error("a secret key in the settings or the database")
	}
	in.S3.Bucket = "other"
	if _, err := w.s.Update(ctx, id, in); detail(err) != "Where a destination is can't be changed. Add a new one instead." {
		t.Errorf("%v", err)
	}

	w.jobs.using = []Using{{BackupID: "docs", Name: "Documents and photos"}}
	sh, err := w.s.Sheet(id, false)
	if err != nil || sh.SecretAccessKey != "k9Xw"+strings.Repeat("·", 25)+"aGu" || sh.Repository != "s3:https://s3.eu-central-003.backblazeb2.com/b/server" ||
		sh.Tag != "backup:docs" || sh.Server != "Tower" || sh.Printed.IsZero() || len(sh.Backups) != 1 || sh.RecoveryKey == "" {
		t.Errorf("%+v %v", sh, err)
	}
	if sh, _ := w.s.Sheet(id, true); sh.SecretAccessKey != "k9Xw2vQh7LmT3pRz8sNd4fYb6cJe1aGu" {
		t.Errorf("%q", sh.SecretAccessKey)
	}

	w.s.SetBusy(id, Tidying)
	if _, err := w.s.Remove(id, false); err == nil {
		t.Error("removed while busy")
	}
	w.s.SetBusy(id, Ready)
	if _, _, err := runWork(w.s.Remove(id, true)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.runner.deleted, []string{id}) || !slices.Equal(w.jobs.detached, []string{id}) {
		t.Errorf("%v %v", w.runner.deleted, w.jobs.detached)
	}
	if _, err := w.s.Get(id); err == nil || fileExists(w.s.secretDir(id)) {
		t.Errorf("still there: %v", err)
	}
}

func TestCanCopy(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s3 := func(name, access string) string {
		out, err := w.s.Create(ctx, NewInput{Input: Input{Name: name, Kind: S3, S3: &S3Details{Provider: "aws", Address: name + ".example", Bucket: "b", AccessKeyID: access, SecretAccessKey: "s"}}})
		if err != nil {
			t.Fatal(err)
		}
		return out.Destination.ID
	}
	a, b, c := s3("a", "k1"), s3("b", "k1"), s3("c", "k2")
	out, _ := w.s.Create(ctx, NewInput{Input: w.disk("USB disk", "disks/wd", "backups")})
	if err := w.s.CanCopy(a, b); err != nil {
		t.Error(err)
	}
	if err := w.s.CanCopy(out.Destination.ID, c); err != nil {
		t.Error(err)
	}
	if err := w.s.CanCopy(a, c); !strings.HasPrefix(detail(err), "a and c are both S3 storage with different logins") {
		t.Errorf("%v", err)
	}
}

func TestWhy(t *testing.T) {
	ssh := &record{Input: Input{Kind: SSH, SSH: &SSHDetails{Host: "nas", Port: 2222, User: "backup"}}}
	s3 := &record{Input: Input{Kind: S3, S3: &S3Details{Address: "minio.home:9000", Connection: ConnOwn}}}
	s := &Store{}
	for _, c := range []struct {
		r    *record
		err  error
		want string
	}{
		{ssh, &restic.Error{Kind: restic.Unreachable, Reason: restic.DNS}, "the address nas can't be found"},
		{ssh, &restic.Error{Kind: restic.Unreachable, Reason: restic.Refused}, "nothing answers at nas on port 2222"},
		{ssh, &restic.Error{Kind: restic.Unreachable, Reason: restic.Auth}, "signing in as backup was refused"},
		{ssh, &restic.Error{Kind: restic.Unreachable, Reason: restic.HostKey}, "the fingerprint of nas has changed since it was trusted"},
		{s3, &restic.Error{Kind: restic.Unreachable, Reason: restic.Certificate}, "the certificate of minio.home:9000 has changed since it was trusted"},
		{s3, &restic.Error{Kind: restic.Unreachable, Reason: restic.Auth}, "the access key was refused"},
		{s3, &restic.Error{Kind: restic.Unreachable, Reason: restic.Network}, "there's no answer from minio.home"},
		{s3, errors.New("something else"), "it can't be reached"},
	} {
		if got := s.why(c.r, c.err); got != c.want {
			t.Errorf("%v: %q", c.err, got)
		}
	}
	if got := sentence("the access key was refused"); got != "The access key was refused." {
		t.Error(got)
	}
}

// A passphrase that couldn't be used leaves the key the owner was shown.
func TestConfirmKeyFails(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	out, err := w.s.Create(ctx, NewInput{Input: w.disk("USB disk", "disks/wd", "backups")})
	if err != nil {
		t.Fatal(err)
	}
	id, usb := out.Destination.ID, filepath.Join(w.mnt, "disks", "wd")
	w.rs.Fail = func(op string, _ restic.Repo) error {
		if op == "init" {
			return &restic.Error{Op: op, Kind: restic.Unreachable, Message: "input/output error"}
		}
		return nil
	}
	if _, err := w.s.ConfirmKey(ctx, id, "a passphrase of my own, long enough"); err == nil {
		t.Error("confirmed")
	}
	if k, _ := w.s.RecoveryKey(id); k != out.RecoveryKey {
		t.Errorf("key is now %q", k)
	}
	w.rs.Fail = nil
	place := w.places[usb]
	delete(w.places, usb)
	if _, err := w.s.ConfirmKey(ctx, id, ""); refuse.Problem(err).Status != http.StatusConflict {
		t.Errorf("confirmed with the disk unplugged: %v", err)
	}
	w.places[usb] = place
	if _, err := w.s.ConfirmKey(ctx, id, ""); err != nil {
		t.Error(err)
	}
	if _, _, err := runWork(w.s.Remove(id, false)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.runner.removed, []string{id}) {
		t.Errorf("the runner forgot %q", w.runner.removed)
	}
}
