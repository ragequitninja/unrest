package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/settings"
)

// jobsServer serves the jobs and the settings from a state folder of their
// own.
func jobsServer(t *testing.T) (*httptest.Server, *jobs.Store, *settings.Store) {
	t.Helper()
	db := repotest.Open(t, t.TempDir())
	js, err := jobs.Open(db.Config, db.Feed)
	if err != nil {
		t.Fatal(err)
	}
	js.Suffix = func() string { return "" }
	ss, err := settings.Open(db.Config, db.Feed)
	if err != nil {
		t.Fatal(err)
	}
	srv := serve(t, &Handler{Backups: js, Copies: js, Settings: ss, Status: fakeStatus{}})
	return srv, js, ss
}

// stored has every backup stored at every destination.
type stored struct{}

func (stored) Stored(string, string) bool            { return true }
func (stored) LastRun(string, string) any            { return nil }
func (stored) CopyState(string) jobs.CopyState       { return jobs.CopyState{} }
func (stored) Discard(string) error                  { return nil }
func (stored) LastSize(string, string) (int64, bool) { return 0, false }

func TestBackups(t *testing.T) {
	srv, js, _ := jobsServer(t)
	js.Runs = stored{}
	var b struct {
		ID      string
		Name    string
		Folders []struct{ Path, Kind, Label string }
		Exclude []string
	}
	if code := call(t, srv, "POST", "/backups", `{"name": "Server", "settings": true, "folders": ["/mnt/user/Documents/"], "destination_id": "usb"}`, &b); code != 201 ||
		b.ID != "server" || len(b.Folders) != 1 || b.Folders[0].Path != "/mnt/user/Documents" || b.Folders[0].Kind != "folder" || len(b.Exclude) != 4 {
		t.Errorf("create: %d %+v", code, b)
	}
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "/backups", `{"name": 7}`, 400},
		{"POST", "/backups", `{"name": "server"}`, 400},
		{"PATCH", "/backups/server?change_destination=maybe", `{}`, 400},
		{"PATCH", "/backups/server", `{"destination_id": "b2"}`, 409},
		{"PATCH", "/backups/nope", `{}`, 404},
		{"GET", "/backups/nope", ``, 404},
		{"DELETE", "/backups/server?stored=some", ``, 400},
	} {
		var p problemDoc
		if code := call(t, srv, tc.method, tc.path, tc.body, &p); code != tc.code || p.Detail == "" {
			t.Errorf("%s %s: %d %+v", tc.method, tc.path, code, p)
		}
	}
	if code := call(t, srv, "PATCH", "/backups/server?change_destination=true", `{"destination_id": "b2", "name": "This server"}`, &b); code != 200 || b.Name != "This server" {
		t.Errorf("change: %d %+v", code, b)
	}
	var list struct {
		Backups []struct {
			DestinationID string `json:"destination_id"`
		}
	}
	if code := call(t, srv, "GET", "/backups", ``, &list); code != 200 || len(list.Backups) != 1 || list.Backups[0].DestinationID != "b2" {
		t.Errorf("list: %d %+v", code, list)
	}
	if code := call(t, srv, "DELETE", "/backups/server?stored=delete", ``, nil); code != 204 {
		t.Errorf("remove: %d", code)
	}
	if code := call(t, srv, "GET", "/backups/server", ``, nil); code != 404 {
		t.Errorf("removed: %d", code)
	}
}
