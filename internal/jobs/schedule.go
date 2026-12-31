package jobs

import (
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/ragequitninja/unrest/internal/refuse"
)

// Frequencies.
const (
	Hourly = "hourly"
	Daily  = "daily"
	Weekly = "weekly"
)

// Schedule is when a job runs, on the server's clock. Every, Time and Day
// are all kept whatever the frequency, so switching back finds them as the
// owner left them.
type Schedule struct {
	Frequency string `json:"frequency"`
	// Every is for hourly: the hours between runs, on the hour from
	// midnight.
	Every int    `json:"every"`
	Time  string `json:"time"`
	Day   string `json:"day"`
}

// days are indexed by time.Weekday.
var days = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

var clock = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// over fills what s leaves out from base.
func (s Schedule) over(base Schedule) Schedule {
	if s.Frequency == "" {
		s.Frequency = base.Frequency
	}
	if s.Every == 0 {
		s.Every = base.Every
	}
	if s.Time == "" {
		s.Time = base.Time
	}
	if s.Day == "" {
		s.Day = base.Day
	}
	return s
}

func (s Schedule) validate() error {
	switch {
	case !slices.Contains([]string{Hourly, Daily, Weekly}, s.Frequency):
		return refuse.Invalid("A schedule is hourly, daily or weekly.")
	case !slices.Contains([]int{1, 2, 3, 4, 6, 12}, s.Every):
		return refuse.Invalid("Hourly runs every 1, 2, 3, 4, 6 or 12 hours.")
	case !clock.MatchString(s.Time):
		return refuse.Invalid("A time of day is written HH:MM, such as 03:00.")
	case !slices.Contains(days, s.Day):
		return refuse.Invalid("A weekly schedule runs on a day of the week.")
	}
	return nil
}

// Next is when the schedule fires after the instant after, on loc's clock.
// A time the clock skips that day fires when the clock jumps past it; a
// time the clock reads twice fires the first time only.
func (s Schedule) Next(after time.Time, loc *time.Location) time.Time {
	h, _ := strconv.Atoi(s.Time[:2])
	m, _ := strconv.Atoi(s.Time[3:])
	y, mo, d := after.In(loc).Date()
	for i := range 9 {
		// Noon is on every day's clock.
		day := time.Date(y, mo, d+i, 12, 0, 0, 0, loc)
		dy, dmo, dd := day.Date()
		switch s.Frequency {
		case Hourly:
			for hr := 0; hr < 24; hr += max(s.Every, 1) {
				if t := wall(dy, dmo, dd, hr, 0, loc); t.After(after) {
					return t
				}
			}
			continue
		case Weekly:
			if days[day.Weekday()] != s.Day {
				continue
			}
		}
		if t := wall(dy, dmo, dd, h, m, loc); t.After(after) {
			return t
		}
	}
	return time.Time{}
}

// wall is the first instant loc's clock reads the date and time, or, when
// the clock skips it, the instant it jumps past it.
func wall(y int, mo time.Month, d, h, m int, loc *time.Location) time.Time {
	t := time.Date(y, mo, d, h, m, 0, 0, loc)
	want := time.Date(y, mo, d, h, m, 0, 0, time.UTC)
	start, end := t.ZoneBounds()
	if got := asUTC(t); got.After(want) {
		return start
	} else if got.Before(want) {
		return end
	}
	// Read twice when the zone before t's was ahead and an instant in it
	// reads the same.
	if !start.IsZero() {
		_, off := t.Zone()
		_, prev := start.Add(-time.Second).Zone()
		if e := t.Add(-time.Duration(prev-off) * time.Second); prev > off && e.Before(start) && asUTC(e).Equal(want) {
			return e
		}
	}
	return t
}

func asUTC(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

// Copy modes.
const (
	ModeAfter    = "after"
	ModeSchedule = "schedule"
	ModeManual   = "manual"
)

// When is when a copy runs: after each backup to From that it carries, at
// Schedule, or only when asked.
type When struct {
	Mode     string   `json:"mode"`
	Schedule Schedule `json:"schedule"`
}

// Next is when the copy runs on its own schedule after the instant after;
// ok is false for one that has none.
func (w When) Next(after time.Time, loc *time.Location) (time.Time, bool) {
	if w.Mode != ModeSchedule {
		return time.Time{}, false
	}
	return w.Schedule.Next(after, loc), true
}
