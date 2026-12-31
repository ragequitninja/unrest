package handler

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

var _ Destinations = (*dest.Store)(nil)

// fakeDests knows one destination, usb.
type fakeDests struct {
	removed    string
	deleted    bool
	passphrase string
	secret     bool
	created    dest.NewInput
}

var fakeUSB = dest.Destination{ID: "usb", Name: "USB disk", Kind: dest.Disk, State: dest.Ready, PackSize: 32, Compression: "auto"}

func (f *fakeDests) find(id string) error {
	if id != "usb" {
		return refuse.Missing("No destination " + id + ".")
	}
	return nil
}

func (f *fakeDests) List() []dest.Destination { return []dest.Destination{fakeUSB} }
func (f *fakeDests) Get(id string) (dest.Destination, error) {
	return fakeUSB, f.find(id)
}
func (f *fakeDests) Create(_ context.Context, in dest.NewInput) (dest.Created, error) {
	f.created = in
	return dest.Created{Destination: fakeUSB, RecoveryKey: "K7QF 9MZD"}, nil
}
func (f *fakeDests) Update(_ context.Context, id string, _ dest.Input) (dest.Destination, error) {
	return fakeUSB, f.find(id)
}
func (f *fakeDests) Remove(id string, deleteStored bool) (operations.Task, error) {
	return func(context.Context, func(int, string)) (any, error) {
		f.removed, f.deleted = id, deleteStored
		return nil, nil
	}, f.find(id)
}
func (f *fakeDests) Test(dest.TestInput) (operations.Task, error) {
	return func(context.Context, func(int, string)) (any, error) {
		return map[string]any{"existing": true, "count": 3}, nil
	}, nil
}
func (f *fakeDests) Open(in dest.NewInput) (operations.Task, error) {
	return func(context.Context, func(int, string)) (any, error) {
		return map[string]any{"count": 2, "backups": []any{}}, nil
	}, nil
}
func (f *fakeDests) TestSaved(id string) (operations.Task, error) {
	return func(context.Context, func(int, string)) (any, error) {
		return nil, refuse.Unavailable("Not mounted.")
	}, f.find(id)
}
func (f *fakeDests) SSHKey() (string, error) { return "ssh-ed25519 AAAA unrest", nil }
func (f *fakeDests) RecoveryKey(id string) (string, error) {
	return "K7QF 9MZD", f.find(id)
}
func (f *fakeDests) ConfirmKey(_ context.Context, id, passphrase string) (dest.Destination, error) {
	f.passphrase = passphrase
	return fakeUSB, f.find(id)
}
func (f *fakeDests) Sheet(id string, secret bool) (dest.Sheet, error) {
	f.secret = secret
	return dest.Sheet{Destination: fakeUSB, Backups: []dest.SheetBackup{}}, f.find(id)
}

func destServer(t *testing.T) (*httptest.Server, *Handler, *fakeDests) {
	t.Helper()
	f := &fakeDests{}
	h := &Handler{Destinations: f}
	srv := serve(t, h)
	return srv, h, f
}

func TestDestinations(t *testing.T) {
	srv, h, f := destServer(t)
	var list struct{ Destinations []dest.Destination }
	if code := call(t, srv, "GET", "/destinations", "", &list); code != 200 || len(list.Destinations) != 1 {
		t.Errorf("%d %+v", code, list)
	}
	var created dest.Created
	body := `{"name": "USB disk", "kind": "disk", "disk": {"place": "/mnt/disks/wd", "folder": "backups"}, "recovery_key": "abc"}`
	if code := call(t, srv, "POST", "/destinations", body, &created); code != 201 || created.RecoveryKey == "" || f.created.Disk.Place != "/mnt/disks/wd" || f.created.RecoveryKey != "abc" {
		t.Errorf("%d %+v %+v", code, created, f.created)
	}
	if code := call(t, srv, "POST", "/destinations", `{"name": "x"}`, nil); code != 400 {
		t.Errorf("no kind: %d", code)
	}
	var p problemDoc
	if code := call(t, srv, "GET", "/destinations/nope", "", &p); code != 404 || p.Detail != "No destination nope." {
		t.Errorf("%d %+v", code, p)
	}
	var key struct {
		PublicKey string `json:"public_key"`
	}
	if code := call(t, srv, "GET", "/destinations/ssh-key", "", &key); code != 200 || key.PublicKey == "" {
		t.Errorf("%d %+v", code, key)
	}
	var rk struct {
		RecoveryKey string `json:"recovery_key"`
	}
	if code := call(t, srv, "POST", "/destinations/usb/recovery-key", "", &rk); code != 200 || rk.RecoveryKey != "K7QF 9MZD" {
		t.Errorf("%d %+v", code, rk)
	}
	if code := call(t, srv, "POST", "/destinations/usb/recovery-key/confirm", "{}", nil); code != 200 {
		t.Errorf("confirm: %d", code)
	}
	if code := call(t, srv, "POST", "/destinations/usb/recovery-key/confirm", `{"passphrase": "my own passphrase here"}`, nil); code != 200 || f.passphrase != "my own passphrase here" {
		t.Errorf("confirm: %d %q", code, f.passphrase)
	}
	if code := call(t, srv, "POST", "/destinations/usb/recovery-sheet?secret=true", "", nil); code != 200 || !f.secret {
		t.Errorf("sheet: %d", code)
	}
	var op api.Operation
	if code := call(t, srv, "POST", "/destinations/test", `{"destination": {"name": "x", "kind": "disk"}}`, &op); code != 202 || op.Kind != "destination.test" {
		t.Errorf("%d %+v", code, op)
	}
	if got := repotest.Finished(t, h.Ops, op.Id); got.State != api.SUCCEEDED || (*got.Result)["count"] != 3.0 {
		t.Errorf("%+v", got)
	}
	if code := call(t, srv, "POST", "/destinations/open", body, &op); code != 202 || op.Kind != "destination.open" {
		t.Errorf("open: %d %+v", code, op)
	}
	if code := call(t, srv, "POST", "/destinations/usb/test", "", &op); code != 202 {
		t.Errorf("%d", code)
	}
	if got := repotest.Finished(t, h.Ops, op.Id); got.State != api.FAILED || *got.Problem.Detail != "Not mounted." {
		t.Errorf("%+v", got)
	}

	if code := call(t, srv, "DELETE", "/destinations/usb?stored=some", "", nil); code != 400 {
		t.Errorf("stored=some: %d", code)
	}
	if code := call(t, srv, "DELETE", "/destinations/usb?stored=delete", "", &op); code != 202 || op.Kind != "destination.remove" {
		t.Errorf("%d %+v", code, op)
	}
	repotest.Finished(t, h.Ops, op.Id)
	if f.removed != "usb" || !f.deleted {
		t.Errorf("%+v", f)
	}
}
