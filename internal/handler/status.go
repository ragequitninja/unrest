package handler

import (
	"context"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/health"
)

// Status is what the status operation calls; package health fills it in.
type Status interface {
	Status() health.Status
}

func (h *Handler) GetStatus(context.Context, api.GetStatusRequestObject) (api.GetStatusResponseObject, error) {
	return into[api.GetStatus200JSONResponse](h.Status.Status(), nil)
}

// Array is told of the array's events, and keeps the history on it; package
// engine fills it in.
type Array interface {
	// Event returns once the daemon has done what the event asks.
	Event(ctx context.Context, name string) error
	DataFolder() health.DataFolder
	MoveData(ctx context.Context, path string) (health.DataFolder, error)
}

func (h *Handler) ReportArrayEvent(ctx context.Context, req api.ReportArrayEventRequestObject) (api.ReportArrayEventResponseObject, error) {
	return api.ReportArrayEvent204Response{}, h.Array.Event(ctx, req.Event)
}

func (h *Handler) GetDataFolder(context.Context, api.GetDataFolderRequestObject) (api.GetDataFolderResponseObject, error) {
	return into[api.GetDataFolder200JSONResponse](h.Array.DataFolder(), nil)
}

func (h *Handler) PutDataFolder(ctx context.Context, req api.PutDataFolderRequestObject) (api.PutDataFolderResponseObject, error) {
	d, err := h.Array.MoveData(ctx, req.Body.Path)
	return into[api.PutDataFolder200JSONResponse](d, err)
}
