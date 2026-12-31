package restic

import (
	"slices"
	"time"
)

// Policy is what restic's forget would keep of one group's snapshots and why,
// except that an empty keep keeps everything, where restic refuses to run.
func Policy(snaps []Snapshot, keep Keep, now time.Time) (ForgetGroup, error) {
	if len(snaps) == 0 {
		return ForgetGroup{}, nil
	}
	return applyKeep(snaps, keep, now)
}

// applyKeep is restic's policy, without --keep-tag and the hourly and daily
// within rules, which Keep does not have.
func applyKeep(snaps []Snapshot, k Keep, now time.Time) (ForgetGroup, error) {
	// Reversed first, so of two made at the same moment the later counts
	// as newer.
	snaps = slices.Clone(snaps)
	slices.Reverse(snaps)
	for i := range snaps {
		snaps[i].Time = asRead(snaps[i].Time)
	}
	slices.SortStableFunc(snaps, func(a, b Snapshot) int { return b.Time.Compare(a.Time) })
	g := ForgetGroup{Tags: snaps[0].Tags}
	if k == (Keep{}) {
		for _, s := range snaps {
			g.Keep = append(g.Keep, Kept{Snapshot: s})
		}
		return g, nil
	}
	// The newest snapshot not in the future; a clock set wrong once must
	// not shift every window.
	var latest time.Time
	for _, s := range snaps {
		if s.Time.After(latest) && s.Time.Before(now) {
			latest = s.Time
		}
	}
	nr := 0
	counts := []struct {
		n      int
		key    func(time.Time) int
		last   int
		reason string
	}{
		{k.Last, func(time.Time) int { nr++; return nr }, -1, "last snapshot"},
		{k.Hourly, func(t time.Time) int { return ((t.Year()*100+int(t.Month()))*100+t.Day())*100 + t.Hour() }, -1, "hourly snapshot"},
		{k.Daily, func(t time.Time) int { return (t.Year()*100+int(t.Month()))*100 + t.Day() }, -1, "daily snapshot"},
		{k.Weekly, func(t time.Time) int { y, w := t.ISOWeek(); return y*100 + w }, -1, "weekly snapshot"},
		{k.Monthly, func(t time.Time) int { return t.Year()*100 + int(t.Month()) }, -1, "monthly snapshot"},
		{k.Yearly, func(t time.Time) int { return t.Year() }, -1, "yearly snapshot"},
	}
	type window struct {
		d      duration
		key    func(time.Time) int
		last   int
		reason string
	}
	var within *duration
	var windows []window
	for _, w := range []struct {
		s, reason string
		key       func(time.Time) int
	}{
		{k.Within, "within", nil},
		{k.WithinWeekly, "weekly within", counts[3].key},
		{k.WithinMonthly, "monthly within", counts[4].key},
		{k.WithinYearly, "yearly within", counts[5].key},
	} {
		if w.s == "" {
			continue
		}
		d, err := parseDuration(w.s)
		if err != nil {
			return ForgetGroup{}, err
		}
		if w.key == nil {
			within = &d
			continue
		}
		windows = append(windows, window{d, w.key, -1, w.reason + " " + w.s})
	}
	for i, s := range snaps {
		oldest := i == len(snaps)-1
		var why []string
		if within != nil && s.Time.After(within.before(latest)) {
			why = append(why, "within "+k.Within)
		}
		for j := range counts {
			c := &counts[j]
			if c.n == 0 {
				continue
			}
			if v := c.key(s.Time); v != c.last || oldest {
				reason := c.reason
				if v == c.last {
					reason = "oldest " + reason
				}
				c.last = v
				c.n--
				why = append(why, reason)
			}
		}
		for j := range windows {
			w := &windows[j]
			if !s.Time.After(w.d.before(latest)) {
				continue
			}
			if v := w.key(s.Time); v != w.last || oldest {
				reason := w.reason
				if v == w.last {
					reason = "oldest " + reason
				}
				w.last = v
				why = append(why, reason)
			}
		}
		if len(why) > 0 {
			g.Keep = append(g.Keep, Kept{Snapshot: s, Reasons: why})
		} else {
			g.Remove = append(g.Remove, s)
		}
	}
	if len(g.Keep) == 0 {
		return ForgetGroup{}, &Error{Op: "forget", Message: "refusing to delete last snapshot of snapshot group", Code: 1}
	}
	return g, nil
}

// asRead is t in the zone restic counts its days in, the one it is written
// with.
func asRead(t time.Time) time.Time {
	_, offset := t.Zone()
	if offset == 0 {
		return t.UTC()
	}
	return t.In(time.FixedZone("", offset))
}
