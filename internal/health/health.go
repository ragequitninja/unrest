// Package health works out whether this server is protected: the Status
// behind the Overview, what needs attention in the owner's words, and the
// notifications for it, raised when something starts needing attention and
// resolved when it stops.
package health

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/restore"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/settings"
)

// Destinations is what package dest's Store gives.
type Destinations interface {
	List() []dest.Destination
}

// Jobs is what package jobs' Store gives.
type Jobs interface {
	ShowBackups() []jobs.BackupView
	ShowCopies() []jobs.CopyView
}

// Runs is what package runner's Runner gives.
type Runs interface {
	ListRuns() []runner.Run
	Activity(q runner.Query) (runner.Page, error)
	Details(id string) (runner.Details, error)
	NextTidy() (time.Time, bool)
	NextCheck() (time.Time, bool)
	RepairFrom(destID string) string
	Listed(destID string) ([]restic.Snapshot, time.Time)
	// Forgotten are the apps a run stopped before the server restarted.
	Forgotten() []string
}

// Settings is what package settings' Store gives.
type Settings interface {
	Get() settings.Settings
	Paused() (at time.Time, ok bool)
}

// Array is what package array's Array gives.
type Array interface {
	Status() array.Status
}

// Apps is what packages apps and vms give.
type Apps interface {
	Docker() apps.Docker
	Left() []string
	Why(id string) string
	Title(id string) string
	// Stuck is why virtual machines still run on a backup's snapshot, by id.
	Stuck() map[string]string
}

// Restores is what package restore's Restorer gives.
type Restores interface {
	Half() []restore.Unfinished
	Advice(u restore.Unfinished) string
}

// Notifier raises and resolves notifications.
type Notifier interface {
	Raise(ctx context.Context, key, severity, title, body string) error
	Resolve(ctx context.Context, key string) error
}

// DataFolder is the contract's.
type DataFolder struct {
	Path      string `json:"path"`
	State     string `json:"state"`
	Suggested string `json:"suggested,omitempty"`
	Pool      string `json:"pool,omitempty"`
}

// The data folder's states.
const (
	DataReady   = "ready"
	DataStopped = "array_stopped"
	DataMissing = "missing"
)

// Options are what Health reads from. Every interface is required but
// Notifier, without which nothing is raised.
type Options struct {
	Destinations Destinations
	Jobs         Jobs
	Runs         Runs
	Settings     Settings
	Array        Array
	Apps         Apps
	Restores     Restores
	Notifier     Notifier
	// Feed carries backup.state, and tells Health when anything changed.
	Feed       *feed.Feed
	Repo       *repository.Repository
	DataFolder func() DataFolder
	// Lost is why the owner's settings can't be read, "" when they can.
	Lost string
	// Uploaded reports whether the recovery keys are in Unraid Connect's copy
	// of the boot device. It is asked once an hour.
	Uploaded func(ctx context.Context) bool
	// Server is the server's name, and Host what its backups carry.
	Server, Host           string
	Version, ResticVersion string
	// TimeZone is the server's by name, "" for one of the owner's making, and
	// Zone what it is.
	TimeZone func() string
	Zone     func() *time.Location
	// Cores defaults to the processor's, and Now to the system's clock.
	Cores int
	Now   func() time.Time
}

const (
	// every is how often Health looks again with nothing changed, for what
	// time alone changes: a warning's days, "last night", the upload limit.
	every = time.Minute
	// gather is how long a burst of changes, as a run moving on, is let to
	// settle before Health looks.
	gather = 300 * time.Millisecond
)

// Health keeps the Status and the notifications current.
type Health struct {
	o       Options
	wake    chan struct{}
	unwatch func()

	mu   sync.Mutex
	kept kept
	// dirty is kept changed and not saved.
	dirty bool
	// sent is the Status last published.
	sent     []byte
	uploaded bool
}

// kept is what lasts across restarts.
type kept struct {
	// Since is when each item without a time of its own was first seen.
	Since map[string]time.Time
	// Open are the notifications raised and not resolved: what each said.
	Open map[string]string
}

// New reads what Health kept. It watches o.Feed from then on; Run
// acts on what it sees.
func New(o Options) (*Health, error) {
	if o.Cores == 0 {
		o.Cores = runtime.NumCPU()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	h := &Health{o: o, wake: make(chan struct{}, 1), kept: kept{Since: map[string]time.Time{}, Open: map[string]string{}}}
	if err := h.load(); err != nil {
		return nil, fmt.Errorf("reading what needs attention: %w", err)
	}
	h.unwatch = o.Feed.Watch(func(ev feed.Event) {
		// Its own event, and runs' live numbers, change nothing here.
		if ev.Type != stateEvent && ev.Type != "run.progress" {
			h.Changed()
		}
	})
	return h, nil
}

// Changed has Health look again soon, for a change no event tells of,
// such as a disk's.
func (h *Health) Changed() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// Run publishes backup.state and raises and resolves the notifications
// whenever the Status changes, until ctx ends.
func (h *Health) Run(ctx context.Context) {
	defer h.unwatch()
	t := time.NewTicker(every)
	defer t.Stop()
	var asked time.Time
	for {
		if now := time.Now(); now.Sub(asked) >= time.Hour {
			asked = now
			up := h.o.Uploaded(ctx)
			h.mu.Lock()
			h.uploaded = up
			h.mu.Unlock()
		}
		h.update(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-h.wake:
			select {
			case <-ctx.Done():
				return
			case <-time.After(gather):
			}
		}
	}
}

const stateEvent = "state"

func (h *Health) update(ctx context.Context) {
	st, items := h.status()
	b, err := json.Marshal(st)
	if err != nil {
		slog.Warn("writing the status", "err", err)
		return
	}
	h.mu.Lock()
	changed := !bytes.Equal(b, h.sent)
	h.sent = b
	h.mu.Unlock()
	if changed {
		h.o.Feed.Publish(stateEvent, "", st)
	}
	if h.o.Notifier != nil {
		h.notify(ctx, items)
	}
	h.save()
}

var notKey = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// key is an item's notification key: its id, in letters a file name can have.
func key(id string) string {
	kind, subject, ok := strings.Cut(id, ":")
	if !ok {
		return id
	}
	return kind + ":" + notKey.ReplaceAllString(subject, "_")
}

// notify raises what is new or says something new, and resolves what is
// gone. What the owner did, as stopping the array, is not raised.
func (h *Health) notify(ctx context.Context, items []item) {
	h.mu.Lock()
	open := maps.Clone(h.kept.Open)
	h.mu.Unlock()
	want := map[string]bool{}
	for _, it := range items {
		if it.quiet {
			continue
		}
		k := key(it.ID)
		want[k] = true
		severity := "warning"
		if it.Tone == toneFailed {
			severity = "critical"
		}
		title, body := "Backups: "+it.Title, firstSentence(it.Text)
		said := severity + "\n" + title + "\n" + body
		if open[k] == said {
			continue
		}
		if err := h.o.Notifier.Raise(ctx, k, severity, title, body); err != nil {
			slog.Warn("raising a notification", "key", k, "err", err)
			continue
		}
		h.setOpen(k, said)
	}
	for k := range open {
		if want[k] {
			continue
		}
		if err := h.o.Notifier.Resolve(ctx, k); err != nil {
			slog.Warn("resolving a notification", "key", k, "err", err)
			continue
		}
		h.setOpen(k, "")
	}
}

func (h *Health) setOpen(k, said string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if said == "" {
		delete(h.kept.Open, k)
	} else {
		h.kept.Open[k] = said
	}
	h.dirty = true
}

func (h *Health) save() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.dirty {
		return
	}
	if err := h.write(); err != nil {
		slog.Warn("saving what needs attention", "err", err)
		return
	}
	h.dirty = false
}

// settle is how long an item that may go by itself is there before it is
// shown.
const settle = time.Minute

// remember gives the items without a time of their own when they were
// first seen, forgets the items gone, and returns those to show.
func (h *Health) remember(items []item, now time.Time) []item {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[string]bool{}
	for i := range items {
		it := &items[i]
		if !it.Since.IsZero() {
			continue
		}
		seen[it.ID] = true
		t, ok := h.kept.Since[it.ID]
		if !ok {
			t = now.UTC()
			h.kept.Since[it.ID] = t
			h.dirty = true
		}
		it.Since = t
	}
	for k := range h.kept.Since {
		if !seen[k] {
			delete(h.kept.Since, k)
			h.dirty = true
		}
	}
	return slices.DeleteFunc(items, func(it item) bool { return it.brief && now.Sub(it.Since) < settle })
}
