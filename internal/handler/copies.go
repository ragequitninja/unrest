package handler

import (
	"context"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/jobs"
)

// Copies is what the copy operations call; package jobs fills it in.
type Copies interface {
	ShowCopies() []jobs.CopyView
	ShowCopy(id string) (jobs.CopyView, error)
	CreateCopy(in jobs.CopyInput) (jobs.CopyView, error)
	UpdateCopy(id string, in jobs.CopyInput) (jobs.CopyView, error)
	RemoveCopy(id string) error
}

func (h *Handler) ListCopies(context.Context, api.ListCopiesRequestObject) (api.ListCopiesResponseObject, error) {
	return into[api.ListCopies200JSONResponse](map[string]any{"copies": h.Copies.ShowCopies()}, nil)
}

func (h *Handler) CreateCopy(_ context.Context, req api.CreateCopyRequestObject) (api.CreateCopyResponseObject, error) {
	in, err := into[jobs.CopyInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	c, err := h.Copies.CreateCopy(in)
	return into[api.CreateCopy201JSONResponse](c, err)
}

func (h *Handler) GetCopy(_ context.Context, req api.GetCopyRequestObject) (api.GetCopyResponseObject, error) {
	c, err := h.Copies.ShowCopy(req.Id)
	return into[api.GetCopy200JSONResponse](c, err)
}

func (h *Handler) UpdateCopy(_ context.Context, req api.UpdateCopyRequestObject) (api.UpdateCopyResponseObject, error) {
	in, err := into[jobs.CopyInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	c, err := h.Copies.UpdateCopy(req.Id, in)
	return into[api.UpdateCopy200JSONResponse](c, err)
}

func (h *Handler) RemoveCopy(_ context.Context, req api.RemoveCopyRequestObject) (api.RemoveCopyResponseObject, error) {
	return api.RemoveCopy204Response{}, h.Copies.RemoveCopy(req.Id)
}
