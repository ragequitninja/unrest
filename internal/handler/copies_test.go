package handler

import "testing"

func TestCopies(t *testing.T) {
	srv, _, _ := jobsServer(t)
	var c struct {
		ID      string
		Name    string
		All     bool
		State   string
		Carries []string
	}
	if code := call(t, srv, "POST", "/copies", `{"from_id": "usb", "to_id": "b2"}`, &c); code != 201 ||
		c.ID == "" || !c.All || c.State != "nothing_to_copy" || c.Carries == nil {
		t.Errorf("create: %d %+v", code, c)
	}
	id := c.ID
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "/copies", `{"from_id": "usb", "to_id": "usb"}`, 400},
		{"POST", "/copies", `{"from_id": "b2", "to_id": "usb", "when": {"mode": "never"}}`, 400},
		{"PATCH", "/copies/nope", `{}`, 404},
	} {
		var p problemDoc
		if code := call(t, srv, tc.method, tc.path, tc.body, &p); code != tc.code || p.Detail == "" {
			t.Errorf("%s %s: %d %+v", tc.method, tc.path, code, p)
		}
	}
	if code := call(t, srv, "PATCH", "/copies/"+id, `{"name": "Offsite"}`, &c); code != 200 || c.Name != "Offsite" {
		t.Errorf("rename: %d %+v", code, c)
	}
	var list struct{ Copies []struct{ ID string } }
	if code := call(t, srv, "GET", "/copies", ``, &list); code != 200 || len(list.Copies) != 1 {
		t.Errorf("list: %d %+v", code, list)
	}
	if code := call(t, srv, "DELETE", "/copies/"+id, ``, nil); code != 204 {
		t.Errorf("remove: %d", code)
	}
	if code := call(t, srv, "GET", "/copies/"+id, ``, nil); code != 404 {
		t.Errorf("removed: %d", code)
	}
}
