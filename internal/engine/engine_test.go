package engine_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/engine"
	"github.com/ragequitninja/unrest/internal/fakehost"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/server"
)

// box is the fake host with the daemon running on it, and what the daemon
// logs and publishes.
type box struct {
	t      *testing.T
	dir    string
	host   *fakehost.Host
	daemon *engine.Daemon
	srv    *httptest.Server
	router routers.Router
	log    *buffer
	events *buffer
	stop   func()
}

// pools is the server with a second pool, for the history to move to.
type pools struct{ *fakehost.Host }

func (p pools) Mounts() (string, error) {
	t, err := p.Host.Mounts()
	if strings.Contains(t, " /mnt/user ") {
		t += "60 1 0:60 / /mnt/fast rw - zfs fast rw\n"
	}
	return t, err
}

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) Send(_ context.Context, ev []byte) error {
	_, err := b.Write(append(ev, '\n'))
	return err
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func up(t *testing.T, dir string, empty bool, pace time.Duration) *box {
	t.Helper()
	h, err := fakehost.Open(dir, empty)
	if err != nil {
		t.Fatal(err)
	}
	h.Pace = pace
	if err := os.MkdirAll(h.Path("/mnt/fast/apps"), 0o755); err != nil {
		t.Fatal(err)
	}
	return on(t, dir, h)
}

// on starts the daemon on h.
func on(t *testing.T, dir string, h *fakehost.Host) *box {
	t.Helper()
	b := &box{t: t, dir: dir, host: h, log: &buffer{}, events: &buffer{}}
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(b.log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	env := h.Env()
	env.Sink, env.Files = b.events, pools{h}
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	if b.router, err = gorillamux.NewRouter(spec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if b.daemon, err = engine.New(ctx, env); err != nil {
		t.Fatal(err)
	}
	b.srv = httptest.NewServer(b.daemon)
	done := make(chan struct{})
	go func() { defer close(done); b.daemon.Run(ctx) }()
	b.stop = sync.OnceFunc(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Minute):
			t.Error("the daemon didn't stop")
		}
		b.srv.Close()
		slog.SetDefault(was)
		if t.Failed() {
			t.Log(b.log)
		}
	})
	t.Cleanup(b.stop)
	return b
}

func (b *box) until(what string, ok func() bool) {
	b.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			b.t.Fatalf("waited for: %s", what)
		}
	}
}

func (b *box) ask(method, path, body string) *http.Response {
	b.t.Helper()
	req, _ := http.NewRequest(method, b.srv.URL+"/v1"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(server.TokenHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	return resp
}

// raw is an answer's status and text; one the contract doesn't allow fails
// the test.
func (b *box) raw(method, path, body string) (int, string) {
	b.t.Helper()
	resp := b.ask(method, path, body)
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(resp.Body)
	req := resp.Request
	route, params, err := b.router.FindRoute(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	if err := openapi3filter.ValidateResponse(req.Context(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route},
		Status:                 resp.StatusCode, Header: resp.Header, Body: io.NopCloser(bytes.NewReader(answer)),
		Options: &openapi3filter.Options{IncludeResponseStatus: true, MultiError: true},
	}); err != nil {
		b.t.Errorf("%s %s: %d breaks the contract: %v", method, path, resp.StatusCode, err)
	}
	return resp.StatusCode, string(answer)
}

func (b *box) call(method, path, body string, out any) int {
	b.t.Helper()
	code, answer := b.raw(method, path, body)
	if out != nil {
		if err := json.Unmarshal([]byte(answer), out); err != nil {
			b.t.Fatalf("%s %s: %v: %s", method, path, err, answer)
		}
	}
	return code
}

// operation starts one and waits for its result.
func (b *box) operation(path, body string, out any) {
	b.t.Helper()
	var op struct {
		ID, State string
		Result    json.RawMessage
	}
	if code := b.call("POST", path, body, &op); code != http.StatusAccepted {
		b.t.Fatalf("POST %s: %d", path, code)
	}
	b.until(path+" is done", func() bool {
		b.call("GET", "/operations/"+op.ID, "", &op)
		return op.State != "PENDING" && op.State != "RUNNING"
	})
	if op.State != "SUCCEEDED" {
		b.t.Fatalf("%s: %s", path, op.State)
	}
	if err := json.Unmarshal(op.Result, out); err != nil {
		b.t.Fatal(err)
	}
}

type step struct{ Name, State string }

type aRun struct {
	ID, State, Trigger, Detail string
	JobID                      string `json:"job_id"`
	Restore                    struct{ Files int }
	Steps                      []step
	Log                        []struct{ Text string }
}

func (b *box) run(id string) aRun {
	b.t.Helper()
	var r aRun
	b.call("GET", "/activity/"+id, "", &r)
	return r
}

func (b *box) ended(id string) aRun {
	b.t.Helper()
	var r aRun
	b.until("run "+id+" ends", func() bool {
		r = b.run(id)
		return slices.Contains([]string{"done", "warnings", "failed", "stopped"}, r.State)
	})
	return r
}

func (b *box) backup(id string) aRun {
	b.t.Helper()
	var out struct{ Runs []aRun }
	if code := b.call("POST", "/backups/run", `{"backup_ids":["`+id+`"]}`, &out); code != http.StatusOK || len(out.Runs) == 0 {
		b.t.Fatalf("run %s: %d %+v", id, code, out)
	}
	return out.Runs[0]
}

type status struct {
	Server, State, Title string
	Backups              int
	SetUp                bool `json:"set_up"`
	Array                struct{ State string }
	Attention            []struct {
		Kind    string
		Subject struct{ ID string }
	}
	DataFolder struct{ Path, State string } `json:"data_folder"`
}

func (b *box) status() status {
	b.t.Helper()
	var s status
	b.call("GET", "/status", "", &s)
	return s
}

// running reports whether Docker runs the container called name.
func (b *box) running(name string) bool {
	l, err := b.host.Docker.Containers(context.Background())
	if err != nil {
		return false
	}
	for _, c := range l {
		if c.Name == name {
			return c.Running
		}
	}
	return false
}

func (b *box) event(name string) {
	b.t.Helper()
	if code := b.call("POST", "/array/events/"+name, "", nil); code != http.StatusNoContent {
		b.t.Errorf("event %s: %d", name, code)
	}
}

func (b *box) array(s array.State) {
	b.t.Helper()
	if err := b.host.SetArray(s); err != nil {
		b.t.Fatal(err)
	}
}

const (
	serverBackup = "server-and-apps-k7qd"
	documents    = "documents-and-photos-m2xa"
	films        = "films-and-music-t4ej"
	machines     = "vm-disks-c5rw"
	toOffice     = "usb-disk-to-office-server"
	history      = "/mnt/cache/system/unrest"
)

// TestAnswers reads every page of the fake server, and gets a file back.
func TestAnswers(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	for _, path := range []string{
		"/status", "/settings", "/settings/data-folder", "/destinations", "/destinations/usb-disk", "/destinations/ssh-key",
		"/backups", "/backups/" + serverBackup, "/copies", "/copies/usb-disk-to-backblaze-b2", "/apps",
		"/folders/places", "/folders?path=/mnt/user/photos&for=backup", "/runs", "/activity?kind=copies&limit=5",
		"/activity?kind=upkeep", "/activity?kind=restores", "/restore/sources",
	} {
		if code, answer := b.raw("GET", path, ""); code != http.StatusOK {
			t.Errorf("GET %s: %d %s", path, code, answer)
		}
	}
	if s := b.status(); s.Server != "Tower" || s.DataFolder.Path != history || s.DataFolder.State != "ready" {
		t.Errorf("%+v", s)
	}

	var src struct {
		Sources []struct{ Label, Source, Kind string }
	}
	b.call("GET", "/restore/sources", "", &src)
	i := slices.IndexFunc(src.Sources, func(s struct{ Label, Source, Kind string }) bool { return s.Label == "documents" })
	if len(src.Sources) < 8 || i < 0 {
		t.Fatalf("sources %+v", src)
	}
	var dates struct{ Snapshots []struct{ ID string } }
	q := url.Values{"destination_id": {"backblaze-b2"}, "backup_id": {documents}, "source": {src.Sources[i].Source}}
	if code := b.call("GET", "/restore/snapshots?"+q.Encode(), "", &dates); code != http.StatusOK || len(dates.Snapshots) < 7 {
		t.Fatalf("dates: %d %+v", code, dates)
	}
	letters := "/mnt/user/documents/Letters"
	q = url.Values{"destination_id": {"backblaze-b2"}, "snapshot": {dates.Snapshots[0].ID}, "path": {letters}}
	var folder struct{ Entries []struct{ Name, Now string } }
	b.call("GET", "/restore/browse?"+q.Encode(), "", &folder)
	now := map[string]bool{}
	for _, e := range folder.Entries {
		now[e.Now] = true
	}
	if !now["same"] || !now["missing"] || !now["there"] {
		t.Errorf("the folder %+v", folder)
	}

	resp := b.ask("GET", "/restore/download?"+q.Encode(), "")
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if z, zerr := zip.NewReader(bytes.NewReader(body), int64(len(body))); err != nil || zerr != nil || len(z.File) != 3 {
		t.Errorf("the zip: %v %v", err, zerr)
	}

	var found struct{ Hits []struct{ Name string } }
	b.operation("/restore/search", `{"query":"council"}`, &found)
	if len(found.Hits) != 2 {
		t.Errorf("found %+v", found)
	}

	draft := letters + "/Letter to the council (draft).odt"
	in, _ := json.Marshal(map[string]any{"destination_id": "usb-disk", "snapshot": dates.Snapshots[0].ID, "paths": []string{draft}, "existing": "keep_both"})
	var r aRun
	if code := b.call("POST", "/restore/files", string(in), &r); code == http.StatusOK {
		t.Error("restored from a destination without that snapshot")
	}
	in = bytes.Replace(in, []byte("usb-disk"), []byte("backblaze-b2"), 1)
	if code := b.call("POST", "/restore/files", string(in), &r); code != http.StatusOK {
		t.Fatalf("restore: %d %+v", code, r)
	}
	if r := b.ended(r.ID); r.State != "done" || r.Restore.Files != 1 {
		t.Errorf("restored %+v", r)
	}
	if _, err := os.Stat(b.host.Path(draft)); err != nil {
		t.Error(err)
	}
	if code := b.call("POST", "/copies/"+toOffice+"/run", "", &r); code != http.StatusOK {
		t.Fatalf("copy: %d", code)
	}
	b.until("the copy waits for a server that doesn't answer", func() bool {
		x := b.run(r.ID)
		return x.State == "waiting" && strings.Contains(x.Detail, "Couldn't connect to Office server")
	})
	if r := b.ended(b.backup(serverBackup).ID); r.State != "done" {
		t.Errorf("the server and its apps: %+v", r)
	}
}

// TestFirstDestination adds one to a new server. Until its recovery key is
// confirmed saved, nothing uses it.
func TestFirstDestination(t *testing.T) {
	b := up(t, t.TempDir(), true, time.Millisecond)
	disk := `"kind":"disk","disk":{"place":"/mnt/disks/Elements","folder":"backups"}`
	var tested struct{ Existing bool }
	b.operation("/destinations/test", `{"destination":{"name":"USB disk",`+disk+`}}`, &tested)
	if tested.Existing {
		t.Error("an empty disk has a backup")
	}
	var made struct {
		Destination struct{ ID, State string }
		RecoveryKey string `json:"recovery_key"`
	}
	if code := b.call("POST", "/destinations", `{"name":"USB disk",`+disk+`}`, &made); code != http.StatusCreated ||
		made.Destination.State != "not_confirmed" || made.RecoveryKey == "" {
		t.Fatalf("added: %d %+v", code, made)
	}
	id := made.Destination.ID
	if code := b.call("POST", "/destinations", `{"name":"Cloud","kind":"s3","s3":{"provider":"other","address":"s3.example.com","bucket":"b","folder":"",
		"access_key_id":"a","secret_access_key":"s","connection":"https"}}`, nil); code != http.StatusCreated {
		t.Fatalf("a second: %d", code)
	}

	job := `{"name":"Papers","folders":["/mnt/user/documents"],"destination_id":"` + id + `"}`
	for path, body := range map[string]string{
		"/backups": job, "/destinations/" + id + "/check": "", "/copies": `{"from_id":"` + id + `","to_id":"cloud"}`,
	} {
		if code, answer := b.raw("POST", path, body); code != http.StatusConflict {
			t.Errorf("%s without a confirmed key: %d %s", path, code, answer)
		}
	}
	if calls := b.host.Restic.Calls(); slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "init ") }) {
		t.Errorf("restic was asked %q", calls)
	}

	if code := b.call("POST", "/destinations/"+id+"/recovery-key/confirm", `{}`, nil); code != http.StatusOK {
		t.Fatalf("confirm: %d", code)
	}
	var papers struct{ ID string }
	if code := b.call("POST", "/backups", job, &papers); code != http.StatusCreated {
		t.Fatalf("a backup: %d", code)
	}
	if r := b.ended(b.backup(papers.ID).ID); r.State != "done" {
		t.Errorf("backed up: %+v", r)
	}
	b.operation("/destinations/test", `{"destination":{"name":"Again",`+disk+`}}`, &tested)
	if !tested.Existing {
		t.Error("the backup there isn't found")
	}
}

// TestSecrets: the recovery key and the S3 secret key go to whoever asks for
// them, and nowhere else.
func TestSecrets(t *testing.T) {
	b := up(t, t.TempDir(), true, time.Millisecond)
	const secret = "wJalrXUtnFEMI-secret"
	in := `{"name":"Cloud","kind":"s3","s3":{"provider":"other","address":"s3.example.com","bucket":"b","folder":"","access_key_id":"AKIA",
		"secret_access_key":"` + secret + `","connection":"https"}}`
	var tested struct{ Existing bool }
	b.operation("/destinations/test", `{"destination":`+in+`}`, &tested)
	var made struct {
		Destination struct{ ID string }
		RecoveryKey string `json:"recovery_key"`
	}
	b.call("POST", "/destinations", in, &made)
	id, key := made.Destination.ID, made.RecoveryKey
	b.call("POST", "/destinations/"+id+"/recovery-key/confirm", `{}`, nil)
	b.operation("/destinations/"+id+"/test", "", &tested)
	var papers struct{ ID string }
	b.call("POST", "/backups", `{"name":"Papers","folders":["/mnt/user/documents"],"destination_id":"`+id+`"}`, &papers)
	r := b.ended(b.backup(papers.ID).ID)
	if r.State != "done" {
		t.Fatalf("backed up: %+v", r)
	}

	for _, path := range []string{"/destinations", "/destinations/" + id, "/status", "/activity/" + r.ID, "/restore/sources"} {
		if _, answer := b.raw("GET", path, ""); strings.Contains(answer, secret) || strings.Contains(answer, key) {
			t.Errorf("GET %s has a secret: %s", path, answer)
		}
	}
	for path, want := range map[string][2]bool{
		"/recovery-key": {true, false}, "/recovery-sheet": {true, false}, "/recovery-sheet?secret=true": {true, true},
	} {
		_, answer := b.raw("POST", "/destinations/"+id+path, "")
		if got := [2]bool{strings.Contains(answer, key), strings.Contains(answer, secret)}; got != want {
			t.Errorf("POST %s has the recovery key and the secret key: %v, want %v", path, got, want)
		}
	}
	b.until("the run's events came", func() bool { return strings.Contains(b.events.String(), r.ID) })
	b.stop()
	own := b.host.Path("/boot/config/plugins/unrest")
	conf, err := os.ReadFile(filepath.Join(own, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	state, err := os.ReadFile(filepath.Join(b.host.Path(history), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{
		"the log": b.log.String(), "an event": b.events.String(), "config.json": string(conf), "state.db": string(state),
	} {
		if strings.Contains(text, secret) || strings.Contains(text, key) {
			t.Errorf("%s has a secret:\n%s", what, text)
		}
	}
	if b, err := os.ReadFile(filepath.Join(own, ".gitignore")); err != nil || string(b) != "secrets/\n" {
		t.Errorf("Unraid Connect isn't told to leave the keys: %q %v", b, err)
	}
}

// TestArrayStops: a backup lets go of an array that is stopping, the app it
// stopped stays stopped, settings can be read and changed meanwhile, and all
// goes on once the array is started.
func TestArrayStops(t *testing.T) {
	b := up(t, t.TempDir(), false, 20*time.Millisecond)
	r := b.backup(serverBackup)
	b.until("the backup reads nextcloud", func() bool {
		return slices.Contains(b.run(r.ID).Steps, step{"container:nextcloud", "running"}) && !b.running("nextcloud")
	})
	b.event("stopping")
	// The array says it is started for a while yet.
	b.event("stopping_docker")
	time.Sleep(50 * time.Millisecond)
	if s := b.status(); s.State != "attention" || s.Title != "The array is stopped" || s.DataFolder.State != "array_stopped" || s.Array.State != "stopping" || s.Backups != 4 {
		t.Errorf("stopping: %+v", s)
	}
	if b.running("nextcloud") {
		t.Error("nextcloud was started while the array stops")
	}
	b.array(array.Stopped)
	b.event("stopped")
	if code := b.call("PATCH", "/backups/"+documents, `{"name":"Papers"}`, nil); code != http.StatusOK {
		t.Errorf("changing a backup: %d", code)
	}
	for path, body := range map[string]string{
		"/backups/run": `{"backup_ids":["` + documents + `"]}`, "/settings/tidy": "", "/destinations/usb-disk/check": "",
	} {
		if code, answer := b.raw("POST", path, body); code != http.StatusConflict || !strings.Contains(answer, "The array is stopped") {
			t.Errorf("%s: %d %s", path, code, answer)
		}
	}
	if code := b.call("DELETE", "/backups/"+films+"?stored=delete", "", nil); code != http.StatusConflict {
		t.Errorf("deleting what a backup stored: %d", code)
	}
	if code := b.call("PUT", "/settings/data-folder", `{"path":"/mnt/fast/apps/history"}`, nil); code != http.StatusConflict {
		t.Errorf("moving the history: %d", code)
	}

	b.array(array.Started)
	b.event("started")
	b.until("the daemon is back", func() bool { return b.status().DataFolder.State == "ready" })
	if x := b.run(r.ID); x.State != "stopped" || !strings.HasPrefix(x.Detail, "Stopped: the array was stopped.") {
		t.Errorf("the run cut short: %+v", x)
	}
	var again aRun
	b.until("it is queued again", func() bool {
		var page struct{ Runs []aRun }
		b.call("GET", "/activity?job="+serverBackup+"&limit=1", "", &page)
		again = page.Runs[0]
		return again.ID != r.ID
	})
	if x := b.ended(again.ID); x.State != "done" {
		t.Errorf("run again: %+v", x)
	}
	b.until("nextcloud runs", func() bool { return b.running("nextcloud") })
	var papers struct{ Name string }
	if b.call("GET", "/backups/"+documents, "", &papers); papers.Name != "Papers" {
		t.Errorf("what was changed is %+v", papers)
	}
}

// TestNoEvents: the array stops and starts, and no script says so.
func TestNoEvents(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	b.array(array.Stopping)
	b.until("the daemon lets go", func() bool { return b.status().DataFolder.State == "array_stopped" })
	b.array(array.Started)
	b.until("the daemon is back", func() bool { return b.status().DataFolder.State == "ready" })
}

// TestShutdown: the app a run stopped is started again when the plugin
// stops, and the run is made again at the next start.
func TestShutdown(t *testing.T) {
	dir := t.TempDir()
	b := up(t, dir, false, 20*time.Millisecond)
	r := b.backup(serverBackup)
	b.until("nextcloud is stopped", func() bool { return !b.running("nextcloud") })
	start := time.Now()
	b.stop()
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("it took %s", took)
	}
	if !b.running("nextcloud") {
		t.Error("nextcloud was left stopped")
	}
	b.host.Pace = time.Millisecond
	b = on(t, dir, b.host)
	if x := b.run(r.ID); x.State != "stopped" {
		t.Errorf("%+v", x)
	}
	b.until("it is run again", func() bool {
		var page struct{ Runs []aRun }
		b.call("GET", "/activity?job="+serverBackup+"&limit=1", "", &page)
		return page.Runs[0].ID != r.ID && page.Runs[0].State == "done"
	})
}

func TestMoveData(t *testing.T) {
	b := up(t, t.TempDir(), false, 20*time.Millisecond)
	for path, want := range map[string]int{
		"/mnt/user/system/history": http.StatusBadRequest, "/etc/history": http.StatusBadRequest, "/mnt/nowhere/history": http.StatusBadRequest,
	} {
		if code, answer := b.raw("PUT", "/settings/data-folder", `{"path":"`+path+`"}`); code < want || code > http.StatusConflict {
			t.Errorf("%s: %d %s", path, code, answer)
		}
	}
	r := b.backup(documents)
	b.until("it runs", func() bool { return b.run(r.ID).State == "running" })
	if code := b.call("PUT", "/settings/data-folder", `{"path":"/mnt/fast/apps/history"}`, nil); code != http.StatusConflict {
		t.Errorf("while a backup runs: %d", code)
	}
	b.ended(r.ID)
	b.until("the copy after it ends", func() bool {
		var l struct{ Runs []aRun }
		b.call("GET", "/runs", "", &l)
		return len(l.Runs) == 0
	})
	var d struct{ Path, State, Pool string }
	if code := b.call("PUT", "/settings/data-folder", `{"path":"/mnt/fast/apps/history"}`, &d); code != http.StatusOK || d.Path != "/mnt/fast/apps/history" || d.State != "ready" || d.Pool != "fast" {
		t.Fatalf("%d %+v", code, d)
	}
	if x := b.run(r.ID); x.State != "warnings" && x.State != "done" {
		t.Errorf("the history didn't come along: %+v", x)
	}
	if _, err := os.Stat(b.host.Path(history)); !os.IsNotExist(err) {
		t.Errorf("the old folder: %v", err)
	}
	b.stop()
	if b = on(t, b.dir, b.host); b.status().DataFolder.Path != "/mnt/fast/apps/history" {
		t.Errorf("after a restart: %+v", b.status())
	}
}

// TestDataMissing: with its pool gone nothing runs and the owner is told, and
// another folder can be chosen.
func TestDataMissing(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	if code := b.call("PUT", "/settings/data-folder", `{"path":"/mnt/fast/apps/history"}`, nil); code != http.StatusOK {
		t.Fatal(code)
	}
	b.stop()
	old := b.host.Path("/mnt/fast/apps/history")
	if err := os.Rename(old, old+".away"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b = on(t, b.dir, b.host)
	s := b.status()
	if s.DataFolder.State != "missing" || s.State != "failed" || len(s.Attention) != 1 || s.Attention[0].Kind != "data_folder" {
		t.Errorf("%+v", s)
	}
	if code := b.call("POST", "/backups/run", `{"backup_ids":["`+documents+`"]}`, nil); code != http.StatusConflict {
		t.Errorf("a backup without it: %d", code)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old+".away", old); err != nil {
		t.Fatal(err)
	}
	b.until("it is back", func() bool { return b.status().DataFolder.State == "ready" })
}

// TestHistoryUnreadable: a history that can't be read doesn't keep backups
// from running.
func TestHistoryUnreadable(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	b.stop()
	name := filepath.Join(b.host.Path(history), "state.db")
	if err := os.WriteFile(name, bytes.Repeat([]byte("not a database"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	b = on(t, b.dir, b.host)
	if s := b.status(); s.DataFolder.State != "ready" || s.Backups != 4 {
		t.Errorf("%+v", s)
	}
	if r := b.ended(b.backup(documents).ID); r.State != "done" {
		t.Errorf("%+v", r)
	}
	if kept, _ := filepath.Glob(name + ".damaged-*"); len(kept) != 1 {
		t.Errorf("kept %q", kept)
	}
}

// TestNoNewShares: a folder at the top of a pool or of /mnt/user is a share,
// which only the owner makes.
func TestNoNewShares(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	var dates struct{ Snapshots []struct{ ID string } }
	docs := url.Values{"destination_id": {"usb-disk"}, "backup_id": {documents}, "source": {"folder:" + jobs.FolderKey("/mnt/user/documents")}}
	b.call("GET", "/restore/snapshots?"+docs.Encode(), "", &dates)
	if len(dates.Snapshots) == 0 {
		t.Fatal("no backups of documents")
	}
	var set struct{ Snapshots []struct{ ID string } }
	b.call("GET", "/restore/snapshots?"+url.Values{"destination_id": {"usb-disk"}, "backup_id": {serverBackup}, "source": {jobs.SettingsTag}}.Encode(), "", &set)
	if len(set.Snapshots) == 0 {
		t.Fatal("no backups of the settings")
	}
	files := func(folder string) (string, string) {
		in, _ := json.Marshal(map[string]any{"destination_id": "usb-disk", "snapshot": dates.Snapshots[0].ID, "paths": []string{"/mnt/user/documents/Letters"}, "existing": "skip", "folder": folder})
		return "/restore/files", string(in)
	}
	settings := func(folder string) (string, string) {
		in, _ := json.Marshal(map[string]any{"destination_id": "usb-disk", "snapshot": set.Snapshots[0].ID, "folder": folder})
		return "/restore/settings", string(in)
	}
	for _, folder := range []string{"/mnt/user/restored", "/mnt/user/restored/a", "/mnt/cache/restored", "/mnt/disk1/restored/a", "/mnt/nowhere/a", "/etc/a"} {
		for what, in := range map[string]func(string) (string, string){"files": files, "settings": settings} {
			if code, answer := b.raw("POST", first(in(folder)), second(in(folder))); code < 400 || code > 499 {
				t.Errorf("%s into %s: %d %s", what, folder, code, answer)
			}
		}
		if _, err := os.Lstat(b.host.Path(folder)); err == nil {
			t.Errorf("%s was made", folder)
		}
	}
	for folder, mode := range map[string]os.FileMode{"/mnt/user/documents/put/back": 0o777, "/mnt/user/appdata/put/back": 0o777, "/mnt/user/documents/old/settings": 0o700} {
		in := files
		if mode == 0o700 {
			in = settings
		}
		var r aRun
		path, body := in(folder)
		if code := b.call("POST", path, body, &r); code != http.StatusOK {
			t.Fatalf("into %s: %d", folder, code)
		}
		if r := b.ended(r.ID); r.State != "done" {
			t.Errorf("into %s: %+v", folder, r)
		}
		for _, p := range []string{folder, filepath.Dir(folder)} {
			if fi, err := os.Stat(b.host.Path(p)); err != nil || fi.Mode().Perm() != mode {
				t.Errorf("%s: %v %v", p, fi, err)
			}
		}
	}

	disk := func(place, folder string) string {
		return `{"destination":{"name":"Here","kind":"disk","disk":{"place":"` + place + `","folder":"` + folder + `"}}}`
	}
	if state, answer := b.tried(disk("/mnt/cache", "backups")); state != "FAILED" || !strings.Contains(answer, "Shares page") {
		t.Errorf("a destination that would be a share: %s %s", state, answer)
	}
	if code, answer := b.raw("POST", "/destinations", `{"name":"Here","kind":"disk","disk":{"place":"/mnt/cache","folder":"backups"}}`); code != http.StatusBadRequest {
		t.Errorf("adding it untested: %d %s", code, answer)
	}
	if _, err := os.Lstat(b.host.Path("/mnt/cache/backups")); err == nil {
		t.Error("testing a destination made a share")
	}
	if state, answer := b.tried(disk("/mnt/cache", "appdata/backups")); state != "SUCCEEDED" {
		t.Errorf("a destination in a share: %s %s", state, answer)
	}
}

func first(a, _ string) string  { return a }
func second(_, b string) string { return b }

// tried tests a destination and gives how that ended and its answer.
func (b *box) tried(body string) (state, answer string) {
	b.t.Helper()
	var op struct{ ID, State string }
	if code, answer := b.raw("POST", "/destinations/test", body); code != http.StatusAccepted {
		return "FAILED", answer
	} else if err := json.Unmarshal([]byte(answer), &op); err != nil {
		b.t.Fatal(err)
	}
	b.until("the test ends", func() bool {
		_, answer = b.raw("GET", "/operations/"+op.ID, "")
		_ = json.Unmarshal([]byte(answer), &op)
		return op.State != "PENDING" && op.State != "RUNNING"
	})
	return op.State, answer
}

// TestDataShareGone: the share the history was in isn't made again.
func TestDataShareGone(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	if code := b.call("PUT", "/settings/data-folder", `{"path":"/mnt/fast/apps/history"}`, nil); code != http.StatusOK {
		t.Fatal(code)
	}
	b.stop()
	if err := os.RemoveAll(b.host.Path("/mnt/fast/apps")); err != nil {
		t.Fatal(err)
	}
	b = on(t, b.dir, b.host)
	if s := b.status(); s.DataFolder.State != "missing" || s.State != "failed" || len(s.Attention) != 1 || s.Attention[0].Kind != "data_folder" || s.Backups != 4 {
		t.Errorf("%+v", s)
	}
	if code := b.call("POST", "/backups/run", `{"backup_ids":["`+documents+`"]}`, nil); code != http.StatusConflict {
		t.Errorf("a backup without it: %d", code)
	}
	if code := b.call("GET", "/settings", "", nil); code != http.StatusOK {
		t.Errorf("settings: %d", code)
	}
	if _, err := os.Lstat(b.host.Path("/mnt/fast/apps")); err == nil {
		t.Error("the share was made again")
	}
	if code := b.call("PUT", "/settings/data-folder", `{"path":"`+history+`"}`, nil); code != http.StatusOK {
		t.Errorf("another: %d", code)
	}
	if r := b.ended(b.backup(documents).ID); r.State != "done" {
		t.Errorf("%+v", r)
	}
}

// secretsIn are the files of keys in the daemon's folder own.
func secretsIn(t *testing.T, own string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(filepath.Join(own, "secrets"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			var b []byte
			b, err = os.ReadFile(p)
			out[p] = string(b)
		}
		return err
	})
	if err != nil || len(out) == 0 {
		t.Fatal(out, err)
	}
	return out
}

// TestSettingsLost: settings that can't be read are left as they are, nothing
// runs, and all goes on once the owner puts them back.
func TestSettingsLost(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	own := b.host.Path("/boot/config/plugins/unrest")
	name := filepath.Join(own, "config.json")
	good, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	_, set := b.raw("GET", "/settings", "")
	keys := secretsIn(t, own)
	b.stop()
	for what, spoil := range map[string]func() error{
		"damaged": func() error { return os.WriteFile(name, good[:len(good)/2], 0o600) },
		"gone":    func() error { return os.Remove(name) },
	} {
		if err := spoil(); err != nil {
			t.Fatal(err)
		}
		was, _ := os.ReadFile(name)
		b = on(t, b.dir, b.host)
		s := b.status()
		if s.State != "failed" || len(s.Attention) != 1 || s.Attention[0].Kind != "settings_unreadable" || s.Title != "The settings can't be read" || !s.SetUp {
			t.Errorf("%s: %+v", what, s)
		}
		for path, body := range map[string]string{
			"/backups/run": `{"backup_ids":["` + documents + `"]}`, "/settings/tidy": "",
			"/destinations": `{"name":"USB disk","kind":"disk","disk":{"place":"/mnt/disks/Elements","folder":"new"}}`,
		} {
			if code, answer := b.raw("POST", path, body); code < 400 || code > 499 {
				t.Errorf("%s: %s: %d %s", what, path, code, answer)
			}
		}
		if code := b.call("PUT", "/settings", strings.Replace(set, `"upload_limit":50`, `"upload_limit":49`, 1), nil); code != http.StatusConflict {
			t.Errorf("%s: a setting: %d", what, code)
		}
		if code := b.call("PUT", "/settings/data-folder", `{"path":"`+history+`"}`, nil); code != http.StatusConflict {
			t.Errorf("%s: the data folder: %d", what, code)
		}
		b.array(array.Stopped)
		b.until("the array is stopped", func() bool { return b.status().DataFolder.State == "array_stopped" })
		b.array(array.Started)
		b.until("the array is started", func() bool { return b.status().DataFolder.State == "missing" })
		if now := secretsIn(t, own); !maps.Equal(now, keys) {
			t.Errorf("%s: the keys changed", what)
		}
		if now, _ := os.ReadFile(name); !bytes.Equal(now, was) {
			t.Errorf("%s: the settings are now %q", what, now)
		}
		if err := os.WriteFile(name, good, 0o600); err != nil {
			t.Fatal(err)
		}
		b.until("they are read again", func() bool { return b.status().DataFolder.State == "ready" })
		if s := b.status(); s.Backups != 4 || s.DataFolder.Path != history {
			t.Errorf("%s: after: %+v", what, s)
		}
		if r := b.ended(b.backup(documents).ID); r.State != "done" {
			t.Errorf("%s: %+v", what, r)
		}
		b.stop()
	}
	if kept, err := os.ReadFile(filepath.Join(own, "config.json.damaged")); err != nil || !bytes.Equal(kept, good[:len(good)/2]) {
		t.Errorf("kept aside: %q %v", kept, err)
	}
}

// A virtual machine is backed up from a snapshot, listed to be restored, and put
// back.
func TestMachines(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	const id = "vm:Home Assistant"
	r := b.ended(b.backup(machines).ID)
	if r.State != "done" || len(r.Steps) != 2 || r.Steps[0] != (step{id, "done"}) {
		t.Fatalf("%+v", r)
	}
	did := strings.Join(b.host.VMs.Did(), "\n")
	if !strings.HasPrefix(did, "snapshot-create-as Home Assistant ") || !strings.Contains(did, "blockcommit Home Assistant hdc") || strings.Contains(did, "Windows") {
		t.Errorf("did\n%s", did)
	}

	var held struct {
		Sources []struct {
			Kind, Source, Name, Label string
			InPlace                   bool `json:"in_place"`
			Holders                   []struct {
				BackupID      string `json:"backup_id"`
				DestinationID string `json:"destination_id"`
			}
		}
	}
	b.call("GET", "/restore/sources", "", &held)
	i := slices.IndexFunc(held.Sources, func(s struct {
		Kind, Source, Name, Label string
		InPlace                   bool `json:"in_place"`
		Holders                   []struct {
			BackupID      string `json:"backup_id"`
			DestinationID string `json:"destination_id"`
		}
	}) bool {
		return s.Source == id
	})
	if i < 0 || held.Sources[i].Kind != "vm" || held.Sources[i].Name != id || held.Sources[i].Label != "Home Assistant" || !held.Sources[i].InPlace {
		t.Fatalf("sources %+v", held.Sources)
	}
	var dates struct{ Snapshots []struct{ ID string } }
	b.call("GET", "/restore/snapshots?destination_id=usb-disk&backup_id="+machines+"&source="+url.QueryEscape(id), "", &dates)
	if len(dates.Snapshots) == 0 {
		t.Fatal("no dates")
	}
	var back aRun
	if code := b.call("POST", "/restore/app", `{"destination_id":"usb-disk","snapshot":"`+dates.Snapshots[0].ID+`","app":"`+id+`"}`, &back); code != http.StatusOK {
		t.Fatalf("restore: %d", code)
	}
	if back = b.ended(back.ID); back.State != "done" {
		t.Errorf("%+v", back)
	}
	did = strings.Join(b.host.VMs.Did()[2:], "|")
	if !strings.HasSuffix(did, "shutdown Home Assistant|define Home Assistant|start Home Assistant") {
		t.Errorf("did %s", did)
	}
	if _, err := os.Stat(b.host.Path("/mnt/cache/domains/Home Assistant/vdisk1.img.before-restore")); err != nil {
		t.Error(err)
	}
}

// TestStack: the commands of two containers run before the stack is stopped. A
// page still open from an earlier release sends one command: that is refused, as
// saving without it would lose it.
func TestStack(t *testing.T) {
	b := up(t, t.TempDir(), false, time.Millisecond)
	var made struct {
		ID   string
		Apps []jobs.App
	}
	const app = `{"name":"Git","destination_id":"usb-disk","apps":[{"id":"forgejo","mode":"stop",`
	if code := b.call("POST", "/backups", app+`"commands":{"forgejo":"forgejo dump","":"pg_dump"}}]}`, &made); code != http.StatusCreated {
		t.Fatalf("%d", code)
	}
	if want := map[string]string{"forgejo-postgres": "pg_dump", "forgejo": "forgejo dump"}; !maps.Equal(made.Apps[0].Commands, want) {
		t.Errorf("commands %q", made.Apps[0].Commands)
	}
	if code, answer := b.raw("PATCH", "/backups/"+made.ID, `{"apps":[{"id":"forgejo","mode":"stop","command":"pg_dump"}]}`); code != http.StatusBadRequest {
		t.Errorf("one command: %d %s", code, answer)
	}
	if r := b.ended(b.backup(made.ID).ID); r.State != "done" {
		t.Errorf("%+v", r)
	}
	want := []string{"exec forgejo-postgres pg_dump", "exec forgejo forgejo dump", "stop forgejo-runner", "stop forgejo", "stop forgejo-valkey", "stop forgejo-postgres",
		"start forgejo-postgres", "start forgejo-valkey", "start forgejo", "start forgejo-runner"}
	if got := b.host.Docker.Calls(); !slices.Equal(got, want) {
		t.Errorf("Docker was asked %q", got)
	}
}

// The server restarts while a backup has nextcloud stopped, and Unraid doesn't
// start it: it is said that it still doesn't run, until it does.
func TestServerRestarts(t *testing.T) {
	if testing.Short() {
		t.Skip("it takes over a minute")
	}
	dir := t.TempDir()
	b := up(t, dir, false, 20*time.Millisecond)
	r := b.backup(serverBackup)
	b.until("nextcloud is stopped", func() bool {
		return slices.Contains(b.run(r.ID).Steps, step{"container:nextcloud", "running"}) && !b.running("nextcloud")
	})
	b.event("stopping")
	b.array(array.Stopped)
	b.event("stopped")
	b.stop()
	if err := errors.Join(os.RemoveAll(b.host.Path("/var/run/unrest")), os.RemoveAll(b.host.Path("/var/lib/docker/unraid-autostart"))); err != nil {
		t.Fatal(err)
	}
	b.array(array.Started)
	b.host.Pace = time.Millisecond
	b = on(t, dir, b.host)
	left := func() bool {
		for _, a := range b.status().Attention {
			if a.Kind == "app_not_started" && a.Subject.ID == "container:nextcloud" {
				return true
			}
		}
		return false
	}
	left()
	// It is told of once it has lasted a minute.
	time.Sleep(time.Minute)
	b.until("nextcloud is told of", left)
	if err := b.host.Docker.Start(context.Background(), "nextcloud"); err != nil {
		t.Fatal(err)
	}
	b.until("nextcloud isn't any more", func() bool { return !left() })
}
