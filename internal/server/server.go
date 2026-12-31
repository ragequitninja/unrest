// Package server puts the contract in front of its handler: a request no
// operation matches, or one the operation doesn't allow, never reaches it.
package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/problem"
	"github.com/ragequitninja/unrest/internal/refuse"
)

const (
	// TokenHeader is set on a request whose CSRF token the webGui has
	// checked. Without it an operation that answers with a secret is refused.
	TokenHeader = "X-Token-Checked"

	secret = "x-secret"

	maxBody = 1 << 20
)

// New serves h.
func New(h api.StrictServerInterface) (http.Handler, error) {
	spec, err := api.GetSpec()
	if err != nil {
		return nil, fmt.Errorf("the contract: %w", err)
	}
	router, err := gorillamux.NewRouter(spec)
	if err != nil {
		return nil, fmt.Errorf("the contract: %w", err)
	}
	fail := func(w http.ResponseWriter, _ *http.Request, err error) { problem.Write(w, refuse.Problem(err)) }
	next := api.HandlerWithOptions(api.NewStrictHandlerWithOptions(h, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) { invalid(w, err) },
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			if _, refused := problem.From(err); !refused && r.Context().Err() == nil {
				slog.Error("a request failed", "method", r.Method, "path", r.URL.Path, "err", err)
			}
			fail(w, r, err)
		},
	}), api.StdHTTPServerOptions{ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) { invalid(w, err) }})
	return recovered(validated(router, next)), nil
}

func validated(router routers.Router, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, params, err := router.FindRoute(r)
		switch {
		case errors.Is(err, routers.ErrMethodNotAllowed):
			problem.Write(w, problem.New(http.StatusMethodNotAllowed, problem.MethodNotAllowed, r.Method+" isn't allowed on "+r.URL.Path+"."))
			return
		case err != nil:
			problem.Write(w, problem.New(http.StatusNotFound, problem.NotFound, "There is no "+r.Method+" "+r.URL.Path+"."))
			return
		}
		if route.Operation.Extensions[secret] == true && r.Header.Get(TokenHeader) != "1" {
			problem.Write(w, problem.New(http.StatusForbidden, problem.TokenNeeded, "This answer holds a secret, so it is only given to a request with a checked token."))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		err = openapi3filter.ValidateRequest(r.Context(), &openapi3filter.RequestValidationInput{
			Request: r, PathParams: params, Route: route, Options: &openapi3filter.Options{MultiError: true},
		})
		var big *http.MaxBytesError
		switch {
		case errors.As(err, &big):
			problem.Write(w, problem.New(http.StatusRequestEntityTooLarge, problem.TooLarge, "The request is too large."))
			return
		case err != nil:
			invalid(w, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// invalid answers with the first line of each error; the rest is the schema.
func invalid(w http.ResponseWriter, err error) {
	errs := []error{err}
	var me openapi3.MultiError
	if errors.As(err, &me) {
		errs = me
	}
	var lines []string
	for _, e := range errs {
		line, _, _ := strings.Cut(e.Error(), "\n")
		lines = append(lines, line)
	}
	problem.Write(w, problem.New(http.StatusBadRequest, problem.InvalidRequest, strings.Join(lines, "; ")))
}

func recovered(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v)
			}
			slog.Error("a request panicked", "method", r.Method, "path", r.URL.Path, "err", v, "stack", string(debug.Stack()))
			problem.Write(w, problem.New(http.StatusInternalServerError, problem.Internal, "Something went wrong. The system log says what."))
		}()
		next.ServeHTTP(w, r)
	})
}

// Listen listens on a unix socket at path that only root can reach. One left
// by a daemon that died is replaced.
func Listen(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if conn, err := net.Dial("unix", path); err == nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%s is in use: the daemon is already running", path)
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode().Type() == os.ModeSocket {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}
