package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/restore"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/server"
)

// fakeRestore answers from one destination, local, and records what it
// is asked.
type fakeRestore struct {
	asked []string
	files restore.FilesInput
}

func (f *fakeRestore) Sources(context.Context) ([]restore.Source, error) {
	return []restore.Source{{Kind: restore.KindFolder, Source: "folder:ab", Name: "/mnt/user/Documents", Label: "Documents", Holders: []restore.Holder{}}}, nil
}

func (f *fakeRestore) Dates(_ context.Context, destID, backupID, source, host string) ([]restore.Date, error) {
	f.asked = append(f.asked, destID, backupID, source+host)
	if destID != "local" {
		return nil, refuse.Missing("No destination " + destID + ".")
	}
	return []restore.Date{{ID: "s1", Kept: restore.KeptLatest}}, nil
}

func (f *fakeRestore) Browse(_ context.Context, destID, snap, p string) (restore.Folder, error) {
	f.asked = append(f.asked, destID, snap, p)
	return restore.Folder{Path: p, Entries: []restore.Entry{}}, nil
}

func (f *fakeRestore) Search(q string) (operations.Task, error) {
	if len(q) < 2 {
		return nil, refuse.Invalid("Type at least two letters of its name.")
	}
	return func(context.Context, func(int, string)) (any, error) {
		return map[string]any{"hits": []restore.Hit{{Name: q}}}, nil
	}, nil
}

func (f *fakeRestore) Download(_ context.Context, destID, snap string, paths []string) (restore.Download, error) {
	f.asked = append(f.asked, append([]string{destID, snap}, paths...)...)
	switch {
	case len(paths) == 1 && paths[0] == "/broken":
		return restore.Download{Name: "x", Size: -1, Zip: true, Write: func(w io.Writer) error {
			_, _ = io.WriteString(w, "PK")
			return errors.New("restic dump: it broke")
		}}, nil
	case len(paths) == 1 && paths[0] == "/gone":
		return restore.Download{Name: "x", Size: 5, Write: func(io.Writer) error { return refuse.Unavailable("Couldn't connect to NAS.") }}, nil
	case len(paths) == 1:
		return restore.Download{Name: "lettre à moi.txt", Size: 5, Write: func(w io.Writer) error { _, err := io.WriteString(w, "hello"); return err }}, nil
	}
	return restore.Download{}, refuse.Missing("Nothing.")
}

func (f *fakeRestore) RestoreFiles(_ context.Context, in restore.FilesInput) (runner.Run, error) {
	f.files = in
	return aRun("r1", runner.KindRestore), nil
}

func (f *fakeRestore) RestoreApp(_ context.Context, in restore.AppInput) (runner.Run, error) {
	if in.App != "container:notes" {
		return runner.Run{}, refuse.Conflict("Docker is turned off.")
	}
	return aRun("r2", runner.KindRestore), nil
}

func (f *fakeRestore) SettingsParts(context.Context, string, string) ([]restore.Part, error) {
	return []restore.Part{{Part: "identity", Paths: []string{"/boot/config/ident.cfg"}}}, nil
}

func (f *fakeRestore) BootDevice(_ context.Context, _, _ string, assignments bool) (restore.Download, error) {
	if !assignments {
		return restore.Download{}, errors.New("asked without them")
	}
	return restore.Download{Name: "tower.zip", Size: -1, Zip: true, Write: func(w io.Writer) error { _, err := io.WriteString(w, "PK"); return err }}, nil
}

func (f *fakeRestore) RestoreSettings(context.Context, restore.SettingsInput) (runner.Run, error) {
	return aRun("r3", runner.KindRestore), nil
}

func restoreServer(t *testing.T) (*httptest.Server, *Handler, *fakeRestore) {
	t.Helper()
	f := &fakeRestore{}
	h := &Handler{Restore: f}
	srv := serve(t, h)
	return srv, h, f
}

func send(t *testing.T, srv *httptest.Server, method, path, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+prefix+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(server.TokenHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp, "read: " + err.Error()
	}
	return resp, string(b)
}

func TestRestoreReads(t *testing.T) {
	srv, _, f := restoreServer(t)
	for _, c := range []struct {
		path   string
		status int
		has    string
	}{
		{"/restore/sources", 200, `"name":"/mnt/user/Documents","source":"folder:ab"`},
		{"/restore/snapshots?destination_id=local&backup_id=docs&source=folder:ab", 200, `"snapshots":[{"id":"s1"`},
		{"/restore/snapshots?destination_id=usb&backup_id=docs&source=folder:ab", 404, "No destination usb."},
		{"/restore/browse?destination_id=local&snapshot=s1&path=/mnt/user/Documents", 200, `{"entries":[],"label":"","path":"/mnt/user/Documents"}`},
	} {
		resp, body := send(t, srv, "GET", c.path, "")
		if resp.StatusCode != c.status || !strings.Contains(body, c.has) {
			t.Errorf("%s: %d %s", c.path, resp.StatusCode, body)
		}
	}
	if want := []string{"local", "docs", "folder:ab", "usb", "docs", "folder:ab", "local", "s1", "/mnt/user/Documents"}; !slices.Equal(f.asked, want) {
		t.Errorf("%q", f.asked)
	}
}

func TestSearch(t *testing.T) {
	srv, h, _ := restoreServer(t)
	resp, body := send(t, srv, "POST", "/restore/search", `{"query":"tax"}`)
	var op api.Operation
	_ = json.Unmarshal([]byte(body), &op)
	if resp.StatusCode != http.StatusAccepted || op.Kind != "restore.search" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if got := repotest.Finished(t, h.Ops, op.Id); got.State != api.SUCCEEDED || (*got.Result)["hits"] == nil {
		t.Errorf("%+v", got)
	}
	if resp, body := send(t, srv, "POST", "/restore/search", `{"query":"t"}`); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}

func TestDownload(t *testing.T) {
	srv, _, _ := restoreServer(t)
	resp, body := send(t, srv, "GET", "/restore/download?destination_id=local&snapshot=s1&path=/mnt/user/a.txt", "")
	if resp.StatusCode != 200 || body != "hello" || resp.Header.Get("Content-Length") != "5" ||
		resp.Header.Get("Content-Disposition") != "attachment; filename*=utf-8''lettre%20%C3%A0%20moi.txt" {
		t.Errorf("%d %q %v", resp.StatusCode, body, resp.Header)
	}
	if resp, _ := send(t, srv, "GET", "/restore/download?destination_id=local&snapshot=s1&path=/a&path=/b", ""); resp.StatusCode != 404 {
		t.Errorf("refused: %d", resp.StatusCode)
	}
	resp, body = send(t, srv, "GET", "/restore/download?destination_id=local&snapshot=s1&path=/gone", "")
	if resp.StatusCode != 503 || !strings.Contains(body, "Couldn't connect to NAS.") || resp.Header.Get("Content-Disposition") != "" {
		t.Errorf("gone before it began: %d %s %v", resp.StatusCode, body, resp.Header)
	}
	// One that breaks part way is cut short, not ended as if whole.
	if resp, body := send(t, srv, "GET", "/restore/download?destination_id=local&snapshot=s1&path=/broken", ""); resp != nil && !strings.HasPrefix(body, "read:") {
		t.Errorf("broken: %v %q", resp.Header, body)
	}
}

func TestRestoreRuns(t *testing.T) {
	srv, _, f := restoreServer(t)
	resp, body := send(t, srv, "POST", "/restore/files", `{"destination_id":"local","snapshot":"s1","paths":["/mnt/user/a.txt"],"existing":"skip"}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"id":"r1"`) || f.files.Existing != "skip" || f.files.Paths[0] != "/mnt/user/a.txt" {
		t.Errorf("%d %s %+v", resp.StatusCode, body, f.files)
	}
	if resp, _ := send(t, srv, "POST", "/restore/files", `{"paths":[]}`); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("nothing chosen: %d", resp.StatusCode)
	}
	if resp, body := send(t, srv, "POST", "/restore/app", `{"destination_id":"local","snapshot":"s1","app":"photos"}`); resp.StatusCode != http.StatusConflict {
		t.Errorf("app: %d %s", resp.StatusCode, body)
	}
	resp, body = send(t, srv, "POST", "/restore/settings", `{"destination_id":"local","snapshot":"s1","paths":["/boot/config/ident.cfg"]}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"id":"r3"`) {
		t.Errorf("settings: %d %s", resp.StatusCode, body)
	}
	if resp, body = send(t, srv, "GET", "/restore/settings/parts?destination_id=local&snapshot=s1", ""); resp.StatusCode != 200 || !strings.Contains(body, `"part":"identity"`) {
		t.Errorf("parts: %d %s", resp.StatusCode, body)
	}
	if resp, body = send(t, srv, "GET", "/restore/settings/download?destination_id=local&snapshot=s1", ""); resp.StatusCode != 400 {
		t.Errorf("without saying whether the assignments are in it: %d %s", resp.StatusCode, body)
	}
	resp, body = send(t, srv, "GET", "/restore/settings/download?destination_id=local&snapshot=s1&assignments=true", "")
	if resp.StatusCode != 200 || body != "PK" || resp.Header.Get("Content-Type") != "application/zip" {
		t.Errorf("zip: %d %q %v", resp.StatusCode, body, resp.Header)
	}
}
