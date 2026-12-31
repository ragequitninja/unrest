package jobs

import (
	"strconv"

	"github.com/ragequitninja/unrest/internal/refuse"
)

// Keep presets. Same is for a copy only: each backup is kept on To as its
// own rule keeps it.
const (
	Recommended = "recommended"
	Fewer       = "fewer"
	More        = "more"
	Custom      = "custom"
	Same        = "same"
)

// Keep is how long backups are kept: every backup for Days days, one a
// week for Weeks weeks, one a month for Months months, one a year for
// Years years; all 0 keeps only the latest.
type Keep struct {
	Preset string `json:"preset"`
	Days   int    `json:"days"`
	Weeks  int    `json:"weeks"`
	Months int    `json:"months"`
	Years  int    `json:"years"`
}

var presets = map[string]Keep{
	Recommended: {Recommended, 7, 4, 12, 0},
	Fewer:       {Fewer, 7, 4, 3, 0},
	More:        {More, 14, 8, 24, 5},
}

// set returns k with a preset's own numbers, after checking it.
func (k Keep) set(forCopy bool) (Keep, error) {
	if p, ok := presets[k.Preset]; ok {
		return p, nil
	}
	switch {
	case k.Preset == Same && !forCopy:
		return k, refuse.Invalid("Only a copy keeps backups the same as where they come from.")
	case k.Preset != Custom && k.Preset != Same:
		return k, refuse.Invalid("Backups are kept as recommended, fewer, more, or as you choose.")
	case k.Days < 0 || k.Weeks < 0 || k.Months < 0 || k.Years < 0:
		return k, refuse.Invalid("Backups are kept for 0 or more days, weeks, months and years.")
	}
	return k, nil
}

// Forget is a keep rule as restic forget's policy. The durations are in
// restic's form, "28d" or "12m", and empty when not given.
type Forget struct {
	Last          int    // --keep-last
	Within        string // --keep-within
	WithinWeekly  string // --keep-within-weekly
	WithinMonthly string // --keep-within-monthly
	WithinYearly  string // --keep-within-yearly
}

// Forget turns k into restic's policy. The within flags count back in time
// from the newest backup, not in backups kept, so a run by hand is kept
// with the rest and runs missed don't reach further back.
func (k Keep) Forget() Forget {
	if k.Days == 0 && k.Weeks == 0 && k.Months == 0 && k.Years == 0 {
		return Forget{Last: 1}
	}
	span := func(n int, unit string) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n) + unit
	}
	// restic has no weeks.
	return Forget{Within: span(k.Days, "d"), WithinWeekly: span(7*k.Weeks, "d"), WithinMonthly: span(k.Months, "m"), WithinYearly: span(k.Years, "y")}
}

// KeepFor is the rule the copy applies on To to backup b's backups.
func (c Copy) KeepFor(b Backup) Keep {
	if c.Keep.Preset == Same {
		return b.Keep
	}
	return c.Keep
}
