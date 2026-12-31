// Package handler implements the contract: it hands each operation to the
// package that does it and answers in the contract's types.
package handler

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/operations"
)

// Handler is the contract's StrictServerInterface. Each area of the contract has
// its file here, declaring what its operations call.
type Handler struct {
	Ops *operations.Manager

	Status       Status
	Settings     Settings
	Destinations Destinations
	Backups      Backups
	Copies       Copies
	Apps         Apps
	Folders      Folders
	Runs         Runs
	Activity     Activity
	Restore      Restore
	Array        Array
	// SettingsSize is what a backup of this server's settings reads.
	SettingsSize func() (bytes, files int64, err error)
}

var _ api.StrictServerInterface = (*Handler)(nil)

// into gives v, one of the daemon's types, the contract's type T, or the
// other way round. The two are the same JSON, which contract_test.go holds
// them to.
func into[T any](v any, err error) (T, error) {
	var out T
	if err != nil {
		return out, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return out, fmt.Errorf("handler: %w", err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return out, fmt.Errorf("handler: %w", err)
	}
	return out, nil
}

// value is an optional parameter's, or def without one.
func value[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

// start runs task as an operation, or answers err.
func (h *Handler) start(kind string, task operations.Task, err error) (api.OperationAcceptedJSONResponse, error) {
	if err != nil {
		return api.OperationAcceptedJSONResponse{}, err
	}
	op, err := h.Ops.Start(kind, task)
	return api.OperationAcceptedJSONResponse(op), err
}

func (h *Handler) GetOperation(_ context.Context, req api.GetOperationRequestObject) (api.GetOperationResponseObject, error) {
	op, err := h.Ops.Get(req.Id)
	return api.GetOperation200JSONResponse(op), err
}

func (h *Handler) CancelOperation(ctx context.Context, req api.CancelOperationRequestObject) (api.CancelOperationResponseObject, error) {
	op, err := h.Ops.Cancel(ctx, req.Id)
	return api.CancelOperation200JSONResponse(op), err
}
