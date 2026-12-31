package handler

import (
	"context"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/runner"
)

// Runs is what the run operations call, and those of the other areas that
// queue a run; package runner fills it in.
type Runs interface {
	ListRuns() []runner.Run
	StopRun(id string) error
	RunBackups(ids []string, copies bool) ([]runner.Run, error)
	RunCopy(id string) (runner.Run, error)
	Tidy() ([]runner.Run, error)
	Check(destID string) (runner.Run, error)
	Repair(destID, fromID string, dropEmpty bool) (runner.Run, error)
}

func (h *Handler) ListRuns(context.Context, api.ListRunsRequestObject) (api.ListRunsResponseObject, error) {
	return into[api.ListRuns200JSONResponse](map[string]any{"runs": h.Runs.ListRuns()}, nil)
}

func (h *Handler) StopRun(_ context.Context, req api.StopRunRequestObject) (api.StopRunResponseObject, error) {
	return api.StopRun204Response{}, h.Runs.StopRun(req.Id)
}

func (h *Handler) RunBackups(_ context.Context, req api.RunBackupsRequestObject) (api.RunBackupsResponseObject, error) {
	runs, err := h.Runs.RunBackups(req.Body.BackupIds, value(req.Body.Copies, true))
	return into[api.RunBackups200JSONResponse](map[string]any{"runs": runs}, err)
}

func (h *Handler) RunCopy(_ context.Context, req api.RunCopyRequestObject) (api.RunCopyResponseObject, error) {
	run, err := h.Runs.RunCopy(req.Id)
	return into[api.RunCopy200JSONResponse](run, err)
}

func (h *Handler) TidyDestinations(context.Context, api.TidyDestinationsRequestObject) (api.TidyDestinationsResponseObject, error) {
	runs, err := h.Runs.Tidy()
	return into[api.TidyDestinations200JSONResponse](map[string]any{"runs": runs}, err)
}

func (h *Handler) CheckDestination(_ context.Context, req api.CheckDestinationRequestObject) (api.CheckDestinationResponseObject, error) {
	run, err := h.Runs.Check(req.Id)
	return into[api.CheckDestination200JSONResponse](run, err)
}

func (h *Handler) RepairDestination(_ context.Context, req api.RepairDestinationRequestObject) (api.RepairDestinationResponseObject, error) {
	run, err := h.Runs.Repair(req.Id, value(req.Body.FromId, ""), value(req.Body.DropEmpty, false))
	return into[api.RepairDestination200JSONResponse](run, err)
}

// Activity is what the activity operations call; package runner fills it
// in.
type Activity interface {
	Activity(q runner.Query) (runner.Page, error)
	Details(id string) (runner.Details, error)
}

func (h *Handler) ListActivity(_ context.Context, req api.ListActivityRequestObject) (api.ListActivityResponseObject, error) {
	p := req.Params
	page, err := h.Activity.Activity(runner.Query{
		Kind: string(value(p.Kind, "")), Job: value(p.Job, ""), Before: value(p.Before, ""), Limit: value(p.Limit, 0),
	})
	return into[api.ListActivity200JSONResponse](page, err)
}

func (h *Handler) GetRun(_ context.Context, req api.GetRunRequestObject) (api.GetRunResponseObject, error) {
	d, err := h.Activity.Details(req.Id)
	return into[api.GetRun200JSONResponse](d, err)
}
