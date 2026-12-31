package dest

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/ragequitninja/unrest/internal/problem"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
)

// reachError is a test step that failed, with why in the owner's words
// when the step knows better than its error's reason.
type reachError struct {
	reason restic.Reason
	why    string
	err    error
}

func (e *reachError) Error() string {
	if e.err != nil {
		return e.why + ": " + e.err.Error()
	}
	return e.why
}

func (e *reachError) Unwrap() error { return e.err }

func failed(why string, err error) error { return &reachError{why: why, err: err} }

func reasonOf(err error) restic.Reason {
	var re *reachError
	if errors.As(err, &re) && re.reason != restic.ReasonUnknown {
		return re.reason
	}
	var e *restic.Error
	if errors.As(err, &e) {
		return e.Reason
	}
	var dns *net.DNSError
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	var verify *tls.CertificateVerificationError
	var ne net.Error
	switch {
	case errors.As(err, &dns):
		return restic.DNS
	case errors.Is(err, syscall.ECONNREFUSED):
		return restic.Refused
	case errors.As(err, &unknown), errors.As(err, &invalid), errors.As(err, &host), errors.As(err, &verify):
		return restic.Certificate
	case errors.As(err, &ne) && ne.Timeout(), errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH),
		errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.ETIMEDOUT):
		return restic.Network
	}
	return restic.ReasonUnknown
}

// why says in the owner's words, as a phrase the page puts after "Can't
// connect:", why r couldn't be reached.
func (s *Store) why(r *record, err error) string {
	var re *reachError
	if errors.As(err, &re) && re.why != "" {
		return re.why
	}
	var addr, host string
	switch r.Kind {
	case S3:
		addr = r.S3.Address
		host, _, _ = strings.Cut(addr, ":")
	case SSH:
		addr, host = fmt.Sprintf("%s on port %d", r.SSH.Host, r.SSH.Port), r.SSH.Host
	}
	switch reasonOf(err) {
	case restic.DNS:
		return "the address " + host + " can't be found"
	case restic.Refused:
		return "nothing answers at " + addr
	case restic.Network:
		return "there's no answer from " + host
	case restic.Auth:
		if r.Kind == SSH {
			return "signing in as " + r.SSH.User + " was refused"
		}
		return "the access key was refused"
	case restic.HostKey:
		return "the fingerprint of " + host + " has changed since it was trusted"
	case restic.Certificate:
		if r.Kind == S3 && r.S3.Connection == ConnOwn {
			return "the certificate of " + addr + " has changed since it was trusted"
		}
		return "the certificate of " + addr + " isn't from a known authority"
	}
	var e *restic.Error
	if errors.As(err, &e) {
		switch {
		case e.Kind == restic.NoRepository:
			return "the backups that were there are gone"
		case e.Kind == restic.WrongPassword:
			return "its recovery key doesn't open the backup there"
		case e.Kind == restic.Failed && r.ExtraOptions != "":
			return "the extra options didn't work: " + e.Message
		}
	}
	if r.Kind == Disk {
		return "it can't be read"
	}
	return "it can't be reached"
}

// Lasting reports whether why, a Destination's Problem, lasts until the
// owner changes something: a login refused, a fingerprint or certificate
// not trusted, the backups or their key gone wrong, extra options that
// fail. An address not found or no answer may pass on its own.
func Lasting(why string) bool {
	for _, s := range []string{" was refused", " since it was trusted", " isn't from a known authority", " are gone", " doesn't open the backup there"} {
		if strings.HasSuffix(why, s) {
			return true
		}
	}
	return strings.HasPrefix(why, "the extra options didn't work")
}

// sentence turns a phrase from why into a sentence.
func sentence(why string) string {
	r, n := utf8.DecodeRuneInString(why)
	return string(unicode.ToUpper(r)) + why[n:] + "."
}

// unavailable is a test's failure, as the problem the page shows.
func (s *Store) unavailable(r *record, err error) error {
	if _, ok := problem.From(err); ok {
		return err
	}
	return refuse.Unavailable(sentence(s.why(r, err)))
}
