package health

import (
	"context"

	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
)

func (h *Health) load() error {
	ctx := context.Background()
	since, err := h.o.Repo.Q().ListAttention(ctx)
	if err != nil {
		return err
	}
	for _, row := range since {
		if h.kept.Since[row.ID], err = repository.ParseTime(row.Since); err != nil {
			return err
		}
	}
	open, err := h.o.Repo.Q().ListNotifications(ctx)
	for _, row := range open {
		h.kept.Open[row.Key] = row.Said
	}
	return err
}

// write replaces what is kept with h.kept; h.mu is held.
func (h *Health) write() error {
	ctx := context.Background()
	return h.o.Repo.InTx(ctx, func(tx *repository.Repository) error {
		q := tx.Q()
		if err := q.DeleteAttention(ctx); err != nil {
			return err
		}
		for id, at := range h.kept.Since {
			if err := q.AddAttention(ctx, db.AddAttentionParams{ID: id, Since: repository.Time(at)}); err != nil {
				return err
			}
		}
		if err := q.DeleteNotifications(ctx); err != nil {
			return err
		}
		for k, said := range h.kept.Open {
			if err := q.AddNotification(ctx, db.AddNotificationParams{Key: k, Said: said}); err != nil {
				return err
			}
		}
		return nil
	})
}
