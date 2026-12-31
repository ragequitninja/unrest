package health

import (
	"slices"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
)

// The headline's states.
const (
	NotSetUp    = "not_set_up"
	NotBackedUp = "not_backed_up"
	OK          = "ok"
	Running     = "running"
)

// Status is the contract's Status.
type Status struct {
	Server        string       `json:"server"`
	Host          string       `json:"host"`
	TimeZone      string       `json:"time_zone,omitempty"`
	Version       string       `json:"version"`
	SetUp         bool         `json:"set_up"`
	Paused        bool         `json:"paused"`
	PausedAt      *time.Time   `json:"paused_at,omitempty"`
	State         string       `json:"state"`
	Title         string       `json:"title,omitempty"`
	Text          string       `json:"text,omitempty"`
	Next          []NextJob    `json:"next"`
	Attention     []Attention  `json:"attention"`
	Array         array.Status `json:"array"`
	Docker        apps.Docker  `json:"docker"`
	DataFolder    DataFolder   `json:"data_folder"`
	Backups       int          `json:"backups"`
	Destinations  int          `json:"destinations"`
	Copies        int          `json:"copies"`
	Space         []Space      `json:"space"`
	Cores         int          `json:"cores"`
	UploadLimit   int          `json:"upload_limit"`
	NextTidy      *time.Time   `json:"next_tidy,omitempty"`
	NextCheck     *time.Time   `json:"next_check,omitempty"`
	ResticVersion string       `json:"restic_version"`
}

// NextJob is the contract's NextJob.
type NextJob struct {
	Kind string    `json:"kind"`
	ID   string    `json:"id"`
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

// Space is the contract's DestinationSpace.
type Space struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Kind         dest.Kind `json:"kind"`
	Stored       *int64    `json:"stored,omitempty"`
	TidyDownload *int64    `json:"tidy_download,omitempty"`
}

// Status is the state now.
func (h *Health) Status() Status {
	st, _ := h.status()
	return st
}

func (h *Health) status() (Status, []item) {
	l := h.look()
	st := Status{
		Next: []NextJob{}, Attention: []Attention{}, Space: []Space{},
		Server: h.o.Server, Host: h.o.Host, TimeZone: h.o.TimeZone(), Version: h.o.Version,
		Array: l.array, Docker: l.docker, DataFolder: l.data,
		Backups: len(l.backups), Copies: len(l.copies), SetUp: len(l.dests) > 0 || l.lost != "",
		Cores: h.o.Cores, UploadLimit: l.set.UploadLimitAt(l.now, l.loc),
		ResticVersion: h.o.ResticVersion,
	}
	if !l.paused.IsZero() {
		at := l.paused.UTC()
		st.Paused, st.PausedAt = true, &at
	}
	held := false
	for _, d := range l.confirmed() {
		st.Space = append(st.Space, Space{ID: d.ID, Name: d.Name, Kind: d.Kind, Stored: d.Stored, TidyDownload: d.TidyDownload})
		held = held || d.Held > d.HeldElsewhere
	}
	st.Destinations = len(st.Space)
	if st.Destinations > 0 && l.up() {
		if t, ok := h.o.Runs.NextTidy(); ok {
			t = t.UTC()
			st.NextTidy = &t
		}
		if t, ok := h.o.Runs.NextCheck(); ok {
			t = t.UTC()
			st.NextCheck = &t
		}
	}
	if !st.SetUp {
		st.State = NotSetUp
		return st, nil
	}
	if !st.Paused && l.up() {
		st.Next = l.nextJobs()
	}
	items := h.remember(l.items(), l.now)
	for _, it := range items {
		st.Attention = append(st.Attention, it.Attention)
	}
	switch {
	case l.running() != nil:
		st.State = Running
	case !held && l.up():
		st.State = NotBackedUp
	case len(items) > 0:
		st.State, st.Title, st.Text = items[0].Tone, items[0].head.title, items[0].head.text
	default:
		st.State = OK
	}
	return st, items
}

// up reports whether backups can run: the array and the data folder are there.
func (l *look) up() bool { return l.array.State == array.Started && l.data.State == DataReady }

// nextJobs are the two jobs due soonest: backups, and copies that keep a
// schedule of their own.
func (l *look) nextJobs() []NextJob {
	out := []NextJob{}
	for _, b := range l.backups {
		if b.NextRun != nil {
			out = append(out, NextJob{Kind: jobs.KindBackup, ID: b.ID, Name: b.Name, At: b.NextRun.UTC()})
		}
	}
	for _, c := range l.copies {
		if c.NextRun != nil {
			out = append(out, NextJob{Kind: jobs.KindCopy, ID: c.ID, Name: l.copyName(c), At: c.NextRun.UTC()})
		}
	}
	slices.SortStableFunc(out, func(a, b NextJob) int { return a.At.Compare(b.At) })
	return out[:min(len(out), 2)]
}
