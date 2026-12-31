package handler

import (
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/runner"
)

func aRun(id, kind string) runner.Run {
	return runner.Run{ID: id, Kind: kind, State: runner.Queued, Trigger: runner.TriggerUser, Steps: []runner.Step{}}
}

// fakeRuns queues whatever it is asked and records it.
type fakeRuns struct {
	asked   []string
	stopped []string
	query   runner.Query
}

func (f *fakeRuns) ListRuns() []runner.Run { return []runner.Run{aRun("r1", runner.KindBackup)} }

func (f *fakeRuns) StopRun(id string) error {
	if id != "r1" {
		return refuse.Missing("There is no run " + id + ".")
	}
	f.stopped = append(f.stopped, id)
	return nil
}

func (f *fakeRuns) RunBackups(ids []string, copies bool) ([]runner.Run, error) {
	if len(ids) == 0 {
		return nil, refuse.Invalid("Choose the backups to run.")
	}
	f.asked = append(f.asked, "backups", ids[0], map[bool]string{true: "copies", false: "alone"}[copies])
	return []runner.Run{aRun("r2", runner.KindBackup)}, nil
}

func (f *fakeRuns) RunCopy(id string) (runner.Run, error) {
	f.asked = append(f.asked, "copy", id)
	return aRun("r3", runner.KindCopy), nil
}

func (f *fakeRuns) Tidy() ([]runner.Run, error) {
	f.asked = append(f.asked, "tidy")
	return []runner.Run{aRun("r4", runner.KindTidy), aRun("r5", runner.KindTidy)}, nil
}

func (f *fakeRuns) Check(id string) (runner.Run, error) {
	f.asked = append(f.asked, "check", id)
	return aRun("r6", runner.KindCheck), nil
}

func (f *fakeRuns) Repair(id, from string, _ bool) (runner.Run, error) {
	if id != "b2" {
		return runner.Run{}, refuse.Conflict("No check of USB disk has found damage, so there is nothing to repair.")
	}
	f.asked = append(f.asked, "repair", id, from)
	return aRun("r7", runner.KindRepair), nil
}

func (f *fakeRuns) Activity(q runner.Query) (runner.Page, error) {
	f.query = q
	if q.Kind == "films" {
		return runner.Page{}, refuse.Invalid("kind is all, backups, copies, upkeep or restores.")
	}
	return runner.Page{Runs: []runner.Run{aRun("r1", runner.KindBackup)}, Next: "1_r1"}, nil
}

func (f *fakeRuns) Details(id string) (runner.Details, error) {
	if id != "r1" {
		return runner.Details{}, refuse.Missing("There is no run " + id + ".")
	}
	return runner.Details{Run: aRun("r1", runner.KindBackup), Log: []runner.LogLine{}, UnreadableFiles: []runner.UnreadableFile{}, DamagedFiles: []runner.DamagedFile{}}, nil
}

func runsServer(t *testing.T) (*httptest.Server, *fakeRuns) {
	t.Helper()
	f := &fakeRuns{}
	srv := serve(t, &Handler{Runs: f, Activity: f})
	return srv, f
}

func TestRuns(t *testing.T) {
	srv, f := runsServer(t)
	var list struct{ Runs []runner.Run }
	if code := call(t, srv, "GET", "/runs", ``, &list); code != 200 || len(list.Runs) != 1 {
		t.Errorf("list: %d %+v", code, list)
	}
	if code := call(t, srv, "POST", "/backups/run", `{"backup_ids": ["docs"]}`, &list); code != 200 || list.Runs[0].ID != "r2" {
		t.Errorf("backups: %d %+v", code, list)
	}
	call(t, srv, "POST", "/backups/run", `{"backup_ids": ["docs"], "copies": false}`, nil)
	var p problemDoc
	for _, body := range []string{`{"backup_ids": []}`, `{"ids": ["docs"]}`} {
		if code := call(t, srv, "POST", "/backups/run", body, &p); code != 400 {
			t.Errorf("%s: %d", body, code)
		}
	}
	var run runner.Run
	if code := call(t, srv, "POST", "/copies/c-1/run", ``, &run); code != 200 || run.ID != "r3" {
		t.Errorf("copy: %d %+v", code, run)
	}
	if code := call(t, srv, "POST", "/settings/tidy", ``, &list); code != 200 || len(list.Runs) != 2 {
		t.Errorf("tidy: %d %+v", code, list)
	}
	if code := call(t, srv, "POST", "/destinations/usb/check", ``, &run); code != 200 || run.ID != "r6" {
		t.Errorf("check: %d %+v", code, run)
	}
	if code := call(t, srv, "POST", "/destinations/b2/repair", `{"from_id": "usb"}`, &run); code != 200 || run.ID != "r7" {
		t.Errorf("repair: %d %+v", code, run)
	}
	if code := call(t, srv, "POST", "/destinations/usb/repair", `{}`, &p); code != 409 {
		t.Errorf("repair undamaged: %d", code)
	}
	want := []string{"backups", "docs", "copies", "backups", "docs", "alone", "copy", "c-1", "tidy", "check", "usb", "repair", "b2", "usb"}
	if !slices.Equal(f.asked, want) {
		t.Errorf("asked %q", f.asked)
	}
	if code := call(t, srv, "POST", "/runs/r1/stop", ``, nil); code != 204 || !slices.Equal(f.stopped, []string{"r1"}) {
		t.Errorf("stop: %d", code)
	}
	if code := call(t, srv, "POST", "/runs/r9/stop", ``, &p); code != 404 {
		t.Errorf("stop another: %d", code)
	}
}
