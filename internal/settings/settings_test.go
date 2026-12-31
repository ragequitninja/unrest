package settings

import (
	"slices"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

type activity []string

func openIn(t *testing.T, dir string) (*Store, error) {
	t.Helper()
	db := repotest.Open(t, dir)
	return Open(db.Config, db.Feed)
}

func (a *activity) Paused(time.Time)  { *a = append(*a, "paused") }
func (a *activity) Resumed(time.Time) { *a = append(*a, "resumed") }

func TestStore(t *testing.T) {
	dir := t.TempDir()
	s, err := openIn(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); got != Defaults() {
		t.Errorf("defaults %+v", got)
	}
	changes := 0
	s.OnChange(func() { changes++ })
	v := s.Get()
	v.UploadLimit, v.Check = 10, "never"
	if err := s.Put(v); err != nil {
		t.Fatal(err)
	}
	v.Tidy = "hourly"
	if err := s.Put(v); err == nil || refuse.Words(err) != "Pruning is daily, weekly or disabled." {
		t.Errorf("a bad tidy: %v", err)
	}
	var a activity
	s.Activity = &a
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	again, err := openIn(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := again.Paused()
	if got := again.Get(); got.UploadLimit != 10 || got.Check != "never" || !ok || p.IsZero() {
		t.Errorf("saved %+v, paused %v %+v", got, ok, p)
	}
	if err := s.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := s.Resume(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Paused(); ok || changes != 3 || !slices.Equal(a, activity{"paused", "resumed"}) {
		t.Errorf("paused %v, %d changes, activity %q", ok, changes, a)
	}
}

// What an earlier release saved keeps working.
func TestOpenOld(t *testing.T) {
	db := repotest.Open(t, t.TempDir())
	old := map[string]any{"tidy": "monthly", "wait_mover": false, "cores": 2, "low_priority": true}
	if err := db.Config.Write(map[string]any{config.Settings: old}); err != nil {
		t.Fatal(err)
	}
	s, err := Open(db.Config, db.Feed)
	if err != nil {
		t.Fatal(err)
	}
	want := Defaults()
	want.WaitMover, want.Cores, want.Priority = false, 2, "low"
	if got := s.Get(); got != want || got.Validate() != nil {
		t.Errorf("%+v", got)
	}
}

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Settings)
		ok   bool
	}{
		{"defaults", func(*Settings) {}, true},
		{"no limit", func(v *Settings) { v.UploadLimit = 0; v.LimitFrom, v.LimitTo = "08:00", "08:00" }, true},
		{"over midnight", func(v *Settings) { v.LimitFrom, v.LimitTo = "22:00", "06:30" }, true},
		{"too fast", func(v *Settings) { v.UploadLimit = 100001 }, false},
		{"no hours", func(v *Settings) { v.LimitFrom = v.LimitTo }, false},
		{"24:00", func(v *Settings) { v.LimitTo = "24:00" }, false},
		{"8:00", func(v *Settings) { v.LimitFrom = "8:00" }, false},
		{"priority", func(v *Settings) { v.Priority = "medium" }, false},
		{"cores", func(v *Settings) { v.Cores = -1 }, false},
		{"tidy on friday", func(v *Settings) { v.TidyDay, v.TidyTime = "friday", "23:55" }, true},
		{"tidy never", func(v *Settings) { v.Tidy = "never" }, true},
		{"tidy monthly", func(v *Settings) { v.Tidy = "monthly" }, false},
		{"tidy day", func(v *Settings) { v.TidyDay = "Friday" }, false},
		{"tidy time", func(v *Settings) { v.TidyTime = "5:00" }, false},
		{"cloud", func(v *Settings) { v.TidyCloud = "" }, false},
		{"check", func(v *Settings) { v.Check = "daily" }, false},
		{"percent", func(v *Settings) { v.CheckPercent = 50 }, false},
		{"no wait", func(v *Settings) { v.MoverHours = 0 }, false},
		{"long wait", func(v *Settings) { v.MoverHours = 1000 }, false},
		{"full read", func(v *Settings) { v.FullRead = "daily" }, false},
		{"warn", func(v *Settings) { v.WarnDays = 0 }, false},
	} {
		v := Defaults()
		tc.edit(&v)
		if err := v.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestUploadLimitAt(t *testing.T) {
	loc := time.FixedZone("server", 2*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 27, h, m, 0, 0, loc).UTC() }
	day, night, all := Defaults(), Defaults(), Defaults()
	night.LimitFrom, night.LimitTo = "22:00", "06:00"
	all.LimitHours = false
	for _, tc := range []struct {
		v    Settings
		at   time.Time
		want int
	}{
		{day, at(6, 59), 0},
		{day, at(7, 0), 50},
		{day, at(22, 59), 50},
		{day, at(23, 0), 0},
		{night, at(21, 59), 0},
		{night, at(22, 0), 50},
		{night, at(0, 0), 50},
		{night, at(5, 59), 50},
		{night, at(6, 0), 0},
		{all, at(3, 0), 50},
	} {
		if got := tc.v.UploadLimitAt(tc.at, loc); got != tc.want {
			t.Errorf("%s to %s, hours %v, at %s: %d", tc.v.LimitFrom, tc.v.LimitTo, tc.v.LimitHours, tc.at.In(loc).Format("15:04"), got)
		}
	}
}
