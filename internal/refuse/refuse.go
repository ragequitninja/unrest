// Package refuse makes the errors that refuse a request in the owner's words,
// which the API, a run and an operation's problem show as they are.
package refuse

import (
	"net/http"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/problem"
)

// Invalid is a request that can't be done as it is written.
func Invalid(detail string) error {
	return problem.Errorf(http.StatusBadRequest, problem.InvalidRequest, detail)
}

// Missing is a request for something that isn't there.
func Missing(detail string) error {
	return problem.Errorf(http.StatusNotFound, problem.NotFound, detail)
}

// Conflict is a request the state refuses.
func Conflict(detail string) error {
	return problem.Errorf(http.StatusConflict, problem.Conflict, detail)
}

// Unavailable is a request that needs something that can't be reached now.
func Unavailable(detail string) error {
	return problem.Errorf(http.StatusServiceUnavailable, problem.Unreachable, detail)
}

// Problem is err as a problem. One that isn't a refusal is a 500 with its
// text: what went wrong is for the owner to read.
func Problem(err error) api.Problem {
	if p, ok := problem.From(err); ok {
		return p
	}
	return problem.New(http.StatusInternalServerError, problem.Internal, err.Error())
}

// Words is what err tells the owner.
func Words(err error) string {
	if p := Problem(err); p.Detail != nil {
		return *p.Detail
	}
	return err.Error()
}

// Status is the HTTP status err is answered with.
func Status(err error) int { return Problem(err).Status }
