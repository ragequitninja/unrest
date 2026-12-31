package handler

import (
	"encoding/json"
	"testing"

	"github.com/ragequitninja/unrest/internal/settings"
)

func TestSettings(t *testing.T) {
	srv, _, ss := jobsServer(t)
	var got settings.Settings
	if code := call(t, srv, "GET", "/settings", ``, &got); code != 200 || got != settings.Defaults() {
		t.Errorf("get: %d %+v", code, got)
	}
	v := settings.Defaults()
	v.UploadLimit, v.LimitFrom, v.LimitTo = 20, "22:00", "06:00"
	body, _ := json.Marshal(v)
	if code := call(t, srv, "PUT", "/settings", string(body), &got); code != 200 || got != v || ss.Get() != v {
		t.Errorf("put: %d %+v", code, got)
	}
	var p problemDoc
	for _, body := range []string{`{"upload_limit": -1}`, `{"tidy": "weekly"}`} {
		if code := call(t, srv, "PUT", "/settings", body, &p); code != 400 || p.Detail == "" {
			t.Errorf("%s: %d %+v", body, code, p)
		}
	}
}

func TestPause(t *testing.T) {
	srv, _, ss := jobsServer(t)
	if code := call(t, srv, "POST", "/settings/pause", ``, nil); code != 200 {
		t.Errorf("pause: %d", code)
	}
	if _, ok := ss.Paused(); !ok {
		t.Error("not paused")
	}
	if code := call(t, srv, "POST", "/settings/resume", ``, nil); code != 200 {
		t.Errorf("resume: %d", code)
	}
	if _, ok := ss.Paused(); ok {
		t.Error("still paused")
	}
}
