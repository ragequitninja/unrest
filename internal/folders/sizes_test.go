package folders

import (
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

func TestSizes(t *testing.T) {
	h := withSeams(newHost(t))
	h.write("mnt/disks/wd/backups/data/pack", 300)
	h.write("mnt/disks/wd/old-laptop/notes.txt", 4)
	if _, _, _, ok := h.f.Size("/mnt/user/Photos"); ok {
		t.Fatal("measured before asked")
	}
	h.f.Want("/mnt/user/Photos/", "/mnt/tank", "/mnt/cache", "/mnt/disks/wd")
	h.idle()
	for p, want := range map[string][2]int64{
		"/mnt/user/Photos": {30, 2}, // not the snapshot folder, not the remote mounted inside
		"/mnt/tank":        {16, 2}, // its own dataset is the same pool
		"/mnt/cache":       {0, 0},  // Docker's image file left out
		"/mnt/disks/wd":    {4, 1},  // the destination's folder left out
	} {
		b, n, at, ok := h.f.Size(p)
		if !ok || b != want[0] || n != want[1] || time.Since(at) > time.Minute {
			t.Errorf("%s: %d bytes, %d files, %v %v", p, b, n, at, ok)
		}
	}

	h.write("mnt/user/Photos/new.jpg", 5)
	h.f.Want("/mnt/user/Photos")
	h.idle()
	if b, _, _, _ := h.f.Size("/mnt/user/Photos"); b != 30 {
		t.Errorf("measured again while fresh: %d", b)
	}
	h.f.Record("/mnt/user/Photos", 35, 3, time.Now().Add(-Stale-time.Minute))
	h.f.Want("/mnt/user/Photos")
	h.idle()
	if b, n, _, _ := h.f.Size("/mnt/user/Photos"); b != 35 || n != 3 {
		t.Errorf("stale, measured again: %d %d", b, n)
	}

	again, err := New(repotest.New(t, h.fake.Path("/state")), h.fake, &h.array)
	if err != nil {
		t.Fatal(err)
	}
	if b, _, _, ok := again.Size("/mnt/tank"); !ok || b != 16 {
		t.Errorf("not kept: %d %v", b, ok)
	}
}

func TestMeasureNow(t *testing.T) {
	h := withSeams(newHost(t))
	if _, err := h.f.Measure([]string{"/etc"}); refuse.Problem(err).Status != 400 {
		t.Errorf("/etc: %v", err)
	}
	work, err := h.f.Measure([]string{"/mnt/user/Photos", "/mnt/user/media", "/mnt/user/Gone"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := work(t.Context(), func(int, string) {})
	if err != nil {
		t.Fatal(err)
	}
	got := res.(map[string]any)["folders"].([]Measurement)
	if len(got) != 3 || *got[0].Size != 30 || *got[1].Size != 9 || !got[2].Missing || got[2].Size != nil {
		t.Errorf("%+v", got)
	}
}

func TestClose(t *testing.T) {
	h := newHost(t)
	h.f.Want("/mnt/user/Photos")
	h.f.Close()
	h.f.Want("/mnt/tank")
	h.idle()
	if _, _, _, ok := h.f.Size("/mnt/tank"); ok {
		t.Error("measured after Close")
	}
}
