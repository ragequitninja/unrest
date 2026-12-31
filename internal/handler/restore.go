package handler

import (
	"context"
	"log/slog"
	"mime"
	"net/http"
	"strconv"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/restore"
	"github.com/ragequitninja/unrest/internal/runner"
)

// Restore is what the restore operations call; package restore fills it in.
type Restore interface {
	Sources(ctx context.Context) ([]restore.Source, error)
	Dates(ctx context.Context, destID, backupID, source, host string) ([]restore.Date, error)
	Browse(ctx context.Context, destID, snapshot, path string) (restore.Folder, error)
	Search(query string) (operations.Task, error)
	Download(ctx context.Context, destID, snapshot string, paths []string) (restore.Download, error)
	SettingsParts(ctx context.Context, destID, snapshot string) ([]restore.Part, error)
	BootDevice(ctx context.Context, destID, snapshot string, assignments bool) (restore.Download, error)
	RestoreFiles(ctx context.Context, in restore.FilesInput) (runner.Run, error)
	RestoreApp(ctx context.Context, in restore.AppInput) (runner.Run, error)
	RestoreSettings(ctx context.Context, in restore.SettingsInput) (runner.Run, error)
}

func (h *Handler) ListRestoreSources(ctx context.Context, _ api.ListRestoreSourcesRequestObject) (api.ListRestoreSourcesResponseObject, error) {
	s, err := h.Restore.Sources(ctx)
	return into[api.ListRestoreSources200JSONResponse](map[string]any{"sources": s}, err)
}

func (h *Handler) ListSnapshots(ctx context.Context, req api.ListSnapshotsRequestObject) (api.ListSnapshotsResponseObject, error) {
	d, err := h.Restore.Dates(ctx, req.Params.DestinationId, req.Params.BackupId, req.Params.Source, value(req.Params.Host, ""))
	return into[api.ListSnapshots200JSONResponse](map[string]any{"snapshots": d}, err)
}

func (h *Handler) BrowseSnapshot(ctx context.Context, req api.BrowseSnapshotRequestObject) (api.BrowseSnapshotResponseObject, error) {
	f, err := h.Restore.Browse(ctx, req.Params.DestinationId, req.Params.Snapshot, value(req.Params.Path, ""))
	return into[api.BrowseSnapshot200JSONResponse](f, err)
}

func (h *Handler) SearchBackups(_ context.Context, req api.SearchBackupsRequestObject) (api.SearchBackupsResponseObject, error) {
	task, err := h.Restore.Search(req.Body.Query)
	op, err := h.start("restore.search", task, err)
	return api.SearchBackups202JSONResponse{OperationAcceptedJSONResponse: op}, err
}

// download is a download's answer, streamed as restic gives it.
type download struct{ restore.Download }

func (h *Handler) DownloadFiles(ctx context.Context, req api.DownloadFilesRequestObject) (api.DownloadFilesResponseObject, error) {
	d, err := h.Restore.Download(ctx, req.Params.DestinationId, req.Params.Snapshot, req.Params.Path)
	return download{d}, err
}

func (h *Handler) DownloadSettings(ctx context.Context, req api.DownloadSettingsRequestObject) (api.DownloadSettingsResponseObject, error) {
	d, err := h.Restore.BootDevice(ctx, req.Params.DestinationId, req.Params.Snapshot, req.Params.Assignments)
	return download{d}, err
}

func (d download) VisitDownloadSettingsResponse(w http.ResponseWriter) error { return d.send(w) }

func (d download) VisitDownloadFilesResponse(w http.ResponseWriter) error { return d.send(w) }

// send streams the download. An error before its first
// byte is a problem; one after can only cut it short, which the browser
// shows as a failed download.
func (d download) send(w http.ResponseWriter) error {
	b := &downloadWriter{w: w, d: d}
	err := d.Write(b)
	switch {
	case err == nil:
		b.start()
		return nil
	case !b.started:
		return err
	}
	slog.Warn("downloading from a backup", "err", err)
	panic(http.ErrAbortHandler)
}

type downloadWriter struct {
	w       http.ResponseWriter
	d       download
	started bool
}

func (b *downloadWriter) Write(p []byte) (int, error) {
	b.start()
	return b.w.Write(p)
}

func (b *downloadWriter) start() {
	if b.started {
		return
	}
	b.started = true
	hd := b.w.Header()
	hd.Set("Content-Type", "application/zip")
	if !b.d.Zip {
		hd.Set("Content-Type", "application/octet-stream")
		hd.Set("Content-Length", strconv.FormatInt(b.d.Size, 10))
	}
	hd.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": b.d.Name}))
	hd.Set("X-Content-Type-Options", "nosniff")
	b.w.WriteHeader(http.StatusOK)
}

func (h *Handler) RestoreFiles(ctx context.Context, req api.RestoreFilesRequestObject) (api.RestoreFilesResponseObject, error) {
	in, err := into[restore.FilesInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	run, err := h.Restore.RestoreFiles(ctx, in)
	return into[api.RestoreFiles200JSONResponse](run, err)
}

func (h *Handler) RestoreApp(ctx context.Context, req api.RestoreAppRequestObject) (api.RestoreAppResponseObject, error) {
	in, err := into[restore.AppInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	run, err := h.Restore.RestoreApp(ctx, in)
	return into[api.RestoreApp200JSONResponse](run, err)
}

func (h *Handler) RestoreSettings(ctx context.Context, req api.RestoreSettingsRequestObject) (api.RestoreSettingsResponseObject, error) {
	in, err := into[restore.SettingsInput](req.Body, nil)
	if err != nil {
		return nil, err
	}
	run, err := h.Restore.RestoreSettings(ctx, in)
	return into[api.RestoreSettings200JSONResponse](run, err)
}

func (h *Handler) ListSettingsParts(ctx context.Context, req api.ListSettingsPartsRequestObject) (api.ListSettingsPartsResponseObject, error) {
	ps, err := h.Restore.SettingsParts(ctx, req.Params.DestinationId, req.Params.Snapshot)
	return into[api.ListSettingsParts200JSONResponse](map[string]any{"parts": ps}, err)
}
