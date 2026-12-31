package handler

import (
	"context"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/operations"
)

// Folders is what the folder operations call; package folders fills it in.
type Folders interface {
	Places() folders.Places
	List(path string, purpose folders.Purpose, backupID string) (folders.List, error)
	Make(path string) (folders.Folder, error)
	Measure(paths []string) (operations.Task, error)
}

func (h *Handler) ListPlaces(context.Context, api.ListPlacesRequestObject) (api.ListPlacesResponseObject, error) {
	out, err := into[api.ListPlaces200JSONResponse](h.Folders.Places(), nil)
	if size, files, serr := h.SettingsSize(); err == nil && serr == nil {
		out.Settings = &api.SettingsSize{Size: size, Files: files}
	}
	return out, err
}

func (h *Handler) ListFolders(_ context.Context, req api.ListFoldersRequestObject) (api.ListFoldersResponseObject, error) {
	l, err := h.Folders.List(req.Params.Path, folders.Purpose(req.Params.For), value(req.Params.BackupId, ""))
	return into[api.ListFolders200JSONResponse](l, err)
}

func (h *Handler) MakeFolder(_ context.Context, req api.MakeFolderRequestObject) (api.MakeFolderResponseObject, error) {
	f, err := h.Folders.Make(req.Body.Path)
	return into[api.MakeFolder201JSONResponse](f, err)
}

func (h *Handler) MeasureFolders(_ context.Context, req api.MeasureFoldersRequestObject) (api.MeasureFoldersResponseObject, error) {
	task, err := h.Folders.Measure(req.Body.Paths)
	op, err := h.start("folders.measure", task, err)
	return api.MeasureFolders202JSONResponse{OperationAcceptedJSONResponse: op}, err
}
