package restic

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Kind is what went wrong, for the daemon to act on.
type Kind int

const (
	Failed Kind = iota
	NoRepository
	WrongPassword
	// Locked is another run holding the repository; Error.Holder says who
	// when restic does.
	Locked
	// Unreachable is the destination not answering or refusing us;
	// Error.Reason says how, as far as restic's words tell.
	Unreachable
	// Incomplete is a backup that could not read some files, or a restore
	// that could not write some: the summary still comes back.
	Incomplete
	// Moved is a read of something that isn't stored any more, as when another
	// server tidies up meanwhile.
	Moved
)

// Reason is why a destination was unreachable.
type Reason int

const (
	ReasonUnknown Reason = iota
	DNS
	Refused
	Network
	Auth
	HostKey
	Certificate
)

// Error is a restic run that did not succeed.
type Error struct {
	Op     string
	Kind   Kind
	Reason Reason
	Holder string
	// Code is restic's exit status.
	Code int
	// Message is restic's own account of the failure.
	Message string
	// Stderr is the last lines restic wrote, for the activity log.
	Stderr string
}

func (e *Error) Error() string {
	return fmt.Sprintf("restic %s: %s", e.Op, e.Message)
}

// KindOf is err's Kind, Failed for an error that is not an *Error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return Failed
}

// ErrIncompatible is a copy between repositories one restic run cannot
// open together: two S3 buckets with different keys, region or
// certificate, or two SFTP servers with different key files. restic takes
// those once per run.
var ErrIncompatible = errors.New("restic: one run cannot open both repositories")

var reasons = []struct {
	reason Reason
	words  []string
}{
	{HostKey, []string{"host key verification failed", "remote host identification has changed", "host key is known"}},
	{Certificate, []string{"x509:", "tls: failed to verify", "certificate signed by unknown authority"}},
	{DNS, []string{"no such host", "could not resolve hostname", "name or service not known", "temporary failure in name resolution", "server misbehaving"}},
	{Refused, []string{"connection refused"}},
	{Auth, []string{"permission denied (", "invalidaccesskeyid", "signaturedoesnotmatch", "access denied", "accessdenied", "403 forbidden"}},
	{Network, []string{"i/o timeout", "connection timed out", "operation timed out", "network is unreachable", "no route to host", "connection reset by peer"}},
}

func classify(line string) Reason {
	l := strings.ToLower(line)
	for _, r := range reasons {
		for _, w := range r.words {
			if strings.Contains(l, w) {
				return r.reason
			}
		}
	}
	return ReasonUnknown
}

var holderRE = regexp.MustCompile(`locked (?:exclusively )?by ([^\n]+)`)

func lockHolder(msg string) string {
	if m := holderRE.FindStringSubmatch(msg); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

var missingRE = regexp.MustCompile(`(?i)<(?:data|index|snapshot)/[0-9a-f]+>.*(?:no such file|does not exist|NoSuchKey)|no matching ID found`)

// Missing reports whether msg, of restic's, is of something the repository
// doesn't hold any more.
func Missing(msg string) bool { return missingRE.MatchString(msg) }
