package handler

import (
	"testing"

	"github.com/ragequitninja/unrest/internal/runner"
)

func TestActivity(t *testing.T) {
	srv, f := runsServer(t)
	var page runner.Page
	if code := call(t, srv, "GET", "/activity?kind=backups&job=docs&before=5_r9&limit=10", ``, &page); code != 200 || page.Next != "1_r1" {
		t.Errorf("%d %+v", code, page)
	}
	if want := (runner.Query{Kind: "backups", Job: "docs", Before: "5_r9", Limit: 10}); f.query != want {
		t.Errorf("query %+v", f.query)
	}
	for _, q := range []string{"?limit=0", "?limit=x", "?kind=films"} {
		if code := call(t, srv, "GET", "/activity"+q, ``, nil); code != 400 {
			t.Errorf("%s: %d", q, code)
		}
	}
	var d struct {
		ID              string
		UnreadableFiles []runner.UnreadableFile `json:"unreadable_files"`
	}
	if code := call(t, srv, "GET", "/activity/r1", ``, &d); code != 200 || d.ID != "r1" {
		t.Errorf("details %d %+v", code, d)
	}
	if code := call(t, srv, "GET", "/activity/r9", ``, nil); code != 404 {
		t.Errorf("another: %d", code)
	}
}
