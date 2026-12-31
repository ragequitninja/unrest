package handler

import (
	"context"
	"testing"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/health"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/settings"
)

type fakeStatus struct{}

func (fakeStatus) Status() health.Status {
	return health.Status{SetUp: true, State: health.OK, Next: []health.NextJob{}, Attention: []health.Attention{}, Space: []health.Space{}, Array: array.Status{State: array.Started}, DataFolder: health.DataFolder{State: health.DataReady}, Docker: apps.Docker{State: apps.On}}
}

func TestStatus(t *testing.T) {
	db := repotest.Open(t, t.TempDir())
	ss, err := settings.Open(db.Config, db.Feed)
	if err != nil {
		t.Fatal(err)
	}
	srv := serve(t, &Handler{Status: fakeStatus{}, Settings: ss})
	var got health.Status
	if code := call(t, srv, "GET", "/status", ``, &got); code != 200 || !got.SetUp || got.State != health.OK {
		t.Errorf("%d %+v", code, got)
	}
	var paused health.Status
	if code := call(t, srv, "POST", "/settings/pause", ``, &paused); code != 200 || paused.State != health.OK {
		t.Errorf("pause: %d %+v", code, paused)
	}
}

type fakeArray struct {
	event string
	path  string
}

func (f *fakeArray) Event(_ context.Context, name string) error { f.event = name; return nil }
func (f *fakeArray) DataFolder() health.DataFolder {
	return health.DataFolder{Path: f.path, State: health.DataReady}
}

func (f *fakeArray) MoveData(_ context.Context, p string) (health.DataFolder, error) {
	if p == "/mnt/user/system" {
		return health.DataFolder{}, refuse.Invalid("Not in a share.")
	}
	f.path = p
	return f.DataFolder(), nil
}

func TestArray(t *testing.T) {
	f := &fakeArray{path: "/mnt/cache/system/unrest"}
	srv := serve(t, &Handler{Array: f})
	if code := call(t, srv, "POST", "/array/events/stopping", ``, nil); code != 204 || f.event != "stopping" {
		t.Errorf("event: %d %q", code, f.event)
	}
	if code := call(t, srv, "POST", "/array/events/..%2Fx", ``, nil); code != 400 {
		t.Errorf("not an event: %d", code)
	}
	var d health.DataFolder
	if code := call(t, srv, "GET", "/settings/data-folder", ``, &d); code != 200 || d.Path != f.path {
		t.Errorf("%d %+v", code, d)
	}
	if code := call(t, srv, "PUT", "/settings/data-folder", `{"path": "/mnt/fast/history"}`, &d); code != 200 || d.Path != "/mnt/fast/history" {
		t.Errorf("%d %+v", code, d)
	}
	if code := call(t, srv, "PUT", "/settings/data-folder", `{"path": "/mnt/user/system"}`, nil); code != 400 {
		t.Errorf("in a share: %d", code)
	}
}
