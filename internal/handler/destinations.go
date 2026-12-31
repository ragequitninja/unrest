package handler

import (
	"context"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/operations"
)

// Destinations is what the destination operations call; package dest fills
// it in.
type Destinations interface {
	List() []dest.Destination
	Get(id string) (dest.Destination, error)
	Create(ctx context.Context, in dest.NewInput) (dest.Created, error)
	Update(ctx context.Context, id string, in dest.Input) (dest.Destination, error)
	Remove(id string, deleteStored bool) (operations.Task, error)
	Open(in dest.NewInput) (operations.Task, error)
	Test(in dest.TestInput) (operations.Task, error)
	TestSaved(id string) (operations.Task, error)
	SSHKey() (string, error)
	RecoveryKey(id string) (string, error)
	ConfirmKey(ctx context.Context, id, passphrase string) (dest.Destination, error)
	Sheet(id string, secret bool) (dest.Sheet, error)
}

func (h *Handler) ListDestinations(context.Context, api.ListDestinationsRequestObject) (api.ListDestinationsResponseObject, error) {
	return into[api.ListDestinations200JSONResponse](map[string]any{"destinations": h.Destinations.List()}, nil)
}

func (h *Handler) CreateDestination(ctx context.Context, req api.CreateDestinationRequestObject) (api.CreateDestinationResponseObject, error) {
	in, err := into[dest.NewInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	d, err := h.Destinations.Create(ctx, in)
	return into[api.CreateDestination201JSONResponse](d, err)
}

func (h *Handler) TestNewDestination(_ context.Context, req api.TestNewDestinationRequestObject) (api.TestNewDestinationResponseObject, error) {
	in, err := into[dest.TestInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	task, err := h.Destinations.Test(in)
	op, err := h.start("destination.test", task, err)
	return api.TestNewDestination202JSONResponse{OperationAcceptedJSONResponse: op}, err
}

func (h *Handler) TestDestination(_ context.Context, req api.TestDestinationRequestObject) (api.TestDestinationResponseObject, error) {
	task, err := h.Destinations.TestSaved(req.Id)
	op, err := h.start("destination.test", task, err)
	return api.TestDestination202JSONResponse{OperationAcceptedJSONResponse: op}, err
}

func (h *Handler) OpenDestination(_ context.Context, req api.OpenDestinationRequestObject) (api.OpenDestinationResponseObject, error) {
	in, err := into[dest.NewInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	task, err := h.Destinations.Open(in)
	op, err := h.start("destination.open", task, err)
	return api.OpenDestination202JSONResponse{OperationAcceptedJSONResponse: op}, err
}

func (h *Handler) GetSSHKey(context.Context, api.GetSSHKeyRequestObject) (api.GetSSHKeyResponseObject, error) {
	key, err := h.Destinations.SSHKey()
	return api.GetSSHKey200JSONResponse{PublicKey: key}, err
}

func (h *Handler) GetDestination(_ context.Context, req api.GetDestinationRequestObject) (api.GetDestinationResponseObject, error) {
	d, err := h.Destinations.Get(req.Id)
	return into[api.GetDestination200JSONResponse](d, err)
}

func (h *Handler) UpdateDestination(ctx context.Context, req api.UpdateDestinationRequestObject) (api.UpdateDestinationResponseObject, error) {
	in, err := into[dest.Input](req.Body, nil)
	if err != nil {
		return nil, err
	}
	d, err := h.Destinations.Update(ctx, req.Id, in)
	return into[api.UpdateDestination200JSONResponse](d, err)
}

func (h *Handler) RemoveDestination(_ context.Context, req api.RemoveDestinationRequestObject) (api.RemoveDestinationResponseObject, error) {
	task, err := h.Destinations.Remove(req.Id, value(req.Params.Stored, "") == "delete")
	op, err := h.start("destination.remove", task, err)
	return api.RemoveDestination202JSONResponse{OperationAcceptedJSONResponse: op}, err
}

func (h *Handler) ShowRecoveryKey(_ context.Context, req api.ShowRecoveryKeyRequestObject) (api.ShowRecoveryKeyResponseObject, error) {
	key, err := h.Destinations.RecoveryKey(req.Id)
	return api.ShowRecoveryKey200JSONResponse{RecoveryKey: key}, err
}

func (h *Handler) ConfirmRecoveryKey(ctx context.Context, req api.ConfirmRecoveryKeyRequestObject) (api.ConfirmRecoveryKeyResponseObject, error) {
	d, err := h.Destinations.ConfirmKey(ctx, req.Id, value(req.Body.Passphrase, ""))
	return into[api.ConfirmRecoveryKey200JSONResponse](d, err)
}

func (h *Handler) ShowRecoverySheet(_ context.Context, req api.ShowRecoverySheetRequestObject) (api.ShowRecoverySheetResponseObject, error) {
	s, err := h.Destinations.Sheet(req.Id, value(req.Params.Secret, false))
	return into[api.ShowRecoverySheet200JSONResponse](s, err)
}
