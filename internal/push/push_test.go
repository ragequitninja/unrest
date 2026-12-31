package push

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/feed"
)

// nginx takes what is published on a socket, as nchan does.
type nginx struct {
	socket string
	srv    *http.Server
	status int
	hold   chan struct{}

	mu  sync.Mutex
	got []string
}

func (n *nginx) start(t *testing.T) {
	t.Helper()
	_ = os.Remove(n.socket)
	ln, err := net.Listen("unix", n.socket)
	if err != nil {
		t.Fatal(err)
	}
	n.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if n.hold != nil {
			select {
			case <-n.hold:
			case <-r.Context().Done():
				return
			}
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/pub/unrest" || r.URL.Query().Get("buffer_length") == "" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		n.got = append(n.got, string(b))
		w.WriteHeader(n.status)
	})}
	go func() { _ = n.srv.Serve(ln) }()
	t.Cleanup(func() { _ = n.srv.Close() })
}

func (n *nginx) events() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.got)
}

func setup(t *testing.T) (*nginx, *Client) {
	// A socket's path is at most 104 bytes, which a test's own folder is over.
	dir, err := os.MkdirTemp("", "push")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	n := &nginx{socket: filepath.Join(dir, "s"), status: http.StatusAccepted}
	c := New(n.socket)
	c.paused = filepath.Join(dir, "paused")
	return n, c
}

func TestSend(t *testing.T) {
	n, c := setup(t)
	if err := c.Send(t.Context(), []byte("{}")); err == nil {
		t.Error("sent without nginx")
	}
	n.start(t)
	if err := c.Send(t.Context(), []byte(`{"type":"a"}`)); err != nil {
		t.Error(err)
	}
	_ = n.srv.Close()
	n.start(t)
	if err := c.Send(t.Context(), []byte(`{"type":"b"}`)); err != nil {
		t.Errorf("after nginx restarted: %v", err)
	}
	if err := os.WriteFile(c.paused, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.Send(t.Context(), []byte("{}")); err == nil {
		t.Error("sent while paused")
	}
	_ = os.Remove(c.paused)
	n.mu.Lock()
	n.status = http.StatusInsufficientStorage
	n.mu.Unlock()
	if err := c.Send(t.Context(), []byte(`{"type":"c"}`)); err == nil {
		t.Error("nchan out of memory is no error")
	}
	if got := n.events(); !slices.Equal(got, []string{`{"type":"a"}`, `{"type":"b"}`, `{"type":"c"}`}) {
		t.Errorf("%q", got)
	}
}

// With nginx hanging, publishing goes on at once and the oldest events go;
// what is left arrives in order.
func TestHang(t *testing.T) {
	n, c := setup(t)
	n.hold = make(chan struct{})
	n.start(t)
	f := feed.New()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx, c) }()
	defer func() { cancel(); <-done }()
	start := time.Now()
	const sent = 5000
	for i := range sent {
		f.Publish("n", fmt.Sprintf("%05d", i), nil)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("publishing took %v", took)
	}
	close(n.hold)
	last := fmt.Sprintf(`{"type":"n","subject":"%05d","payload":{}}`, sent-1)
	for end := time.Now().Add(10 * time.Second); !slices.Contains(n.events(), last); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the last event didn't come: %d did", len(n.events()))
		}
	}
	got := n.events()
	if !slices.IsSorted(got) || len(got) > 300 {
		t.Errorf("%d events, in order %v", len(got), slices.IsSorted(got))
	}
}
