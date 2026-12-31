// Package repository reads and writes the database in the data folder: the
// goose migrations, the sqlc queries and their generated code in db/, and this
// layer that runs transactions and keeps the column formats. Each package maps
// the rows it keeps to its own types.
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ragequitninja/unrest/internal/repository/db"
	"github.com/ragequitninja/unrest/internal/repository/migrations"
	"github.com/ragequitninja/unrest/internal/store"
)

// timeLayout is fixed-width so stored times compare as text.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

// Keys of the documents kept whole.
const (
	Queue     = "queue"
	Upkeep    = "upkeep"
	AppsNever = "apps_never"
	Restores  = "restores"
	Halves    = "halves"
)

// Repository reads and writes the database.
type Repository struct {
	db *sql.DB
	tx *sql.Tx // set inside InTx
	q  *db.Queries
}

// Open opens the database at path, or one in memory at store.Memory.
func Open(ctx context.Context, path string) (*Repository, error) {
	d, err := store.Open(ctx, path, migrations.FS)
	if err != nil {
		return nil, err
	}
	return &Repository{db: d, q: db.New(d)}, nil
}

// Close closes the database.
func (r *Repository) Close() error { return r.db.Close() }

// InTx runs fn in a transaction, committing if fn returns nil. Inside fn,
// use only tx: the database has a single connection. Called on a
// repository already in a transaction, it runs fn in that one.
func (r *Repository) InTx(ctx context.Context, fn func(tx *Repository) error) error {
	if r.tx != nil {
		return fn(r)
	}
	sqlTx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("repository: begin: %w", err)
	}
	tx := &Repository{db: r.db, tx: sqlTx, q: r.q.WithTx(sqlTx)}
	if err := fn(tx); err != nil {
		_ = sqlTx.Rollback()
		return err
	}
	if err := sqlTx.Commit(); err != nil {
		return fmt.Errorf("repository: commit: %w", err)
	}
	return nil
}

// Q is the queries, in the transaction when inside InTx.
func (r *Repository) Q() *db.Queries { return r.q }

// Document decodes key into v, reporting whether it is set; v is left
// as it is when not.
func (r *Repository) Document(ctx context.Context, key string, v any) (bool, error) {
	s, err := r.q.GetDocument(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(s), v)
	}
	if err != nil {
		return false, fmt.Errorf("repository: %s: %w", key, err)
	}
	return true, nil
}

// SetDocument sets key to v as JSON.
func (r *Repository) SetDocument(ctx context.Context, key string, v any) error {
	if err := r.q.SetDocument(ctx, db.SetDocumentParams{Key: key, Value: JSON(v)}); err != nil {
		return fmt.Errorf("repository: %s: %w", key, err)
	}
	return nil
}

// DeleteDocument unsets key.
func (r *Repository) DeleteDocument(ctx context.Context, key string) error {
	if err := r.q.DeleteDocument(ctx, key); err != nil {
		return fmt.Errorf("repository: %s: %w", key, err)
	}
	return nil
}

// JSON is v as a JSON column; the daemon's own types always encode.
func JSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Time is t as a time column.
func Time(t time.Time) string { return t.UTC().Format(timeLayout) }

// OptTime is t as a column that may be NULL.
func OptTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := Time(*t)
	return &s
}

// ParseTime reads a time column.
func ParseTime(s string) (time.Time, error) {
	t, err := time.Parse(timeLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("repository: %w", err)
	}
	return t, nil
}

// ParseOptTime reads a time column that may be NULL.
func ParseOptTime(s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	t, err := ParseTime(*s)
	return &t, err
}
