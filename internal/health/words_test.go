package health

import (
	"testing"
	"time"
)

func TestClock(t *testing.T) {
	c := clock{now: now, loc: time.UTC}
	for _, tc := range []struct{ got, want string }{
		{c.lastRan(at(25, "03:30")), "last night"},
		{c.lastRan(at(24, "21:00")), "last night"},
		{c.lastRan(at(25, "06:10")), "today at 06:10"},
		{c.lastRan(at(24, "03:00")), "yesterday"},
		{c.lastRan(at(22, "05:00")), "on Sunday"},
		{c.lastRan(at(16, "03:00")), "on 16 November"},
		{c.whose(at(24, "03:00")), "Tuesday's"},
		{c.whose(at(2, "03:00")), "2 November's"},
		{c.next(at(26, "03:30")), "tonight at 03:30"},
		{c.next(at(25, "22:00")), "tonight at 22:00"},
		{c.next(at(25, "07:00")), "at 07:00"},
		{c.next(at(26, "09:00")), "tomorrow at 09:00"},
		{c.next(at(29, "05:00")), "on Sunday at 05:00"},
		{c.next(time.Date(2026, 12, 6, 3, 10, 0, 0, time.UTC)), "on Sunday 6 December at 03:10"},
		{c.since(at(23, "03:04")), "since Monday"},
		{c.since(at(24, "12:00")), "since yesterday"},
		{c.dayAt(at(24, "18:20")), "yesterday at 18:20"},
		{c.dateLong(time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)), "Monday 1 December 2025"},
	} {
		if tc.got != tc.want {
			t.Errorf("%q, want %q", tc.got, tc.want)
		}
	}
}

func TestThe(t *testing.T) {
	for name, want := range map[string]string{
		"USB disk":      "the USB disk",
		"backup server": "the backup server",
		"Backblaze B2":  "Backblaze B2",
		"Offsite":       "Offsite",
		"Mum's house":   "Mum's house",
		"My USB disk":   "My USB disk",
	} {
		if got := the(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
