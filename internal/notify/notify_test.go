package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// webGui keeps unread notifications as the script does: one file for each
// event and second, the first to take a name keeping it.
type webGui struct {
	t        *testing.T
	unread   []map[string]string
	archived map[string]bool
	fail     error
}

func (w *webGui) Run(_ context.Context, name string, args ...string) (string, error) {
	if name != Script {
		w.t.Errorf("ran %s", name)
	}
	if w.fail != nil {
		return "", w.fail
	}
	switch args[0] {
	case "get":
		b, _ := json.Marshal(w.unread)
		return string(b), nil
	case "archive":
		w.unread = slices.DeleteFunc(w.unread, func(u map[string]string) bool { return u["file"] == args[1] })
		return "", nil
	}
	o := map[string]string{}
	for i := 0; i < len(args); i += 2 {
		o[args[i]] = args[i+1]
	}
	file := fmt.Sprintf("%s-%d.notify", o["-e"], time.Now().Unix())
	if w.archived[file] {
		return "", nil
	}
	w.archived[file] = true
	w.unread = append(w.unread, map[string]string{
		"file": file, "event": o["-e"], "subject": o["-s"], "description": o["-d"], "importance": o["-i"], "link": o["-l"],
	})
	return "", nil
}

func (w *webGui) subjects() string {
	var out []string
	for _, u := range w.unread {
		out = append(out, u["importance"]+" "+u["subject"])
	}
	return strings.Join(out, ", ")
}

func TestOnePerProblem(t *testing.T) {
	w := &webGui{t: t, archived: map[string]bool{}, unread: []map[string]string{{"file": "x", "event": "Unraid Parity-Check", "link": "/Main"}}}
	n := &Notifier{Run: w, Script: Script}
	ctx := t.Context()
	raise := func(key, severity, title string) {
		t.Helper()
		if err := n.Raise(ctx, key, severity, title, "Why."); err != nil {
			t.Fatal(err)
		}
	}
	resolve := func(key string) {
		t.Helper()
		if err := n.Resolve(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	raise("missed:a", "warning", "A")
	raise("missed:ab", "critical", "AB")
	if got := w.subjects(); got != " , warning A, alert AB" {
		t.Errorf("two problems: %q", got)
	}
	if l := w.unread[1]["link"]; l != "/Unrest?missed%3Aa" {
		t.Errorf("the link is %s", l)
	}
	raise("missed:a", "critical", "A, worse")
	if got := w.subjects(); got != " , alert AB, alert A, worse" {
		t.Errorf("raised again: %q", got)
	}
	// Another daemon knows them by what the webGui keeps.
	n = &Notifier{Run: w, Script: Script}
	resolve("missed:ab")
	resolve("missed:ab")
	resolve("never")
	if got := w.subjects(); got != " , alert A, worse" {
		t.Errorf("one over: %q", got)
	}
	w.fail = context.DeadlineExceeded
	if n.Raise(ctx, "k", "warning", "K", "") == nil || n.Resolve(ctx, "k") == nil {
		t.Error("the script failing is no error")
	}
}

func TestPlain(t *testing.T) {
	for in, want := range map[string]string{
		"photos/$(reboot) `id` 'x' \"y\" \\n":     "photos/$(reboot) `id` 'x' \"y\" \\n",
		"a\nlink=http://example.net\r\x00\u2028b": "a link=http://example.net   b",
		"<img src=x onerror=alert(1)>":            "‹img src=x onerror=alert(1)›",
		"[win](http://example.net)":               "[win] (http://example.net)",
		"caf\xe9.txt":                             "caf\uFFFD.txt",
		"\u202egpj.exe":                           " gpj.exe",
		"Ünïcode, naïve":                          "Ünïcode, naïve",
	} {
		if got := plain(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
