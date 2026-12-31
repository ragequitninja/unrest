package fakehost

import (
	"os"
	"slices"
	"testing"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

func TestHost(t *testing.T) {
	h, err := Open(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	f, err := folders.New(repotest.New(t, t.TempDir()), h, h.Array)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	names := func(ps []folders.Place) (out []string) {
		for _, p := range ps {
			out = append(out, p.Name)
		}
		return out
	}
	p := f.Places()
	for _, c := range []struct{ got, want []string }{
		{names(p.Shares), []string{"appdata", "documents", "domains", "downloads", "isos", "media", "nextcloud", "photos", "system"}},
		{names(p.Pools), []string{"cache"}},
		{names(p.Disks), []string{"disk1", "disk2", "disk3", "disk4"}},
		{names(p.Devices), []string{"Elements", "Seagate_8TB"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
	if got := f.Suggest(); got != "/mnt/cache" {
		t.Errorf("data folder on %q", got)
	}
	if got := f.Reading("/mnt/user/domains"); got.Behind != "/mnt/cache/domains" || !got.Exclusive {
		t.Errorf("%+v", got)
	}
	if got := f.Describe("/mnt/user/domains").Machines; !slices.Equal(got, []string{"Home Assistant"}) {
		t.Errorf("machines %q", got)
	}
	if _, err := os.Stat(h.Path("/mnt/cache/documents/Recipes.txt")); err == nil {
		t.Error("a file is on the cache pool that the mover has taken")
	}

	status := func() array.Status { return h.Array.Status() }
	if err := h.SetMover(true); err != nil || !status().Mover {
		t.Errorf("mover: %+v %v", status(), err)
	}
	if err := h.SetMover(false); err != nil || status().Mover {
		t.Errorf("mover: %+v %v", status(), err)
	}
	for s := range actions {
		if err := h.SetSync(s, false); err != nil || status().Sync != s || status().Paused || s == array.ParityCheck && !status().ParityCheck {
			t.Errorf("%s: %+v %v", s, status(), err)
		}
		if err := h.SetSync(s, true); err != nil || status().Sync != s || !status().Paused {
			t.Errorf("%s paused: %+v %v", s, status(), err)
		}
	}
	if err := h.SetArray(array.Stopped); err != nil || status().State != array.Stopped || status().Sync != "" {
		t.Errorf("stopped: %+v %v", status(), err)
	}
	if p := f.Places(); len(p.Shares)+len(p.Pools)+len(p.Disks) != 0 || len(p.Devices) != 2 {
		t.Errorf("%+v", p)
	}
}
