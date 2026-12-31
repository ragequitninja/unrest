// Package problem builds and writes RFC 9457 problem documents. A problem's
// type is a stable URI clients switch on: "problem:" and a slug.
package problem

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ragequitninja/unrest/internal/api"
)

// ContentType is the media type of a problem document.
const ContentType = "application/problem+json"

// TypePrefix starts every problem type URI.
const TypePrefix = "problem:"

const (
	InvalidRequest   = "invalid-request"
	TokenNeeded      = "token-needed"
	NotFound         = "not-found"
	Conflict         = "conflict"
	MethodNotAllowed = "method-not-allowed"
	TooLarge         = "too-large"
	Internal         = "internal"
	// Unavailable is the daemon itself, Unreachable something it needs.
	Unavailable = "unavailable"
	Unreachable = "unreachable"
	// NeedsConsent has Asks, what the owner has to accept first.
	NeedsConsent = "needs-consent"
)

// New returns a problem with the given status, type slug and detail. The
// title is the status text; detail may be empty.
func New(status int, slug, detail string) api.Problem {
	p := api.Problem{
		Type:   TypePrefix + slug,
		Title:  http.StatusText(status),
		Status: status,
	}
	if detail != "" {
		p.Detail = &detail
	}
	return p
}

// Error is a problem carried as a Go error.
type Error struct {
	Problem api.Problem
}

// NewError is New as a Go error.
func NewError(status int, slug, detail string) *Error {
	return &Error{Problem: New(status, slug, detail)}
}

func (e *Error) Error() string {
	if e.Problem.Detail != nil {
		return e.Problem.Title + ": " + *e.Problem.Detail
	}
	return e.Problem.Title
}

// From returns the problem err carries, if any.
func From(err error) (api.Problem, bool) {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Problem, true
	}
	return api.Problem{}, false
}

// Write sends p as the response.
func Write(w http.ResponseWriter, p api.Problem) {
	body, err := json.Marshal(p)
	if err != nil {
		// A Problem holds only strings, an int and a list of strings; Marshal
		// cannot fail.
		panic(err)
	}
	w.Header().Set("Content-Type", ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(p.Status)
	_, _ = w.Write(append(body, '\n'))
}
