package server_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/server"
)

// handler answers the operations the tests ask for; any other panics.
type handler struct {
	api.StrictServerInterface
	asked int
}

func (h *handler) ShowRecoveryKey(context.Context, api.ShowRecoveryKeyRequestObject) (api.ShowRecoveryKeyResponseObject, error) {
	h.asked++
	return api.ShowRecoveryKey200JSONResponse{}, nil
}

func (h *handler) RemoveBackup(context.Context, api.RemoveBackupRequestObject) (api.RemoveBackupResponseObject, error) {
	panic("a bug, /secret/place")
}

func TestServer(t *testing.T) {
	h := &handler{}
	srv, err := server.New(h)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(method, path, body, token string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			r.Header.Set(server.TokenHeader, token)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	const key = "/v1/destinations/usb/recovery-key"
	for _, c := range []struct {
		name, method, path, body, token string
		code                            int
		problem                         string
	}{
		{"a secret without a token", "POST", key, "", "", http.StatusForbidden, "token-needed"},
		{"a secret with a wrong one", "POST", key, "", "yes", http.StatusForbidden, "token-needed"},
		{"nothing there", "GET", "/v1/nothing", "", "1", http.StatusNotFound, "not-found"},
		{"outside the API", "GET", "/", "", "1", http.StatusNotFound, "not-found"},
		{"the wrong method", "GET", key, "", "1", http.StatusMethodNotAllowed, "method-not-allowed"},
		{"a body that isn't allowed", "POST", "/v1/restore/files", `{"paths":"all"}`, "1", http.StatusBadRequest, "invalid-request"},
		{"a body too large", "POST", "/v1/restore/files", `{"folder":"` + strings.Repeat("a", 2<<20) + `"}`, "1", http.StatusRequestEntityTooLarge, "too-large"},
		{"a bug", "DELETE", "/v1/backups/x", "", "1", http.StatusInternalServerError, "internal"},
	} {
		code, answer := ask(c.method, c.path, c.body, c.token)
		if code != c.code || !strings.Contains(answer, `"problem:`+c.problem+`"`) || strings.Contains(answer, "/secret/place") {
			t.Errorf("%s: %d %s", c.name, code, answer)
		}
	}
	if h.asked != 0 {
		t.Error("the handler was asked for a secret")
	}
	if code, _ := ask("POST", key, "", "1"); code != http.StatusOK || h.asked != 1 {
		t.Errorf("a secret with a token: %d", code)
	}
}

// Every operation that can answer with a secret is marked so in the contract.
func TestSecretsMarked(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	marked := map[string]bool{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if op.Extensions["x-secret"] == true {
				marked[method+" "+path] = true
			}
		}
	}
	for _, op := range []string{"POST /v1/destinations", "POST /v1/destinations/{id}/recovery-key", "POST /v1/destinations/{id}/recovery-sheet",
		"GET /v1/restore/download", "GET /v1/restore/settings/download"} {
		if !marked[op] {
			t.Errorf("%s isn't marked; %v are", op, marked)
		}
	}
}

func TestListen(t *testing.T) {
	// A unix socket's path is at most 104 bytes on macOS.
	dir, err := os.MkdirTemp("/tmp", "ub")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "run", "api.sock")
	ln, err := server.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
	if _, err := server.Listen(path); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a second daemon: %v", err)
	}
	// As a daemon that is killed leaves it.
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = ln.Close()
	if ln, err = server.Listen(path); err != nil {
		t.Fatalf("after one that died: %v", err)
	}
	_ = ln.Close()
}
