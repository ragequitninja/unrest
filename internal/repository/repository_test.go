package repository

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/repository/db"
	"github.com/ragequitninja/unrest/internal/store"
)

func openTest(t *testing.T, path string) *Repository {
	t.Helper()
	r, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestDocuments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	ctx := context.Background()
	if err := openTest(t, path).SetDocument(ctx, Restores, map[string]string{"by": "Sam"}); err != nil {
		t.Fatal(err)
	}
	again := openTest(t, path)
	var got map[string]string
	if ok, err := again.Document(ctx, Restores, &got); !ok || err != nil || got["by"] != "Sam" {
		t.Errorf("after a restart: %v %v %v", ok, err, got)
	}
	if err := again.DeleteDocument(ctx, Restores); err != nil {
		t.Fatal(err)
	}
	got = map[string]string{"kept": "yes"}
	if ok, err := again.Document(ctx, Restores, &got); ok || err != nil || got["kept"] != "yes" {
		t.Errorf("unset: %v %v %v", ok, err, got)
	}
}

func TestInTx(t *testing.T) {
	r := openTest(t, store.Memory)
	ctx := context.Background()
	failed := errors.New("failed")
	err := r.InTx(ctx, func(tx *Repository) error {
		if err := tx.Q().SetFolderSize(ctx, db.SetFolderSizeParams{Path: "/mnt/user/Photos", Bytes: 1, Measured: Time(time.Now())}); err != nil {
			return err
		}
		return tx.InTx(ctx, func(*Repository) error { return failed })
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if sizes, err := r.Q().ListFolderSizes(ctx); err != nil || len(sizes) != 0 {
		t.Errorf("rolled back: %v %v", sizes, err)
	}
}

func TestTime(t *testing.T) {
	early := time.Date(2026, 11, 23, 3, 0, 0, 0, time.FixedZone("CET", 3600))
	later := early.Add(time.Nanosecond * 500)
	if a, b := Time(early), Time(later); a >= b || len(a) != len(b) || a != "2026-11-23T02:00:00.000000000Z" {
		t.Errorf("%s, %s", a, b)
	}
	if got, err := ParseTime(Time(later)); err != nil || !got.Equal(later) {
		t.Errorf("%v %v", got, err)
	}
	if got, err := ParseOptTime(OptTime(nil)); got != nil || err != nil {
		t.Errorf("%v %v", got, err)
	}
}
