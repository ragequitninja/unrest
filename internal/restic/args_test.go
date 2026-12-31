package restic

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	_ Engine = (*Exec)(nil)
	_ Engine = (*Fake)(nil)
)

var (
	local = Repo{Dir: "/mnt/disks/usb/backups", PasswordFile: "/boot/keys/usb.key"}
	s3    = Repo{
		S3: &S3{Endpoint: "s3.eu-west-1.amazonaws.com", Bucket: "nas", Folder: "/home/", Region: "eu-west-1",
			AccessKey: "AKIA", SecretKey: "s3cret"},
		PasswordFile: "/k/s3.key", PackSize: 32, Compression: CompressionMax,
	}
	minio = Repo{
		S3:           &S3{Endpoint: "10.0.0.5:9000", Bucket: "b", PlainHTTP: true, AccessKey: "m", SecretKey: "n", CACert: "/k/ca.pem"},
		PasswordFile: "/k/m.key",
	}
	sftp = Repo{
		SFTP:         &SFTP{Host: "fe80::1", Port: 2222, User: "bob", Folder: "/srv/backups", IdentityFile: "/k/id", KnownHostsFile: "/k/known_hosts"},
		PasswordFile: "/k/sftp.key", Extra: `-o sftp.connections=2 --limit-download=500`,
	}
)

const sshArgs = "sftp.args=-F /dev/null -i /k/id -o IdentitiesOnly=yes -o UserKnownHostsFile=/k/known_hosts -o StrictHostKeyChecking=yes -o BatchMode=yes -o ConnectTimeout=20 -o ServerAliveInterval=60"

func TestBuild(t *testing.T) {
	set := Settings{CacheDir: "/var/cache/restic", TempDir: "/mnt/pool/tmp", UploadLimit: 2048, Cores: 2}
	environ := []string{"PATH=/bin", "RESTIC_REPOSITORY=/elsewhere", "AWS_PROFILE=x", "TMPDIR=/tmp", "HOME=/root"}
	baseEnv := []string{"PATH=/bin", "HOME=/root", "RESTIC_PROGRESS_FPS=1", "TZ=UTC", "RESTIC_CACHE_DIR=/var/cache/restic", "TMPDIR=/mnt/pool/tmp"}
	for _, tc := range []struct {
		name       string
		r, from    *Repo
		background bool
		words      []string
		args       string
		env        []string
	}{
		{"version", nil, nil, false, []string{"version"}, "version --json", nil},
		{"local", &local, nil, false, []string{"snapshots"},
			"snapshots --json --repo=local:/mnt/disks/usb/backups",
			[]string{"RESTIC_PASSWORD_FILE=/boot/keys/usb.key"}},
		{"s3 background", &s3, nil, true, []string{"backup"},
			"backup --json --limit-upload=2048 --repo=s3:https://s3.eu-west-1.amazonaws.com/nas/home --pack-size=32 --compression=max -o s3.region=eu-west-1",
			[]string{"GOMAXPROCS=2", "RESTIC_PASSWORD_FILE=/k/s3.key", "AWS_ACCESS_KEY_ID=AKIA", "AWS_SECRET_ACCESS_KEY=s3cret"}},
		{"minio", &minio, nil, false, []string{"cat", "config"},
			"cat config --json --limit-upload=2048 --repo=s3:http://10.0.0.5:9000/b --cacert=/k/ca.pem",
			[]string{"RESTIC_PASSWORD_FILE=/k/m.key", "AWS_ACCESS_KEY_ID=m", "AWS_SECRET_ACCESS_KEY=n"}},
		{"sftp", &sftp, nil, false, []string{"ls"},
			"ls --json --limit-upload=2048 --repo=sftp://bob@[fe80::1]:2222//srv/backups -o " + sshArgs + " -o sftp.connections=2 --limit-download=500",
			[]string{"RESTIC_PASSWORD_FILE=/k/sftp.key"}},
		{"copy sftp to s3", &s3, &sftp, true, []string{"copy"},
			"copy --json --limit-upload=2048 --repo=s3:https://s3.eu-west-1.amazonaws.com/nas/home --pack-size=32 --compression=max -o s3.region=eu-west-1 --from-repo=sftp://bob@[fe80::1]:2222//srv/backups -o " + sshArgs + " -o sftp.connections=2 --limit-download=500",
			[]string{"GOMAXPROCS=2", "RESTIC_PASSWORD_FILE=/k/s3.key", "RESTIC_FROM_PASSWORD_FILE=/k/sftp.key", "AWS_ACCESS_KEY_ID=AKIA", "AWS_SECRET_ACCESS_KEY=s3cret"}},
		{"init from local", &s3, &local, false, []string{"init"},
			"init --json --limit-upload=2048 --repo=s3:https://s3.eu-west-1.amazonaws.com/nas/home --pack-size=32 --compression=max -o s3.region=eu-west-1 --from-repo=local:/mnt/disks/usb/backups",
			[]string{"RESTIC_PASSWORD_FILE=/k/s3.key", "RESTIC_FROM_PASSWORD_FILE=/boot/keys/usb.key", "AWS_ACCESS_KEY_ID=AKIA", "AWS_SECRET_ACCESS_KEY=s3cret"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := set.build(environ, tc.r, tc.from, tc.background, tc.words)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(c.args, " "); got != tc.args {
				t.Errorf("args\n got %s\nwant %s", got, tc.args)
			}
			want := append(slices.Clone(baseEnv), tc.env...)
			if !slices.Equal(c.env, want) {
				t.Errorf("env\n got %q\nwant %q", c.env, want)
			}
			for _, a := range c.args {
				if strings.Contains(a, "s3cret") {
					t.Errorf("secret on the command line: %s", a)
				}
			}
		})
	}
}

func TestBuildIncompatible(t *testing.T) {
	other := s3
	other.S3 = &S3{Endpoint: "e", Bucket: "b", AccessKey: "other", SecretKey: "s3cret", Region: "eu-west-1"}
	sameKeys := s3
	sameKeys.S3 = &S3{Endpoint: "e", Bucket: "b2", AccessKey: "AKIA", SecretKey: "s3cret", Region: "eu-west-1"}
	trusting := s3
	trusting.S3 = &S3{Endpoint: "e", Bucket: "b2", AccessKey: "AKIA", SecretKey: "s3cret", Region: "eu-west-1", CACert: "/k/ca.pem"}
	elsewhere := sftp
	elsewhere.SFTP = &SFTP{Host: "h", IdentityFile: "/k/other", KnownHostsFile: "/k/known_hosts"}
	for _, tc := range []struct {
		name     string
		to, from Repo
		ok       bool
	}{
		{"s3 keys", s3, other, false},
		{"s3 same keys", s3, sameKeys, true},
		{"s3 certificate", trusting, s3, false},
		{"sftp keys", sftp, elsewhere, false},
		{"local and s3", local, minio, true},
	} {
		_, err := Settings{}.build(nil, &tc.to, &tc.from, true, []string{"copy"})
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrIncompatible)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	c, _ := Settings{}.build(nil, &s3, &sameKeys, true, []string{"copy"})
	if n := strings.Count(strings.Join(c.args, " "), "s3.region"); n != 1 {
		t.Errorf("region passed %d times: %q", n, c.args)
	}
}

func TestOpArgs(t *testing.T) {
	when := time.Date(2026, 11, 2, 3, 0, 0, 0, time.FixedZone("", 3600))
	backup, _ := backupArgs([]string{"/mnt/user/docs", "-odd"}, BackupOptions{Tags: []string{"backup:1", "share:docs"}, Host: "nas", Excludes: []string{"*.tmp"}, Time: when, IgnoreInode: true, Force: true, Extra: "--read-concurrency 4 -x"})
	forget, _ := forgetArgs([]string{"backup:1"}, Keep{Daily: 7, Weekly: 4, Monthly: 12}, true)
	cp, _ := copyArgs(CopyOptions{Tags: []string{"backup:1", "backup:2"}, Extra: "--limit-download=500"})
	stats, _ := statsArgs(StatsOptions{Snapshots: []string{"abc"}})
	for _, tc := range []struct {
		got  []string
		want string
	}{
		{backup, "--tag=backup:1 --tag=share:docs --cleanup-cache --host=nas --ignore-inode --force --exclude=*.tmp --time=2026-11-02 02:00:00 --read-concurrency 4 -x -- /mnt/user/docs -odd"},
		{forget, "--tag=backup:1 --group-by=tags --keep-daily=7 --keep-weekly=4 --keep-monthly=12 --dry-run"},
		{cp, "--tag=backup:1 --tag=backup:2 --limit-download=500 --"},
		{pruneArgs(PruneOptions{MaxUnused: "unlimited", DryRun: true}), "--max-unused=unlimited --dry-run"},
		{checkArgs(0), ""},
		{checkArgs(2.5), "--read-data-subset=2.5%"},
		{checkArgs(100), "--read-data"},
		{restoreArgs("abc", []string{"/Photos/a[1].jpg"}, "/mnt/user/restored", RestoreOptions{Root: "/mnt/user/docs", Overwrite: "if-newer"}),
			`--target=/mnt/user/restored --include=/Photos/a\[1\].jpg --overwrite=if-newer -- abc:/mnt/user/docs`},
		{restoreArgs("abc", nil, "/x", RestoreOptions{DryRun: true, Updated: func(string) {}}), "--target=/x --dry-run --verbose=2 -- abc"},
		{stats, "--mode=restore-size -- abc"},
	} {
		if got := strings.Join(tc.got, " "); got != tc.want {
			t.Errorf("\n got %s\nwant %s", got, tc.want)
		}
	}
	if _, err := backupArgs([]string{"/x"}, BackupOptions{Extra: "--host=other"}); err == nil {
		t.Error("a backup took an option the daemon sets")
	}
	if _, err := copyArgs(CopyOptions{Extra: "--read-concurrency=4"}); err == nil {
		t.Error("a copy took an option of backup")
	}
	if _, err := backupArgs([]string{"/x"}, BackupOptions{Tags: []string{"share:a,b"}}); err == nil {
		t.Error("tag with a comma accepted")
	}
}

func TestSplitOptions(t *testing.T) {
	for _, tc := range []struct {
		in    string
		want  string
		bad   string
		taken bool
	}{
		{in: ``, want: ``},
		{in: `-o s3.storage-class=STANDARD_IA  --limit-download 100`, want: `-o|s3.storage-class=STANDARD_IA|--limit-download|100`},
		{in: `--http-user-agent "my nas" -os3.connections=8 -v`, want: `--http-user-agent|my nas|-os3.connections=8|-v`},
		{in: `--no-extra-verify`, want: `--no-extra-verify`},
		{in: `--retry-lock=5m`, bad: `--retry-lock`, taken: true},
		{in: `--json`, bad: `--json`, taken: true},
		{in: `-r /elsewhere`, bad: `-r`, taken: true},
		{in: `--password-file=/x`, bad: `--password-file`, taken: true},
		{in: `--tag x`, bad: `--tag`, taken: true},
		{in: `-o sftp.command=sh`, bad: `-o sftp.command`, taken: true},
		{in: `-o "SFTP.Command =sh"`, bad: `-o sftp.command`, taken: true},
		{in: `-vosftp.command=sh`, bad: `-vosftp.command=sh`},
		{in: `-vv --verbose=2`, want: `-vv|--verbose=2`},
		{in: `--option=s3.region=x`, bad: `--option s3.region`, taken: true},
		{in: `/etc`, bad: `/etc`},
		{in: `--read-concurrency 4`, bad: `--read-concurrency`},
		{in: `-o`, bad: `-o`},
		{in: `--http-user-agent "open`, bad: `"open`},
	} {
		got, err := SplitOptions(tc.in)
		var oe *OptionError
		switch {
		case tc.bad == "" && err != nil:
			t.Errorf("%q: %v", tc.in, err)
		case tc.bad == "" && strings.Join(got, "|") != tc.want:
			t.Errorf("%q: got %q", tc.in, got)
		case tc.bad != "" && (!errors.As(err, &oe) || oe.Option != tc.bad || oe.Taken != tc.taken):
			t.Errorf("%q: got %v %#v", tc.in, got, err)
		}
	}
}

func TestSplitBackupOptions(t *testing.T) {
	for _, tc := range []struct {
		in    string
		want  string
		bad   string
		taken bool
	}{
		{in: `--read-concurrency 4 --exclude-caches -x`, want: `--read-concurrency|4|--exclude-caches|-x`},
		{in: `--exclude-if-present=.nobackup -o s3.connections=8 -xv`, want: `--exclude-if-present=.nobackup|-o|s3.connections=8|-xv`},
		{in: `--read-concurrency`, bad: `--read-concurrency`},
		{in: `--exclude=*.iso`, bad: `--exclude`, taken: true},
		{in: `-H other`, bad: `-H`, taken: true},
		{in: `--force`, bad: `--force`, taken: true},
		{in: `--tag x`, bad: `--tag`, taken: true},
		{in: `--files-from /x`, bad: `--files-from`},
		{in: `--dry-run`, bad: `--dry-run`},
	} {
		got, err := SplitBackupOptions(tc.in)
		var oe *OptionError
		switch {
		case tc.bad == "" && err != nil:
			t.Errorf("%q: %v", tc.in, err)
		case tc.bad == "" && strings.Join(got, "|") != tc.want:
			t.Errorf("%q: got %q", tc.in, got)
		case tc.bad != "" && (!errors.As(err, &oe) || oe.Option != tc.bad || oe.Taken != tc.taken):
			t.Errorf("%q: got %v %#v", tc.in, got, err)
		}
	}
}

// TestRepairRuns runs the repairs on a stand-in for restic that writes down how
// it was called.
func TestRepairRuns(t *testing.T) {
	// $PWD has the links resolved: /var is /private/var on macOS.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls")
	bin := filepath.Join(dir, "restic")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$PWD|$*\" >> "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := New(Settings{Bin: bin, TempDir: dir})
	c := CheckResult{Errors: 3, BrokenPacks: []string{"p1", "p2"}, BrokenSnapshots: []string{"s1"}}
	ctx := context.Background()
	if _, err := e.RepairSnapshots(ctx, local, c.BrokenSnapshots, false); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(e.RepairIndex(ctx, local), e.RepairPacks(ctx, local, c.BrokenPacks), e.RepairPacks(ctx, local, nil)); err != nil {
		t.Fatal(err)
	}
	if err := e.ForgetSnapshots(context.Background(), local, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		wd, args, _ := strings.Cut(l, "|")
		args = strings.Replace(args, " --json --repo=local:/mnt/disks/usb/backups", "", 1)
		if strings.HasPrefix(wd, filepath.Join(dir, "repair-")) {
			args = "(in TempDir) " + args
		}
		got = append(got, args)
	}
	want := []string{
		"snapshots --no-lock",
		"repair snapshots --forget --no-cache -- s1",
		"repair snapshots --forget",
		"snapshots --no-lock",
		"repair index",
		"(in TempDir) repair packs -- p1 p2",
		"forget -- a b",
	}
	if !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "repair-*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// TestLocked has a stand-in for restic find the repository locked until it is
// told to unlock it.
func TestLocked(t *testing.T) {
	dir := t.TempDir()
	log, bin := filepath.Join(dir, "calls"), filepath.Join(dir, "restic")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$1" in unlock) touch ` + dir + `/free; exit 0;; esac
[ -e ` + dir + `/free ] && echo '{"message_type":"summary"}' && exit 0
echo '{"message_type":"exit_error","code":11,"message":"Fatal: unable to create lock in backend: repository is already locked by PID 1 on tower by root"}' >&2
exit 11
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var told []bool
	if _, err := New(Settings{Bin: bin}).Prune(OnWait(t.Context(), func(on bool) { told = append(told, on) }), local, PruneOptions{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	want := `prune --json --repo=local:/mnt/disks/usb/backups
unlock --json --repo=local:/mnt/disks/usb/backups
prune --json --repo=local:/mnt/disks/usb/backups --retry-lock=10m0s
`
	if string(b) != want || !slices.Equal(told, []bool{true, false, false}) {
		t.Errorf("\n got %s\nwant %s\ntold %v", b, want, told)
	}
}

func TestForgetWithin(t *testing.T) {
	args, err := forgetArgs([]string{"backup:1"}, Keep{Last: 1, Within: "7d", WithinWeekly: "28d", WithinMonthly: "12m", WithinYearly: "5y"}, false)
	want := "--tag=backup:1 --group-by=tags --keep-last=1 --keep-within=7d --keep-within-weekly=28d --keep-within-monthly=12m --keep-within-yearly=5y"
	if err != nil || strings.Join(args, " ") != want {
		t.Errorf("%q %v", args, err)
	}
	for s, ok := range map[string]bool{
		"7d": true, "12m": true, "1y6m": true, "36h": true, "2y0m": true,
		"": false, "0d": false, "7": false, "d": false, "-7d": false, "7 d": false, "7w": false, "1.5y": false, "9999999d": false,
	} {
		if _, err := parseDuration(s); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
	if _, err := forgetArgs(nil, Keep{WithinMonthly: "1 year"}, false); err == nil {
		t.Error("bad duration passed")
	}
}
