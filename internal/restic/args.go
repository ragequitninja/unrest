package restic

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Settings apply to every run.
type Settings struct {
	Bin      string
	CacheDir string
	// TempDir must be on disk: restic keeps packs there while it uploads
	// them, and /tmp is in memory.
	TempDir string
	// UploadLimit is in KiB/s, 0 for none. Only S3 and SFTP are held to it.
	UploadLimit int
	// Cores caps GOMAXPROCS for background runs, 0 for all.
	Cores int
	// Hostname names this server in restic's locks. restic takes a lock of
	// its own host's as left behind when no such process runs, which two
	// servers of one name would do to each other's.
	Hostname string
	// Priority is what background runs have of the CPU and the disks: low,
	// high, or anything else for a process's usual.
	Priority string
}

// call is one restic run, built without running anything.
type call struct {
	args []string
	env  []string
	// background runs are the ones nobody waits on: they get the core cap
	// and the priority.
	background bool
}

func (r Repo) location() string {
	switch {
	case r.S3 != nil:
		scheme := "https"
		if r.S3.PlainHTTP {
			scheme = "http"
		}
		loc := "s3:" + scheme + "://" + r.S3.Endpoint + "/" + r.S3.Bucket
		if f := strings.Trim(r.S3.Folder, "/"); f != "" {
			loc += "/" + f
		}
		return loc
	case r.SFTP != nil:
		port := r.SFTP.Port
		if port == 0 {
			port = 22
		}
		u := url.URL{
			Scheme: "sftp",
			User:   url.User(r.SFTP.User),
			Host:   net.JoinHostPort(r.SFTP.Host, strconv.Itoa(port)),
			Path:   "/" + r.SFTP.Folder,
		}
		return u.String()
	}
	return "local:" + r.Dir
}

// sshArgs keep ssh to the daemon's key and known hosts, never asking and
// never reading root's own ssh configuration.
func (s SFTP) sshArgs() string {
	return strings.Join([]string{
		"-F", "/dev/null",
		"-i", s.IdentityFile,
		"-o", "IdentitiesOnly=yes",
		"-o", "UserKnownHostsFile=" + s.KnownHostsFile,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=20",
		"-o", "ServerAliveInterval=60",
	}, " ")
}

// backendFlags are r's flags for its backend. restic takes them once per
// run, so a run that opens two repositories passes both through here.
func (r Repo) backendFlags() []string {
	var f []string
	if r.S3 != nil {
		if r.S3.Region != "" {
			f = append(f, "-o", "s3.region="+r.S3.Region)
		}
		if r.S3.CACert != "" {
			f = append(f, "--cacert="+r.S3.CACert)
		}
	}
	if r.SFTP != nil {
		f = append(f, "-o", "sftp.args="+r.SFTP.sshArgs())
	}
	return f
}

func compatible(a, b Repo) error {
	if a.S3 != nil && b.S3 != nil {
		x, y := *a.S3, *b.S3
		if x.AccessKey != y.AccessKey || x.SecretKey != y.SecretKey || x.Region != y.Region || x.CACert != y.CACert {
			return ErrIncompatible
		}
	}
	if a.SFTP != nil && b.SFTP != nil && (a.SFTP.IdentityFile != b.SFTP.IdentityFile || a.SFTP.KnownHostsFile != b.SFTP.KnownHostsFile) {
		return ErrIncompatible
	}
	return nil
}

// build makes the run of restic's command words for r, with from as the
// second repository of copy and init, and args after restic's own flags.
// r is nil for version.
func (s Settings) build(environ []string, r, from *Repo, background bool, words []string, args ...string) (call, error) {
	c := call{background: background}
	c.args = append(append(c.args, words...), "--json")
	c.env = cleanEnv(environ)
	// restic reads --time, and counts days, in its own time zone. The server's
	// can change while the daemon runs.
	c.env = append(c.env, "RESTIC_PROGRESS_FPS=1", "TZ=UTC")
	if s.CacheDir != "" {
		c.env = append(c.env, "RESTIC_CACHE_DIR="+s.CacheDir)
	}
	if s.TempDir != "" {
		c.env = append(c.env, "TMPDIR="+s.TempDir)
	}
	if background && s.Cores > 0 {
		c.env = append(c.env, "GOMAXPROCS="+strconv.Itoa(s.Cores))
	}
	if r == nil {
		c.args = append(c.args, args...)
		return c, nil
	}
	if s.UploadLimit > 0 && (r.S3 != nil || r.SFTP != nil) {
		c.args = append(c.args, "--limit-upload="+strconv.Itoa(s.UploadLimit))
	}
	c.args = append(c.args, "--repo="+r.location())
	c.env = append(c.env, "RESTIC_PASSWORD_FILE="+r.PasswordFile)
	if r.PackSize > 0 {
		c.args = append(c.args, "--pack-size="+strconv.Itoa(r.PackSize))
	}
	if r.Compression != "" {
		c.args = append(c.args, "--compression="+string(r.Compression))
	}
	c.args = append(c.args, r.backendFlags()...)
	s3 := r.S3
	repos := []*Repo{r}
	if from != nil {
		if err := compatible(*r, *from); err != nil {
			return call{}, err
		}
		c.args = append(c.args, "--from-repo="+from.location())
		c.env = append(c.env, "RESTIC_FROM_PASSWORD_FILE="+from.PasswordFile)
		// compatible made the flags of a second repository of the same kind
		// the same as r's.
		if (from.S3 == nil || r.S3 == nil) && (from.SFTP == nil || r.SFTP == nil) {
			c.args = append(c.args, from.backendFlags()...)
		}
		if s3 == nil {
			s3 = from.S3
		}
		repos = []*Repo{from, r}
	}
	if s3 != nil {
		c.env = append(c.env, "AWS_ACCESS_KEY_ID="+s3.AccessKey, "AWS_SECRET_ACCESS_KEY="+s3.SecretKey)
	}
	for _, x := range repos {
		extra, err := SplitOptions(x.Extra)
		if err != nil {
			return call{}, err
		}
		c.args = append(c.args, extra...)
	}
	c.args = append(c.args, args...)
	return c, nil
}

// cleanEnv drops what restic would read in place of what build sets, so a
// stray variable in the daemon's environment never picks a repository,
// password or key.
func cleanEnv(environ []string) []string {
	var env []string
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "RESTIC_") || strings.HasPrefix(k, "AWS_") || k == "GOMAXPROCS" || k == "TMPDIR" || k == "TZ" {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func tagFlags(tags []string) ([]string, error) {
	var f []string
	for _, t := range tags {
		// restic splits a --tag value on commas.
		if strings.Contains(t, ",") {
			return nil, fmt.Errorf("restic: tag %q has a comma", t)
		}
		f = append(f, "--tag="+t)
	}
	return f, nil
}

func backupArgs(paths []string, o BackupOptions) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("restic backup: no paths")
	}
	args, err := tagFlags(o.Tags)
	if err != nil {
		return nil, err
	}
	args = append(args, "--cleanup-cache")
	if o.Host != "" {
		args = append(args, "--host="+o.Host)
	}
	if o.IgnoreInode {
		args = append(args, "--ignore-inode")
	}
	if o.Force {
		args = append(args, "--force")
	}
	for _, e := range o.Excludes {
		args = append(args, "--exclude="+e)
	}
	if !o.Time.IsZero() {
		args = append(args, "--time="+o.Time.UTC().Format(time.DateTime))
	}
	extra, err := SplitBackupOptions(o.Extra)
	if err != nil {
		return nil, err
	}
	return append(append(append(args, extra...), "--"), paths...), nil
}

func copyArgs(o CopyOptions) ([]string, error) {
	args, err := tagFlags(o.Tags)
	if err != nil {
		return nil, err
	}
	extra, err := SplitOptions(o.Extra)
	if err != nil {
		return nil, err
	}
	return append(append(append(args, extra...), "--"), o.Snapshots...), nil
}

type duration struct{ years, months, days, hours int }

var durationRE = regexp.MustCompile(`^(?:[0-9]{1,6}[ymdh])+$`)

// parseDuration reads restic's duration syntax, refusing one that adds up
// to nothing, which restic would take as the rule not being set.
func parseDuration(s string) (duration, error) {
	if !durationRE.MatchString(s) {
		return duration{}, fmt.Errorf("restic: %q is not a duration such as 7d, 12m or 1y", s)
	}
	var d duration
	n := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			n = n*10 + int(r-'0')
			continue
		}
		switch r {
		case 'y':
			d.years = n
		case 'm':
			d.months = n
		case 'd':
			d.days = n
		case 'h':
			d.hours = n
		}
		n = 0
	}
	if d == (duration{}) {
		return duration{}, fmt.Errorf("restic: duration %q is zero", s)
	}
	return d, nil
}

// before is the time d before t, the way restic counts it.
func (d duration) before(t time.Time) time.Time {
	return t.AddDate(-d.years, -d.months, -d.days).Add(-time.Duration(d.hours) * time.Hour)
}

func pruneArgs(o PruneOptions) []string {
	var args []string
	if o.MaxUnused != "" {
		args = append(args, "--max-unused="+o.MaxUnused)
	}
	if o.DryRun {
		args = append(args, "--dry-run")
	}
	return args
}

func checkArgs(readPercent float64) []string {
	switch {
	case readPercent >= 100:
		return []string{"--read-data"}
	case readPercent > 0:
		return []string{"--read-data-subset=" + strconv.FormatFloat(readPercent, 'f', -1, 64) + "%"}
	}
	return nil
}

func restoreArgs(snapshot string, includes []string, target string, o RestoreOptions) []string {
	args := []string{"--target=" + target}
	for _, i := range includes {
		args = append(args, "--include="+escapePattern(i))
	}
	for _, e := range o.Excludes {
		args = append(args, "--exclude="+escapePattern(e))
	}
	if o.Overwrite != "" {
		args = append(args, "--overwrite="+o.Overwrite)
	}
	if o.DryRun {
		args = append(args, "--dry-run")
	}
	if o.Updated != nil {
		// Each file's action is written only at this verbosity.
		args = append(args, "--verbose=2")
	}
	if o.Root != "" {
		snapshot += ":" + o.Root
	}
	return append(args, "--", snapshot)
}

func statsArgs(o StatsOptions) ([]string, error) {
	args, err := tagFlags(o.Tags)
	if err != nil {
		return nil, err
	}
	mode := o.Mode
	if mode == "" {
		mode = RestoreSize
	}
	args = append(args, "--mode="+string(mode), "--")
	return append(args, o.Snapshots...), nil
}

// escapePattern makes a path match itself in restic's include patterns.
func escapePattern(p string) string {
	var b strings.Builder
	for _, r := range p {
		if strings.ContainsRune(`*?[]\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// OptionError is an extra option the daemon will not pass.
type OptionError struct {
	Option string
	// Taken is an option the daemon sets itself; otherwise it is not one
	// the daemon passes, or a quote is not closed.
	Taken bool
}

func (e *OptionError) Error() string {
	if e.Taken {
		return fmt.Sprintf("restic: %s is set by the daemon", e.Option)
	}
	return fmt.Sprintf("restic: %s is not an option the daemon passes", e.Option)
}

// Extra options are added to every command, so only restic's global
// options make sense; these the daemon sets itself.
var (
	takenFlags = map[string]bool{
		"-r": true, "--repo": true, "--repository-file": true,
		"-p": true, "--password-file": true, "--password-command": true, "--key-hint": true, "--insecure-no-password": true,
		"--json": true, "-q": true, "--quiet": true, "--tag": true,
		"--pack-size": true, "--compression": true,
		"--cacert": true, "--insecure-tls": true,
		"--cache-dir": true, "--no-cache": true, "--cleanup-cache": true,
		"--limit-upload": true, "--no-lock": true, "--retry-lock": true,
	}
	takenOptions = []string{"sftp.command", "sftp.args", "s3.region"}
	// valueFlags are the global options left that take a value.
	valueFlags = map[string]bool{
		"-o": true, "--option": true, "--limit-download": true,
		"--stuck-request-timeout": true, "--http-user-agent": true, "--tls-client-cert": true,
	}
	plainFlags = map[string]bool{"-v": true, "--verbose": true, "--no-extra-verify": true}
)

// A backup job's extra options go to restic's backup alone, so these of its
// own are taken as well. The rest would change what a snapshot is or holds
// in ways restores and keep rules don't expect.
var (
	backupTaken = map[string]bool{
		"-e": true, "--exclude": true, "-H": true, "--host": true, "--time": true, "-f": true, "--force": true,
	}
	backupValueFlags = map[string]bool{
		"--read-concurrency": true, "--iexclude": true, "--exclude-if-present": true, "--exclude-larger-than": true,
	}
	backupPlainFlags = map[string]bool{
		"--exclude-caches": true, "-x": true, "--one-file-system": true, "--no-scan": true,
		"--with-atime": true, "--ignore-ctime": true, "--ignore-inode": true,
	}
)

// SplitOptions splits the owner's extra options the way a shell would,
// without running one, and refuses any the daemon sets itself or restic
// does not take on every command.
func SplitOptions(s string) ([]string, error) { return splitOptions(s, false) }

// SplitBackupOptions is SplitOptions for a backup job, which may also have
// options of restic's backup.
func SplitBackupOptions(s string) ([]string, error) { return splitOptions(s, true) }

func splitOptions(s string, backup bool) ([]string, error) {
	words, err := splitWords(s)
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(words); i++ {
		w := words[i]
		name, value, hasValue := strings.Cut(w, "=")
		if len(name) > 2 && name[0] == '-' && name[1] != '-' {
			// -os3.connections=2
			name, value, hasValue = name[:2], w[2:], true
		}
		if takenFlags[name] || backup && backupTaken[name] {
			return nil, &OptionError{Option: name, Taken: true}
		}
		switch {
		case valueFlags[name] || backup && backupValueFlags[name]:
			if !hasValue {
				if i+1 == len(words) {
					return nil, &OptionError{Option: w}
				}
				i++
				value = words[i]
			}
			if name == "-o" || name == "--option" {
				key, _, _ := strings.Cut(value, "=")
				// As restic reads it.
				key = strings.ToLower(strings.TrimSpace(key))
				for _, t := range takenOptions {
					if key == t {
						return nil, &OptionError{Option: name + " " + key, Taken: true}
					}
				}
			}
		// -vo x=y is -v and -o.
		case (plainFlags[name] || backup && backupPlainFlags[name]) && (name[1] == '-' || strings.Trim(value, "v") == ""):
		default:
			return nil, &OptionError{Option: w}
		}
	}
	return words, nil
}

func splitWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	var quote rune
	inWord := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, &OptionError{Option: string(quote) + cur.String()}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}
