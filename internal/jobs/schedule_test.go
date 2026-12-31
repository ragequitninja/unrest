package jobs

import (
	"testing"
	"time"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNext(t *testing.T) {
	ams, scl, lhi := zone(t, "Europe/Amsterdam"), zone(t, "America/Santiago"), zone(t, "Australia/Lord_Howe")
	daily := func(at string) Schedule { return Schedule{Frequency: Daily, Every: 4, Time: at, Day: "sunday"} }
	hourly := func(n int) Schedule { return Schedule{Frequency: Hourly, Every: n, Time: "03:00", Day: "sunday"} }
	weekly := func(day, at string) Schedule { return Schedule{Frequency: Weekly, Every: 4, Time: at, Day: day} }
	for _, tc := range []struct {
		name  string
		s     Schedule
		loc   *time.Location
		after string
		want  string
	}{
		{"tonight", daily("03:00"), ams, "2026-11-27T09:00:00Z", "2026-11-28T02:00:00Z"},
		{"not at the instant itself", daily("03:00"), ams, "2026-11-28T02:00:00Z", "2026-11-29T02:00:00Z"},
		{"later today", daily("23:00"), ams, "2026-11-27T09:00:00Z", "2026-11-27T22:00:00Z"},
		{"into the new year", daily("00:00"), ams, "2026-12-31T22:59:00Z", "2026-12-31T23:00:00Z"},
		{"a time the clock skips runs as it jumps", daily("02:30"), ams, "2026-03-28T12:00:00Z", "2026-03-29T01:00:00Z"},
		{"the day after the jump", daily("02:30"), ams, "2026-03-29T01:00:00Z", "2026-03-30T00:30:00Z"},
		{"a time read twice runs the first time", daily("02:30"), ams, "2026-10-24T12:00:00Z", "2026-10-25T00:30:00Z"},
		{"and not the second", daily("02:30"), ams, "2026-10-25T00:30:00Z", "2026-10-26T01:30:00Z"},
		{"a jump at midnight", daily("00:30"), scl, "2026-09-05T12:00:00Z", "2026-09-06T04:00:00Z"},
		{"an hour read twice before midnight", daily("23:30"), scl, "2026-04-04T12:00:00Z", "2026-04-05T02:30:00Z"},
		{"a half-hour jump", daily("02:15"), lhi, "2026-10-03T00:00:00Z", "2026-10-03T15:30:00Z"},
		{"a half hour read twice", daily("01:45"), lhi, "2026-04-04T00:00:00Z", "2026-04-04T14:45:00Z"},
		{"every hour", hourly(1), ams, "2026-11-27T09:10:00Z", "2026-11-27T10:00:00Z"},
		{"every 6 hours", hourly(6), ams, "2026-11-27T12:00:00Z", "2026-11-27T17:00:00Z"},
		{"every 12 hours, past midnight", hourly(12), ams, "2026-11-27T11:00:00Z", "2026-11-27T23:00:00Z"},
		{"every hour, as the clock jumps", hourly(1), ams, "2026-03-29T00:30:00Z", "2026-03-29T01:00:00Z"},
		{"every hour, after the jump", hourly(1), ams, "2026-03-29T01:00:00Z", "2026-03-29T02:00:00Z"},
		{"every hour, the hour read twice once", hourly(1), ams, "2026-10-25T00:00:00Z", "2026-10-25T02:00:00Z"},
		{"every 2 hours, the hour skipped at midnight", hourly(2), scl, "2026-09-06T03:00:00Z", "2026-09-06T04:00:00Z"},
		{"weekly, later this week", weekly("sunday", "05:00"), ams, "2026-11-27T09:00:00Z", "2026-11-29T04:00:00Z"},
		{"weekly, just run", weekly("sunday", "05:00"), ams, "2026-11-29T04:00:00Z", "2026-12-06T04:00:00Z"},
		{"weekly on a leap day", weekly("tuesday", "01:00"), ams, "2028-02-28T12:00:00Z", "2028-02-29T00:00:00Z"},
		{"weekly, the day the clock jumps", weekly("sunday", "02:30"), ams, "2026-03-22T03:00:00Z", "2026-03-29T01:00:00Z"},
	} {
		if got := tc.s.Next(utc(tc.after), tc.loc); !got.Equal(utc(tc.want)) {
			t.Errorf("%s: %s, want %s", tc.name, got.UTC().Format(time.RFC3339), tc.want)
		}
	}
}

func TestWhenNext(t *testing.T) {
	ams := zone(t, "Europe/Amsterdam")
	w := When{Mode: ModeSchedule, Schedule: Schedule{Frequency: Weekly, Every: 4, Time: "06:00", Day: "sunday"}}
	if got, ok := w.Next(utc("2026-11-27T09:00:00Z"), ams); !ok || !got.Equal(utc("2026-11-29T05:00:00Z")) {
		t.Errorf("on schedule: %s %v", got, ok)
	}
	for _, mode := range []string{ModeAfter, ModeManual} {
		if _, ok := (When{Mode: mode, Schedule: w.Schedule}).Next(utc("2026-11-27T09:00:00Z"), ams); ok {
			t.Errorf("%s has a next run", mode)
		}
	}
}

func TestScheduleValidate(t *testing.T) {
	ok := Schedule{Frequency: Weekly, Every: 6, Time: "23:59", Day: "sunday"}
	for _, bad := range []Schedule{
		{Frequency: "monthly", Every: 6, Time: "23:59", Day: "sunday"},
		{Frequency: Hourly, Every: 5, Time: "23:59", Day: "sunday"},
		{Frequency: Daily, Every: 6, Time: "24:00", Day: "sunday"},
		{Frequency: Weekly, Every: 6, Time: "23:59", Day: "Sunday"},
	} {
		if bad.validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
	if err := ok.validate(); err != nil {
		t.Error(err)
	}
}
