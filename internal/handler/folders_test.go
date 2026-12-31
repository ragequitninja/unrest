package handler

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

// foldersServer serves a host with a share, which the cache pool holds
// part of. Listing places measures the share in the background, so the
// test waits for that before its folder goes.
func foldersServer(t *testing.T) *httptest.Server {
	t.Helper()
	root := t.TempDir()
	for _, p := range []string{"mnt/user/Documents/Taxes", "mnt/cache/Documents"} {
		if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	host := &folders.Fake{Root: root}
	host.SetMounts("30 1 0:40 / /mnt/user rw - fuse.shfs shfs rw\n" +
		"32 1 0:42 / /mnt/cache rw - btrfs /dev/sdb1 rw\n")
	f, err := folders.New(repotest.New(t, filepath.Join(root, "state")), host, array.New(root))
	if err != nil {
		t.Fatal(err)
	}
	srv := serve(t, &Handler{Folders: f, SettingsSize: func() (int64, int64, error) { return 1 << 30, 2140, nil }})
	t.Cleanup(func() {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if _, _, _, ok := f.Size("/mnt/user/Documents"); ok {
				return
			}
		}
	})
	return srv
}

func TestFolders(t *testing.T) {
	srv := foldersServer(t)

	var places struct {
		Shares []struct{ Name, Path string }
		Pools  []struct{ Name, Label string }
		Disks  []any
	}
	if code := call(t, srv, "GET", "/folders/places", "", &places); code != 200 || len(places.Shares) != 1 || places.Shares[0].Path != "/mnt/user/Documents" ||
		len(places.Pools) != 1 || places.Pools[0].Label != "Cache pool" || places.Disks == nil {
		t.Errorf("%d %+v", code, places)
	}

	var list struct {
		Label   string
		Folders []struct {
			Name, Reason, Share string
			Pickable            bool
		}
	}
	if code := call(t, srv, "GET", "/folders?path=/mnt/cache&for=backup", "", &list); code != 200 || list.Label != "Cache pool" || len(list.Folders) != 1 ||
		list.Folders[0].Reason != "part_of_share" || list.Folders[0].Share != "Documents" || !list.Folders[0].Pickable {
		t.Errorf("%d %+v", code, list)
	}
	var p problemDoc
	if code := call(t, srv, "GET", "/folders?path=/mnt/cache&for=nothing", "", &p); code != 400 || p.Detail == "" {
		t.Errorf("%d %+v", code, p)
	}

	var made struct {
		Name, Path string
		Pickable   bool
	}
	if code := call(t, srv, "POST", "/folders", `{"path": "/mnt/user/Documents/Restored"}`, &made); code != 201 || made.Name != "Restored" || !made.Pickable {
		t.Errorf("%d %+v", code, made)
	}
	if code := call(t, srv, "POST", "/folders", `{"path": "/mnt/user/Documents/Restored"}`, &p); code != 409 {
		t.Errorf("made twice: %d", code)
	}
}
