package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
	"github.com/ragequitninja/unrest/internal/server"
)

const prefix = "/v1"

// serve serves h, filling in the operations. An answer the contract doesn't
// allow fails the test.
func serve(t *testing.T, h *Handler) *httptest.Server {
	t.Helper()
	h.Ops = repotest.Open(t, t.TempDir()).Ops
	next, err := server.New(h)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	router, err := gorillamux.NewRouter(spec)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, params, err := router.FindRoute(r)
		if err != nil || strings.HasSuffix(r.URL.Path, "/download") || strings.HasSuffix(r.URL.Path, "/icon") {
			next.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		err = openapi3filter.ValidateResponse(r.Context(), &openapi3filter.ResponseValidationInput{
			RequestValidationInput: &openapi3filter.RequestValidationInput{Request: r, PathParams: params, Route: route},
			Status:                 rec.Code, Header: rec.Header(), Body: io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		})
		if err != nil {
			t.Errorf("%s %s answered what the contract doesn't have: %v", r.Method, r.URL.Path, err)
		}
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	t.Cleanup(srv.Close)
	return srv
}

type problemDoc struct {
	Type   string
	Status int
	Detail string
}

// call sends body to path, its token checked, and decodes the answer into out.
func call(t *testing.T, srv *httptest.Server, method, path, body string, out any) int {
	t.Helper()
	resp, b := send(t, srv, method, path, body)
	if out != nil {
		if err := json.Unmarshal([]byte(b), out); err != nil {
			t.Errorf("%s %s: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

func TestOperation(t *testing.T) {
	h := &Handler{}
	srv := serve(t, h)
	op, err := h.Ops.Start("destination.test", func(ctx context.Context, _ func(int, string)) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	var got api.Operation
	if code := call(t, srv, "POST", "/operations/"+op.Id+"/cancel", "", &got); code != 200 || got.State != api.CANCELLED {
		t.Errorf("cancel: %d %+v", code, got)
	}
	if code := call(t, srv, "GET", "/operations/"+op.Id, "", &got); code != 200 || got.Kind != "destination.test" {
		t.Errorf("%d %+v", code, got)
	}
	if code := call(t, srv, "POST", "/operations/"+op.Id+"/cancel", "", nil); code != http.StatusConflict {
		t.Errorf("cancel a finished one: %d", code)
	}
	if code := call(t, srv, "GET", "/operations/nope", "", nil); code != http.StatusNotFound {
		t.Errorf("unknown: %d", code)
	}
}
