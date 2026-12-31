package runner

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
)

func TestHistoryAcrossRestart(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Files", usb, w.folders(filepath.Join(w.user, "Photos")))
	w.start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	w.r.settle()
	if err := w.r.Close(context.Background(), Shutdown); err != nil {
		t.Fatal(err)
	}
	r2 := w.reopen()
	d, err := r2.Details(runs[0].ID)
	if err != nil || d.State != Done || len(d.Log) == 0 {
		t.Errorf("%+v %v", d, err)
	}
}

func TestShutdownMidRun(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Files", usb, w.folders(filepath.Join(w.user, "Photos")))
	photos := filepath.Join(w.user, "Photos")
	w.rs.block[photos] = true
	w.r.Start()
	runs, _ := w.r.RunBackups([]string{id}, true)
	<-w.rs.started
	if err := w.r.Close(context.Background(), Shutdown); err != nil {
		t.Fatal(err)
	}
	w.rs.block = map[string]bool{}
	r2 := w.reopen()
	w.clock.add(time.Hour)
	r2.Start()
	defer func() { _ = r2.Close(context.Background(), Shutdown) }()
	r2.settle()
	if d, _ := r2.Details(runs[0].ID); d.State != Stopped || d.Detail != "Stopped: the plugin was stopped or updated while it ran." {
		t.Errorf("%s %q", d.State, d.Detail)
	}
	p, _ := r2.Activity(Query{Job: id})
	if len(p.Runs) != 2 || p.Runs[0].State != Done || p.Runs[0].Trigger != TriggerUser {
		t.Errorf("%+v", p.Runs)
	}
}

func TestCrashMidRun(t *testing.T) {
	w := newWorld(t)
	usb := w.disk("USB disk", "usb")
	id := w.backup("Files", usb, w.folders(filepath.Join(w.user, "Photos")))
	started := monday
	dead := &entry{Run: Run{ID: "dead", Kind: KindBackup, State: Running, Trigger: TriggerSchedule, JobID: id, Queued: monday, Started: &started,
		Steps: []Step{{Kind: StepFolder, State: Running}}}, Key: "backup:" + id}
	if err := w.db.SetDocument(context.Background(), repository.Queue, queueFileData{Running: dead}); err != nil {
		t.Fatal(err)
	}
	r2 := w.reopen()
	w.clock.add(time.Hour)
	r2.Start()
	defer func() { _ = r2.Close(context.Background(), Shutdown) }()
	r2.settle()
	d, err := r2.Details("dead")
	if err != nil || d.State != Stopped || d.Detail != "Stopped: the server or the plugin stopped while it ran." || d.Steps[0].State != Skipped {
		t.Errorf("%+v %v", d.Run, err)
	}
	if p, _ := r2.Activity(Query{Job: id}); len(p.Runs) != 2 || p.Runs[0].Trigger != TriggerMissed || p.Runs[0].State != Done {
		t.Errorf("%+v", p.Runs)
	}
}

func TestHistoryBounds(t *testing.T) {
	w := newWorld(t)
	r := w.r
	ctx := context.Background()
	old := monday.Add(-400 * 24 * time.Hour)
	err := w.db.InTx(ctx, func(tx *repository.Repository) error {
		if err := tx.Q().InsertRun(ctx, toRow(&entry{Run: Run{ID: "ancient", Kind: KindBackup, State: Done, Queued: old, Started: &old}})); err != nil {
			return err
		}
		for i := range maxRuns + 3 {
			at := monday.Add(time.Duration(i) * time.Second)
			e := &entry{Run: Run{ID: fmt.Sprint("r", i), Kind: KindBackup, State: Done, Queued: at, Started: &at}}
			if err := tx.Q().InsertRun(ctx, toRow(e)); err != nil {
				return err
			}
			if i >= maxRuns+3-600 {
				err := tx.Q().InsertRunDetails(ctx, db.InsertRunDetailsParams{RunID: e.ID, UnreadableFiles: "[]", DamagedFiles: "[]",
					Log: repository.JSON([]LogLine{{At: at, Text: "a line"}})})
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.record(&run{Run: Run{ID: "new", Kind: KindBackup, State: Done, Queued: monday, Started: &monday}})
	r.mu.Unlock()

	runs, details := count(t, w, "runs"), count(t, w, "run_details")
	if runs != maxRuns || details != maxNotes {
		t.Errorf("%d runs, %d details kept", runs, details)
	}
	for _, id := range []string{"ancient", "r3"} {
		if _, err := r.Details(id); err == nil {
			t.Errorf("%s kept", id)
		}
	}
	if _, err := r.Details("r4"); err != nil {
		t.Errorf("r4: %v", err)
	}
	oldest := fmt.Sprint("r", maxRuns+2-maxNotes)
	if d, _ := r.Details(oldest); len(d.Log) != 0 || d.UnreadableFiles == nil {
		t.Errorf("trimmed details %+v", d)
	}
	for _, id := range []string{fmt.Sprint("r", maxRuns+3-maxNotes), fmt.Sprint("r", maxRuns+2)} {
		if d, _ := r.Details(id); len(d.Log) != 1 {
			t.Errorf("kept details %+v", d)
		}
	}
}

func count(t *testing.T, w *world, table string) int {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(w.dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRowContext(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
