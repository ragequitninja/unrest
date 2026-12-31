package jobs

import "testing"

func TestForget(t *testing.T) {
	for _, tc := range []struct {
		k    Keep
		want Forget
	}{
		{presets[Recommended], Forget{Within: "7d", WithinWeekly: "28d", WithinMonthly: "12m"}},
		{presets[Fewer], Forget{Within: "7d", WithinWeekly: "28d", WithinMonthly: "3m"}},
		{presets[More], Forget{Within: "14d", WithinWeekly: "56d", WithinMonthly: "24m", WithinYearly: "5y"}},
		{Keep{Custom, 0, 4, 0, 0}, Forget{WithinWeekly: "28d"}},
		{Keep{Custom, 2, 0, 0, 0}, Forget{Within: "2d"}},
		{Keep{Custom, 0, 0, 0, 0}, Forget{Last: 1}},
	} {
		if got := tc.k.Forget(); got != tc.want {
			t.Errorf("%+v: %+v", tc.k, got)
		}
	}
}

func TestKeepSet(t *testing.T) {
	for _, tc := range []struct {
		k       Keep
		forCopy bool
		want    Keep
		ok      bool
	}{
		{Keep{Preset: Fewer, Days: 99}, false, presets[Fewer], true},
		{Keep{Custom, 0, 2, 0, 1}, false, Keep{Custom, 0, 2, 0, 1}, true},
		{Keep{Same, 7, 4, 12, 0}, true, Keep{Same, 7, 4, 12, 0}, true},
		{Keep{Same, 7, 4, 12, 0}, false, Keep{}, false},
		{Keep{Custom, -1, 0, 0, 0}, false, Keep{}, false},
		{Keep{Preset: "standard"}, false, Keep{}, false},
	} {
		got, err := tc.k.set(tc.forCopy)
		if (err == nil) != tc.ok || tc.ok && got != tc.want {
			t.Errorf("%+v, copy %v: %+v %v", tc.k, tc.forCopy, got, err)
		}
	}
}

func TestKeepFor(t *testing.T) {
	b := Backup{Keep: Keep{Custom, 2, 0, 0, 0}}
	if got := (Copy{Keep: Keep{Preset: Same}}).KeepFor(b); got != b.Keep {
		t.Errorf("same: %+v", got)
	}
	if got := (Copy{Keep: presets[More]}).KeepFor(b); got != presets[More] {
		t.Errorf("its own: %+v", got)
	}
}
