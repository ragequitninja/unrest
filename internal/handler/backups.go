package handler

import (
	"context"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/jobs"
)

// Backups is what the backup operations call; package jobs fills it in.
type Backups interface {
	ShowBackups() []jobs.BackupView
	ShowBackup(id string) (jobs.BackupView, error)
	CreateBackup(in jobs.BackupInput) (jobs.BackupView, error)
	UpdateBackup(id string, in jobs.BackupInput, changeDestination bool) (jobs.BackupView, error)
	RemoveBackup(id string, deleteStored bool) error
}

func (h *Handler) ListBackups(context.Context, api.ListBackupsRequestObject) (api.ListBackupsResponseObject, error) {
	return into[api.ListBackups200JSONResponse](map[string]any{"backups": h.Backups.ShowBackups()}, nil)
}

func (h *Handler) CreateBackup(_ context.Context, req api.CreateBackupRequestObject) (api.CreateBackupResponseObject, error) {
	in, err := into[jobs.BackupInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	b, err := h.Backups.CreateBackup(in)
	return into[api.CreateBackup201JSONResponse](b, err)
}

func (h *Handler) GetBackup(_ context.Context, req api.GetBackupRequestObject) (api.GetBackupResponseObject, error) {
	b, err := h.Backups.ShowBackup(req.Id)
	return into[api.GetBackup200JSONResponse](b, err)
}

func (h *Handler) UpdateBackup(_ context.Context, req api.UpdateBackupRequestObject) (api.UpdateBackupResponseObject, error) {
	in, err := into[jobs.BackupInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	b, err := h.Backups.UpdateBackup(req.Id, in, value(req.Params.ChangeDestination, false))
	return into[api.UpdateBackup200JSONResponse](b, err)
}

func (h *Handler) RemoveBackup(_ context.Context, req api.RemoveBackupRequestObject) (api.RemoveBackupResponseObject, error) {
	err := h.Backups.RemoveBackup(req.Id, value(req.Params.Stored, "") == "delete")
	return api.RemoveBackup204Response{}, err
}
