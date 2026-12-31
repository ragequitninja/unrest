package handler

import (
	"context"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/settings"
)

// Settings is what the settings operations call; package settings fills it
// in.
type Settings interface {
	Get() settings.Settings
	Put(v settings.Settings) error
	Pause() error
	Resume() error
}

func (h *Handler) GetSettings(context.Context, api.GetSettingsRequestObject) (api.GetSettingsResponseObject, error) {
	return into[api.GetSettings200JSONResponse](h.Settings.Get(), nil)
}

func (h *Handler) PutSettings(_ context.Context, req api.PutSettingsRequestObject) (api.PutSettingsResponseObject, error) {
	in, err := into[settings.Settings](req.Body, nil)
	if err == nil {
		err = h.Settings.Put(in)
	}
	return into[api.PutSettings200JSONResponse](h.Settings.Get(), err)
}

func (h *Handler) PauseBackups(context.Context, api.PauseBackupsRequestObject) (api.PauseBackupsResponseObject, error) {
	err := h.Settings.Pause()
	return into[api.PauseBackups200JSONResponse](h.Status.Status(), err)
}

func (h *Handler) ResumeBackups(context.Context, api.ResumeBackupsRequestObject) (api.ResumeBackupsResponseObject, error) {
	err := h.Settings.Resume()
	return into[api.ResumeBackups200JSONResponse](h.Status.Status(), err)
}
