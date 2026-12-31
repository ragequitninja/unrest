// Command dev serves the page and the daemon on this machine, with the fake
// host as the server: what the webGui, its api.php and nchan do on Unraid is
// done here. It is no part of a release.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/engine"
	"github.com/ragequitninja/unrest/internal/fakehost"
	"github.com/ragequitninja/unrest/internal/product"
	"github.com/ragequitninja/unrest/internal/server"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8090", "where to listen; only this machine should reach it")
	dir := flag.String("dir", ".dev/host", "the fake server's folder")
	empty := flag.Bool("empty", false, "a new server without a destination, in a folder of its own")
	ui := flag.String("ui", "ui/dist", "the built page")
	flag.Parse()
	if *empty {
		*dir += "-empty"
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *addr, *dir, *ui, *empty); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, addr, dir, ui string, empty bool) error {
	host, err := fakehost.Open(dir, empty)
	if err != nil {
		return err
	}
	b := &bridge{host: host, token: rand.Text(), subs: map[chan string]bool{}}
	env := host.Env()
	env.Sink = b
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if b.daemon, err = engine.New(ctx, env); err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", b.page)
	mux.HandleFunc("/api.php", b.api)
	mux.HandleFunc("GET /sub/"+product.Channel, b.events)
	mux.HandleFunc("POST /dev/array/{state}", b.array)
	mux.HandleFunc("POST /dev/mover/{state}", b.mover)
	mux.HandleFunc("POST /dev/sync/{$}", b.sync)
	mux.HandleFunc("POST /dev/sync/{kind}", b.sync)
	mux.Handle("GET /ui/", http.StripPrefix("/ui/", http.FileServer(http.Dir(ui))))
	// The streams of events end with ctx, or Shutdown would wait for them.
	srv := &http.Server{Handler: mux, BaseContext: func(net.Listener) context.Context { return ctx }}
	log.Printf("http://%s", ln.Addr())
	var bg sync.WaitGroup
	bg.Go(func() { b.daemon.Run(ctx) })
	bg.Go(func() {
		<-ctx.Done()
		closing, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(closing)
	})
	err = srv.Serve(ln)
	bg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

type bridge struct {
	host   *fakehost.Host
	daemon *engine.Daemon
	token  string

	mu   sync.Mutex
	subs map[chan string]bool
}

var pageText = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en">
<meta charset="utf-8">
<title>Backups</title>
<link rel="stylesheet" href="/ui/app.css">
<body>
<form method="post" target="out" style="float: right">
<button formaction="/dev/array/stopped">Stop the array</button>
<button formaction="/dev/array/started">Start the array</button>
<button formaction="/dev/mover/on">Start the mover</button>
<button formaction="/dev/mover/off">End it</button>
<button formaction="/dev/sync/parity_check">Check parity</button>
<button formaction="/dev/sync/parity_check?paused">Pause it</button>
<button formaction="/dev/sync/rebuild">Rebuild a disk</button>
<button formaction="/dev/sync/">End it</button>
</form>
<iframe name="out" hidden></iframe>
<div id="{{.Name}}" data-api="/api.php" data-csrf="{{.Token}}" data-theme="black" data-os-version="7.4.0"></div>
<script>
window.NchanSubscriber = class {
  constructor(url) { this.url = url; this.fns = {} }
  on(name, fn) { this.fns[name] = fn; return this }
  start() {
    this.source = new EventSource(this.url)
    this.source.onopen = () => this.fns.connect?.()
    this.source.onerror = () => this.fns.disconnect?.()
    this.source.onmessage = (e) => this.fns.message?.(e.data)
  }
  stop() { this.source?.close() }
}
</script>
<script type="module" src="/ui/app.js"></script>
`))

func (b *bridge) page(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pageText.Execute(w, map[string]string{"Name": product.Name, "Token": b.token})
}

var carried = regexp.MustCompile(`^/v1/(?:[A-Za-z0-9/_.~:@+,-]|%[0-9A-Fa-f]{2})+$`)

// api is the plugin's api.php.
func (b *bridge) api(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query()
	method, body := http.MethodGet, ""
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		from = r.PostForm
		if from.Get("csrf_token") != b.token {
			http.Error(w, "wrong csrf_token", http.StatusForbidden)
			return
		}
		method, body = from.Get("method"), from.Get("body")
	}
	path := from.Get("path")
	plain, err := url.PathUnescape(path)
	if err != nil || !carried.MatchString(path) || strings.Contains(plain+"/", "/../") {
		http.Error(w, "that path isn't carried", http.StatusBadRequest)
		return
	}
	target := "http://localhost" + path
	if q := from.Get("query"); q != "" {
		target += "?" + q
	}
	req, err := http.NewRequestWithContext(r.Context(), method, target, strings.NewReader(body))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.Method == http.MethodPost {
		req.Header.Set(server.TokenHeader, "1")
	}
	b.daemon.ServeHTTP(w, req)
}

// Send implements feed.Sink.
func (b *bridge) Send(_ context.Context, event []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs {
		select {
		case s <- string(event):
		default:
		}
	}
	return nil
}

func (b *bridge) events(w http.ResponseWriter, r *http.Request) {
	s := make(chan string, 256)
	b.mu.Lock()
	b.subs[s] = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.subs, s)
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	_, _ = io.WriteString(w, ": open\n\n")
	for {
		if err := rc.Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case ev := <-s:
			_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
		}
	}
}

// array stops or starts the array as emhttp does, events and all.
func (b *bridge) array(w http.ResponseWriter, r *http.Request) {
	state, after := array.State(r.PathValue("state")), r.PathValue("state")
	if state != array.Started && state != array.Stopped {
		http.NotFound(w, r)
		return
	}
	if state == array.Stopped {
		b.event("stopping")
	}
	if err := b.host.SetArray(state); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	b.event(after)
}

func (b *bridge) mover(w http.ResponseWriter, r *http.Request) {
	if err := b.host.SetMover(r.PathValue("state") == "on"); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (b *bridge) sync(w http.ResponseWriter, r *http.Request) {
	if err := b.host.SetSync(array.Sync(r.PathValue("kind")), r.URL.Query().Has("paused")); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (b *bridge) event(name string) {
	b.daemon.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/array/events/"+name, nil))
}
