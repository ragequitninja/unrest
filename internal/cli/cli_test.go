package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urfave/cli/v3"
)

func daemon(t *testing.T, h http.HandlerFunc) (*CLI, *bytes.Buffer) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ub")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	var out bytes.Buffer
	c := New(&out)
	c.Socket = sock
	c.loc = time.UTC
	return c, &out
}

// main runs args as the program's root does.
func (c *CLI) main(args []string) error {
	root := &cli.Command{Name: "unrest", Commands: c.Commands(), Writer: c.Out, ErrWriter: c.Out}
	return root.Run(context.Background(), append([]string{"unrest"}, args...))
}

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func has(t *testing.T, out *bytes.Buffer, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(out.String(), s) {
			t.Errorf("no %q in\n%s", s, out)
		}
	}
}

func TestStatusAndStop(t *testing.T) {
	var stopped string
	c, out := daemon(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/runs":
			send(w, map[string]any{"runs": []map[string]any{
				{"id": "r1", "kind": "backup", "state": "running", "job_name": "Documents", "progress": map[string]int{"permille": 425}},
				{"id": "r2", "kind": "copy", "state": "queued", "from_name": "USB disk", "destination_name": "Backblaze B2"},
				{"id": "r3", "kind": "tidy", "state": "waiting", "destination_name": "USB disk", "detail": "USB disk isn't mounted. It runs once it's back."},
			}})
		case "GET /v1/status":
			send(w, map[string]any{"paused": true, "attention": []map[string]string{{"title": "The USB disk isn't mounted", "text": "Mount it."}}})
		case "POST /v1/runs/r1/stop":
			stopped = "r1"
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
	if err := c.main([]string{"status"}); err != nil {
		t.Fatal(err)
	}
	has(t, out, "Documents", "Running, 42%", "Copy from USB disk to Backblaze B2", "Waiting its turn",
		"Pruning USB disk", "isn't mounted", "Backups are paused", "The USB disk isn't mounted\n  Mount it.")
	if err := c.main([]string{"stop"}); err != nil || stopped != "r1" {
		t.Fatalf("stop: %v %q", err, stopped)
	}
	has(t, out, "Stopping Documents.")
}

func TestRun(t *testing.T) {
	var asked map[string][]string
	c, out := daemon(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/backups":
			send(w, map[string]any{"backups": []map[string]any{{"id": "documents", "name": "Documents"}, {"id": "server", "name": "This server"}}})
		case "POST /v1/backups/run":
			_ = json.NewDecoder(r.Body).Decode(&asked)
			send(w, map[string]any{"runs": []map[string]any{{"id": "r1", "kind": "backup", "state": "queued", "job_name": "This server"}}})
		default:
			http.NotFound(w, r)
		}
	})
	if err := c.main([]string{"run", "this server"}); err != nil {
		t.Fatal(err)
	}
	if len(asked["backup_ids"]) != 1 || asked["backup_ids"][0] != "server" {
		t.Errorf("asked %v", asked)
	}
	has(t, out, "This server: waiting its turn")
	if err := c.main([]string{"run", "Films"}); err == nil || err.Error() != "there is no backup called Films" {
		t.Errorf("%v", err)
	}
}

func TestBackupsAndActivity(t *testing.T) {
	finished := time.Date(2026, 11, 23, 3, 4, 0, 0, time.UTC)
	c, out := daemon(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/backups":
			send(w, map[string]any{"backups": []map[string]any{
				{"id": "documents", "name": "Documents", "destination_id": "usb", "next_run": "2026-11-24T03:00:00Z",
					"last_run": map[string]any{"kind": "backup", "state": "warnings", "finished": finished}},
				{"id": "new", "name": "New", "not_running": "no_destination"},
			}})
		case "GET /v1/destinations":
			send(w, map[string]any{"destinations": []map[string]any{
				{"id": "usb", "name": "USB disk", "state": "away", "problem": "not mounted"},
				{"id": "b2", "name": "Backblaze B2", "state": "not_confirmed"},
			}})
		case "GET /v1/activity":
			if r.URL.Query().Get("limit") != "5" {
				http.Error(w, "limit", http.StatusBadRequest)
				return
			}
			send(w, map[string]any{"runs": []map[string]any{{"kind": "check", "state": "failed", "destination_name": "USB disk",
				"finished": finished, "detail": "USB disk couldn't be reached."}}})
		default:
			http.NotFound(w, r)
		}
	})
	for _, args := range [][]string{{"backups"}, {"destinations"}, {"activity", "--limit", "5"}} {
		if err := c.main(args); err != nil {
			t.Fatal(args, err)
		}
	}
	has(t, out, "Documents  USB disk", "Done with warnings, Mon 23 Nov at 03:04", "Tue 24 Nov at 03:00", "Goes nowhere yet",
		"USB disk      Away: not mounted", "Waiting for you to confirm its recovery key is saved",
		"Checking USB disk  Failed  USB disk couldn't be reached.")
}

func TestProblem(t *testing.T) {
	c, _ := daemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"type":"problem:conflict","title":"Conflict","status":409,"detail":"Backups are paused already."}`))
	})
	if err := c.main([]string{"pause"}); err == nil || err.Error() != "Backups are paused already." {
		t.Errorf("%v", err)
	}
}

func TestEvent(t *testing.T) {
	var got string
	c, _ := daemon(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	})
	if err := c.main([]string{"event", "stopping"}); err != nil || got != "POST /v1/array/events/stopping" {
		t.Errorf("%v %q", err, got)
	}
	c.Socket += ".gone"
	if err := c.main([]string{"event", "stopping"}); err != nil {
		t.Errorf("no daemon: %v", err)
	}
	if err := c.main([]string{"status"}); err == nil {
		t.Error("status answered without a daemon")
	}
}
