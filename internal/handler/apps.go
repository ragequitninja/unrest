package handler

import (
	"context"
	"net/http"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/apps"
)

// Apps is what the app operations call; package apps fills it in.
type Apps interface {
	List() apps.List
	// Icon is an app's icon and its media type.
	Icon(id string) ([]byte, string, error)
}

func (h *Handler) ListApps(context.Context, api.ListAppsRequestObject) (api.ListAppsResponseObject, error) {
	return into[api.ListApps200JSONResponse](h.Apps.List(), nil)
}

// icon is an icon's answer.
type icon struct {
	image []byte
	typ   string
}

func (h *Handler) GetAppIcon(_ context.Context, req api.GetAppIconRequestObject) (api.GetAppIconResponseObject, error) {
	b, typ, err := h.Apps.Icon(req.Id)
	return icon{b, typ}, err
}

// VisitGetAppIconResponse answers the icon. An SVG is only ever an image: a
// script in one doesn't run.
func (i icon) VisitGetAppIconResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", i.typ)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	_, err := w.Write(i.image)
	return err
}
