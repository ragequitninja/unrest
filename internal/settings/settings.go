// Package settings keeps what is set once for the whole server, the
// contract's Settings, and whether backups are paused.
package settings

import (
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/refuse"
)

// Settings are the contract's Settings.
type Settings struct {
	// UploadLimit is in Mbit/s; 0 for none.
	UploadLimit int `json:"upload_limit"`
	// LimitHours applies the limit only from LimitFrom to LimitTo, which
	// may cross midnight.
	LimitHours bool   `json:"limit_hours"`
	LimitFrom  string `json:"limit_from"`
	LimitTo    string `json:"limit_to"`
	// Priority is low, normal or high.
	Priority string `json:"priority"`
	// Cores is the most a backup, copy, tidy-up or check uses; 0 for all.
	Cores int `json:"cores"`
	// WaitMover and WaitParity hold a run on a schedule back while the mover
	// or a parity check runs.
	WaitMover  bool `json:"wait_mover"`
	WaitParity bool `json:"wait_parity"`
	// MoverLimit ends the wait for the mover after MoverHours.
	MoverLimit bool `json:"mover_limit"`
	MoverHours int  `json:"mover_hours"`
	// FullRead is how often a share read through FUSE is read in full, as
	// what tells a changed file there can be fooled.
	FullRead string `json:"full_read"`
	// Tidy is how often destinations are pruned: daily, or weekly on TidyDay,
	// at TidyTime, or never.
	Tidy         string `json:"tidy"`
	TidyDay      string `json:"tidy_day"`
	TidyTime     string `json:"tidy_time"`
	TidyCloud    string `json:"tidy_cloud"`
	Check        string `json:"check"`
	CheckPercent int    `json:"check_percent"`
	WarnDays     int    `json:"warn_days"`
	CatchUp      bool   `json:"catch_up"`
}

// Defaults are the settings of a new install.
func Defaults() Settings {
	return Settings{
		UploadLimit: 50, LimitHours: true, LimitFrom: "07:00", LimitTo: "23:00", Priority: "normal",
		WaitMover: true, MoverLimit: true, MoverHours: 1, FullRead: "monthly",
		Tidy: "weekly", TidyDay: "sunday", TidyTime: "05:00", TidyCloud: "light", Check: "monthly", CheckPercent: 5, WarnDays: 3, CatchUp: true,
	}
}

var days = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

var clock = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Validate says, in the owner's words, what is wrong with v.
func (v Settings) Validate() error {
	switch {
	case v.UploadLimit < 0 || v.UploadLimit > 100000:
		return refuse.Invalid("The upload limit is between 0 and 100,000 Mbit/s.")
	case !clock.MatchString(v.LimitFrom) || !clock.MatchString(v.LimitTo) || !clock.MatchString(v.TidyTime):
		return refuse.Invalid("A time of day is written HH:MM, such as 07:00.")
	case v.UploadLimit > 0 && v.LimitHours && v.LimitFrom == v.LimitTo:
		return refuse.Invalid("The upload limit's hours start and end at the same time.")
	case !slices.Contains([]string{"low", "normal", "high"}, v.Priority):
		return refuse.Invalid("The process priority is low, normal or high.")
	case v.Cores < 0:
		return refuse.Invalid("The number of processor cores is 0, for all of them, or more.")
	case v.MoverHours < 1 || v.MoverHours > 999:
		return refuse.Invalid("The wait for the mover is between 1 and 999 hours.")
	case !slices.Contains([]string{"weekly", "monthly", "never"}, v.FullRead):
		return refuse.Invalid("Shares are read in full every week, every month or never.")
	case !slices.Contains([]string{"daily", "weekly", "never"}, v.Tidy):
		return refuse.Invalid("Pruning is daily, weekly or disabled.")
	case !slices.Contains(days, v.TidyDay):
		return refuse.Invalid("Weekly pruning is on a day of the week.")
	case !slices.Contains([]string{"light", "full"}, v.TidyCloud):
		return refuse.Invalid("S3 storage is pruned without downloading, or in full.")
	case !slices.Contains([]string{"weekly", "monthly", "quarterly", "never"}, v.Check):
		return refuse.Invalid("Checking is every week, every month, every 3 months or never.")
	case !slices.Contains([]int{1, 5, 10, 25, 100}, v.CheckPercent):
		return refuse.Invalid("A check reads back 1, 5, 10, 25 or 100 percent.")
	case !slices.Contains([]int{1, 2, 3, 7, 14}, v.WarnDays):
		return refuse.Invalid("The warning comes after 1, 2, 3, 7 or 14 days without a backup.")
	}
	return nil
}

// UploadLimitAt is the upload limit in Mbit/s at t on loc's clock; 0 for
// none.
func (v Settings) UploadLimitAt(t time.Time, loc *time.Location) int {
	if !v.LimitHours {
		return v.UploadLimit
	}
	l := t.In(loc)
	now, from, to := l.Hour()*60+l.Minute(), minutes(v.LimitFrom), minutes(v.LimitTo)
	if from <= to && now >= from && now < to || from > to && (now >= from || now < to) {
		return v.UploadLimit
	}
	return 0
}

func minutes(c string) int {
	h, _ := strconv.Atoi(c[:2])
	m, _ := strconv.Atoi(c[3:])
	return h*60 + m
}

// Activity keeps pausing and resuming among the runs.
type Activity interface {
	Paused(at time.Time)
	Resumed(at time.Time)
}

type kept struct {
	Settings
	paused *time.Time
}

// Store holds the settings and the pause.
type Store struct {
	// Activity is told of each pause and resume; nil tells nobody.
	Activity Activity

	conf *config.Store
	feed *feed.Feed
	now  func() time.Time

	mu      sync.Mutex
	cur     kept
	changed []func()
}

// Open reads the settings from conf, over the defaults.
func Open(conf *config.Store, out *feed.Feed) (*Store, error) {
	s := &Store{conf: conf, feed: out, now: time.Now, cur: kept{Settings: Defaults()}}
	if _, err := conf.Read(config.Settings, &s.cur.Settings); err != nil {
		return nil, err
	}
	// Releases before 2026.12.30 saved these.
	var old struct {
		LowPriority *bool `json:"low_priority"`
	}
	if _, err := conf.Read(config.Settings, &old); err != nil {
		return nil, err
	}
	if old.LowPriority != nil && *old.LowPriority {
		s.cur.Priority = "low"
	}
	if s.cur.Tidy == "monthly" {
		s.cur.Tidy = "weekly"
	}
	var at time.Time
	if ok, err := conf.Read(config.Paused, &at); err != nil {
		return nil, err
	} else if ok {
		s.cur.paused = &at
	}
	return s, nil
}

// Get returns the settings.
func (s *Store) Get() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur.Settings
}

// Put checks and saves v as the settings.
func (s *Store) Put(v Settings) error {
	if err := v.Validate(); err != nil {
		return err
	}
	if err := s.save(func(k *kept) bool { k.Settings = v; return true }); err != nil {
		return err
	}
	s.feed.Publish("settings.changed", "", v)
	return nil
}

// Paused is when backups were paused, ok false while they run on schedule.
func (s *Store) Paused() (at time.Time, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur.paused == nil {
		return time.Time{}, false
	}
	return *s.cur.paused, true
}

// Pause stops backups and copies running on schedule; pausing again keeps
// the first pause.
func (s *Store) Pause() error {
	at := s.now().UTC()
	paused := false
	err := s.save(func(k *kept) bool {
		if k.paused != nil {
			return false
		}
		k.paused, paused = &at, true
		return true
	})
	if err == nil && paused && s.Activity != nil {
		s.Activity.Paused(at)
	}
	return err
}

// Resume lets the schedule run again.
func (s *Store) Resume() error {
	resumed := false
	err := s.save(func(k *kept) bool {
		resumed = k.paused != nil
		k.paused = nil
		return resumed
	})
	if err == nil && resumed && s.Activity != nil {
		s.Activity.Resumed(s.now().UTC())
	}
	return err
}

// OnChange calls f after every change to the settings or the pause.
func (s *Store) OnChange(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changed = append(s.changed, f)
}

// save applies edit and, when it changed something, keeps it and tells
// those watching, outside the lock so they may read the store.
func (s *Store) save(edit func(*kept) bool) error {
	s.mu.Lock()
	k := s.cur
	if !edit(&k) {
		s.mu.Unlock()
		return nil
	}
	sections := map[string]any{config.Settings: k.Settings, config.Paused: nil}
	if k.paused != nil {
		sections[config.Paused] = k.paused
	}
	if err := s.conf.Write(sections); err != nil {
		s.mu.Unlock()
		return err
	}
	s.cur = k
	changed := slices.Clone(s.changed)
	s.mu.Unlock()
	for _, c := range changed {
		c()
	}
	return nil
}
