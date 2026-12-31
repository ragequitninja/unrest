package operations

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/refuse"
)

func TestOutcomes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var told []api.OperationState
		m := New(func(typ, _ string, p any) {
			if op, ok := p.(api.Operation); ok && typ == "operation.updated" {
				if op.Result != nil {
					t.Error("an event carries the result")
				}
				told = append(told, op.State)
			}
		})
		start := func(f Task) api.Operation {
			t.Helper()
			op, err := m.Start("test", f)
			if err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			op, err = m.Get(op.Id)
			if err != nil {
				t.Fatal(err)
			}
			return op
		}
		op := start(func(_ context.Context, progress func(int, string)) (any, error) {
			progress(400, "Signing in")
			return map[string]int{"n": 3}, nil
		})
		if op.State != api.SUCCEEDED || (*op.Result)["n"] != 3.0 || *op.Message != "Signing in" || op.ProgressPermille != 1000 {
			t.Errorf("done: %+v", op)
		}
		if op := start(func(context.Context, func(int, string)) (any, error) { return nil, refuse.Conflict("No.") }); op.State != api.FAILED || *op.Problem.Detail != "No." {
			t.Errorf("refused: %+v", op)
		}
		if op := start(func(context.Context, func(int, string)) (any, error) { panic("oops") }); op.State != api.FAILED {
			t.Errorf("panicked: %+v", op)
		}
		wait := func(ctx context.Context, _ func(int, string)) (any, error) { <-ctx.Done(); return nil, ctx.Err() }
		op = start(wait)
		if op, err := m.Cancel(t.Context(), op.Id); err != nil || op.State != api.CANCELLED {
			t.Errorf("cancelled: %+v, %v", op, err)
		}
		if _, err := m.Cancel(t.Context(), op.Id); refuse.Problem(err).Status != 409 {
			t.Errorf("cancelled twice: %v", err)
		}
		time.Sleep(2 * retainFor)
		if _, err := m.Get(op.Id); refuse.Problem(err).Status != 404 {
			t.Errorf("an old operation: %v", err)
		}
		op = start(wait)
		m.Close()
		if op, err := m.Get(op.Id); err != nil || op.State != api.FAILED || op.Problem.Type != "problem:interrupted" {
			t.Errorf("at Close: %+v, %v", op, err)
		}
		if _, err := m.Start("test", wait); err == nil || errors.Is(err, context.Canceled) {
			t.Errorf("after Close: %v", err)
		}
		if len(told) != 10 {
			t.Errorf("told %v", told)
		}
	})
}
