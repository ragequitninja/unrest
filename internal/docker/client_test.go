package docker

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// serve is a Docker that answers with h.
func serve(t *testing.T, h http.HandlerFunc) *Client {
	dir, err := os.MkdirTemp("", "ub")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: h}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { _ = s.Close() })
	return New(filepath.Join(dir, "s"))
}

func TestErrors(t *testing.T) {
	status, body := 0, ""
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, version+"/") {
			t.Errorf("asked %s", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	say := func(code int, message string) {
		b, _ := json.Marshal(map[string]string{"message": message})
		status, body = code, string(b)
	}
	say(404, "No such container: x")
	if err := c.Start(t.Context(), "x"); !errors.Is(err, ErrMissing) {
		t.Errorf("missing: %v", err)
	}
	// The container is there, and what it needs isn't.
	say(404, "network lan not found")
	if err := c.Start(t.Context(), "x"); errors.Is(err, ErrMissing) || err == nil || err.Error() != "network lan not found" {
		t.Errorf("no network: %v", err)
	}
	say(500, " port is already allocated\n")
	if err := c.Start(t.Context(), "x"); err == nil || errors.Is(err, ErrDown) || err.Error() != "port is already allocated" {
		t.Errorf("port: %v", err)
	}
	status, body = 502, "<html>"
	if err := c.Start(t.Context(), "x"); err == nil || err.Error() != "502 Bad Gateway" {
		t.Errorf("not Docker's: %v", err)
	}
}

// TestNames: a name can't lead to another part of the API.
func TestNames(t *testing.T) {
	var got string
	c := serve(t, func(_ http.ResponseWriter, r *http.Request) { got = r.URL.EscapedPath() })
	_ = c.Stop(t.Context(), "../images/x?y", 0)
	if got != version+"/containers/..%2Fimages%2Fx%3Fy/stop" {
		t.Error(got)
	}
}

func TestContainersLeavesOut(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id":"1","Names":["/web/db","/db"],"State":"running"},{"Id":"2","Names":["/gone"],"State":"dead"},
			{"Id":"3","Names":["/going"],"State":"removing"},{"Id":"4","Names":["/loop"],"State":"restarting"},{"Id":"5","Names":null,"State":"created"}]`))
	})
	l, err := c.Containers(t.Context())
	if err != nil || len(l) != 2 || l[0].Name != "db" || l[1].Name != "loop" || !l[1].Running {
		t.Errorf("%+v %v", l, err)
	}
}

func TestUnframe(t *testing.T) {
	var out bytes.Buffer
	in := "\x01\x00\x00\x00\x00\x00\x00\x02hi\x02\x00\x00\x00\x00\x00\x00\x01!"
	if err := unframe(&out, strings.NewReader(in)); err != nil || out.String() != "hi!" {
		t.Errorf("%q %v", out.String(), err)
	}
	if err := unframe(&out, strings.NewReader(in[:9])); err == nil {
		t.Error("cut short, and taken")
	}
}

func TestScripts(t *testing.T) {
	c := New("")
	c.scripts = t.TempDir()
	if err := c.Make(t.Context(), "x", &bytes.Buffer{}); err == nil || !strings.HasPrefix(err.Error(), "Unraid's update_container script failed") {
		t.Errorf("no script: %v", err)
	}
	if err := os.WriteFile(filepath.Join(c.scripts, "rebuild_container"), []byte("#!/bin/sh\necho \"$#:$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := c.Rebuild(t.Context(), "a;$(b) c", &out); err != nil || out.String() != "1:a;$(b) c\n" {
		t.Errorf("%q %v", out.String(), err)
	}
}
