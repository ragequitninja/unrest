package problem

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWrite(t *testing.T) {
	rec := httptest.NewRecorder()
	Write(rec, New(http.StatusConflict, "disk-busy", "sda is mounted"))

	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != ContentType {
		t.Errorf("Content-Type = %q", ct)
	}
	want := `{"detail":"sda is mounted","status":409,"title":"Conflict","type":"problem:disk-busy"}` + "\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestNewWithoutDetail(t *testing.T) {
	p := New(http.StatusNotFound, NotFound, "")
	if p.Detail != nil {
		t.Errorf("Detail = %q, want nil", *p.Detail)
	}
}

func TestFrom(t *testing.T) {
	err := fmt.Errorf("format disk: %w", NewError(http.StatusConflict, "disk-busy", "sda is mounted"))
	p, ok := From(err)
	if !ok || p.Status != http.StatusConflict || p.Type != TypePrefix+"disk-busy" {
		t.Errorf("From = %+v, %v", p, ok)
	}
	if got, want := err.Error(), "format disk: Conflict: sda is mounted"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if _, ok := From(errors.New("plain")); ok {
		t.Error("From(plain error) reported a problem")
	}
}
