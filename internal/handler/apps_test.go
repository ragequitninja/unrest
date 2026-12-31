package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/refuse"
)

type fakeApps struct{}

func (fakeApps) List() apps.List {
	return apps.List{Docker: apps.Docker{State: apps.Down}, VMs: apps.Docker{State: apps.Off}, Apps: []apps.App{
		{ID: "container:photos", Name: "photos", Kind: "container", Containers: []string{"photos"}, BackupIDs: []string{"nightly"},
			Parts: []apps.Part{{Kind: apps.PartFolder, Label: "appdata › photos", Path: "/mnt/user/appdata/photos"}}},
	}}
}

func (fakeApps) Icon(id string) ([]byte, string, error) {
	if id != "container:photos" {
		return nil, "", refuse.Missing(id + " has no icon.")
	}
	return []byte("<svg/>"), "image/svg+xml", nil
}

func appsServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := serve(t, &Handler{Apps: fakeApps{}})
	return srv
}

func TestListApps(t *testing.T) {
	srv := appsServer(t)
	var got map[string]any
	code := call(t, srv, "GET", "/apps", "", &got)
	docker, _ := got["docker"].(map[string]any)
	list, _ := got["apps"].([]any)
	if code != 200 || docker["state"] != "down" || len(list) != 1 {
		t.Errorf("%d %v", code, got)
	}
}

func TestAppIcon(t *testing.T) {
	srv := appsServer(t)
	resp, b := send(t, srv, "GET", "/apps/container:photos/icon", "")
	if resp.StatusCode != 200 || b != "<svg/>" || resp.Header.Get("Content-Type") != "image/svg+xml" ||
		resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%d %q %v", resp.StatusCode, b, resp.Header)
	}
	var p problemDoc
	if code := call(t, srv, "GET", "/apps/nobody/icon", "", &p); code != 404 || p.Detail != "nobody has no icon." {
		t.Errorf("%d %+v", code, p)
	}
}
