// Package notify raises the webGui's notifications.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ragequitninja/unrest/internal/run"
)

const (
	// Script is the webGui's own.
	Script = "/usr/local/emhttp/webGui/scripts/notify"

	event = "Unrest"
	page  = "/Unrest"

	// timeout bounds one run of the script, which sends mail and runs the
	// owner's agents before it ends.
	timeout = time.Minute
)

// Notifier raises notifications with the script. It implements
// health.Notifier.
type Notifier struct {
	Run    run.Runner
	Script string

	mu sync.Mutex
	// last is when the script last ran to add one.
	last time.Time
}

// New runs the server's script.
func New() *Notifier { return &Notifier{Run: run.Exec{}, Script: Script} }

// Raise notifies the owner. key names what it is about and stays the same
// while that lasts, so that raising it again replaces what it said before.
// severity is "warning" or "critical"; title and body are plain text in the
// owner's words, either of which can start with a dash or hold any character.
func (n *Notifier) Raise(ctx context.Context, key, severity, title, body string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.archive(ctx, key); err != nil {
		return err
	}
	// The script names its file after the event and the second, and drops
	// one whose name is taken.
	if wait := time.Until(n.last.Truncate(time.Second).Add(time.Second)); wait > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	importance := "warning"
	if severity == "critical" {
		importance = "alert"
	}
	_, err := n.script(ctx, "-e", event, "-s", plain(title), "-d", plain(body), "-i", importance, "-l", link(key))
	n.last = time.Now()
	return err
}

// Resolve takes back the notification raised with key, as what it was about
// is over. One the owner has dismissed, or that was never raised, is no error.
func (n *Notifier) Resolve(ctx context.Context, key string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.archive(ctx, key)
}

// link opens the page, and tells the notification apart from the plugin's
// others for as long as it is unread. Unraid 7.2 cuts it at an equals sign.
func link(key string) string { return page + "?" + url.QueryEscape(key) }

// archive moves the notifications about key out of the unread ones.
func (n *Notifier) archive(ctx context.Context, key string) error {
	out, err := n.script(ctx, "get")
	if err != nil {
		return err
	}
	var unread []struct{ File, Event, Link string }
	if out = strings.TrimSpace(out); out != "" {
		if err := json.Unmarshal([]byte(out), &unread); err != nil {
			return fmt.Errorf("reading the unread notifications: %w", err)
		}
	}
	var errs []error
	for _, u := range unread {
		if u.Event == event && u.Link == link(key) {
			_, err := n.script(ctx, "archive", u.File)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (n *Notifier) script(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return n.Run.Run(ctx, n.Script, args...)
}

// marks are what the webGui would take for HTML or a link.
var marks = strings.NewReplacer("<", "‹", ">", "›", "](", "] (")

// plain makes text that names of files can be in safe to show. The script
// writes it as one line of a file, where a second line would be a field of its
// own, and can't list any notification once one isn't UTF-8.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
	return marks.Replace(s)
}
