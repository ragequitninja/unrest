package folders

import (
	"slices"
	"sync"
	"testing"
)

func TestPlaceAt(t *testing.T) {
	h := newHost(t)
	for p, want := range map[string]string{
		"/mnt/tank":         "Tank pool",
		"/mnt/cache/":       "Cache pool",
		"/mnt/disks/wd":     "WD Elements 25A3 22 TB",
		"/mnt/user":         "",
		"/mnt/tank/media":   "",
		"/mnt/disk1":        "Array disk 1",
		"/mnt/cache/Photos": "",
	} {
		pl, ok := h.f.PlaceAt(p)
		if ok != (want != "") || pl.Label != want {
			t.Errorf("%s: %+v %v", p, pl, ok)
		}
	}
	if pl, _ := h.f.PlaceAt("/mnt/disks/wd"); !pl.USB || pl.FileSystem != "exfat" || pl.Size != 0 {
		t.Errorf("the disk %+v", pl)
	}
}

func TestMeasured(t *testing.T) {
	h := newHost(t)
	var mu sync.Mutex
	var got []string
	h.f.Measured = func(p string) {
		mu.Lock()
		got = append(got, p)
		mu.Unlock()
	}
	h.f.Want("/mnt/tank", "/mnt/user/Photos")
	h.idle()
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(got)
	if !slices.Equal(got, []string{"/mnt/tank", "/mnt/user/Photos"}) {
		t.Errorf("told %q", got)
	}
}
