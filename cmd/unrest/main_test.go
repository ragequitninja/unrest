package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	console "github.com/ragequitninja/unrest/internal/cli"
	"github.com/ragequitninja/unrest/internal/fakehost"
)

// quiet is a page nobody has open.
type quiet struct{}

func (quiet) Send(context.Context, []byte) error { return nil }

// TestServe runs the daemon on a socket and asks it for its status from the
// console, as the array's events do, until it is told to stop.
func TestServe(t *testing.T) {
	// A unix socket's path is at most 104 bytes on macOS.
	run, err := os.MkdirTemp("/tmp", "ub")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(run) })
	h, err := fakehost.Open(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	env := h.Env()
	env.Sink = quiet{}
	ask := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := command(console.New(&out)).Run(context.Background(), append([]string{"unrest", "--run-dir", run}, args...))
		return out.String(), err
	}
	if out, err := ask("event", "started"); err != nil || out != "" {
		t.Errorf("an event without the daemon: %q %v", out, err)
	}
	if _, err := ask("status"); err == nil {
		t.Error("a status without the daemon")
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	socket := filepath.Join(run, "api.sock")
	done := make(chan error, 1)
	go func() { done <- serve(ctx, socket, env) }()
	var out string
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if out, err = ask("status"); err == nil {
			break
		}
	}
	if err != nil || out == "" {
		t.Fatalf("status %q %v", out, err)
	}
	if _, err := ask("event", "disks_mounted"); err != nil {
		t.Errorf("an event: %v", err)
	}
	if err := serve(ctx, socket, env); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a second daemon: %v", err)
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("it didn't stop")
	}
	if _, err := os.Stat(socket); err == nil {
		t.Error("its socket is still there")
	}
}
