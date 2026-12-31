// Package operations runs the slow work a request starts and doesn't wait
// for. Operations are kept in memory: one still going when the daemon stops
// is gone, and is asked for again.
package operations

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/problem"
)

const (
	// retainFor is how long finished operations are kept.
	retainFor = time.Hour
	// progressEvery is the most often operation.progress is published for
	// one operation; Get always has the latest value.
	progressEvery = 250 * time.Millisecond
	// stopWait is how long Cancel and Close wait for a task to return.
	stopWait = 5 * time.Second
)

// Task is an operation's work. It reports how far it is, in thousandths, and
// what it does, and returns the operation's result, a value that marshals to
// a JSON object, or nil. It must return soon after ctx ends. An error that is
// a problem.Error becomes the operation's problem as it is; any other is an
// internal error with its text.
type Task func(ctx context.Context, progress func(permille int, message string)) (result any, err error)

// Manager starts, tracks and cancels operations.
type Manager struct {
	publish func(typ, subject string, payload any)
	now     func() time.Time

	mu     sync.Mutex
	runs   map[string]*run
	closed bool
	wg     sync.WaitGroup
}

type run struct {
	op     api.Operation
	cancel context.CancelCauseFunc
	done   chan struct{}
	// told is when operation.progress was last published.
	told time.Time
}

// Causes of a task's context ending, which decide its final state.
var (
	errCancelled = errors.New("cancelled")
	errStopped   = errors.New("stopped")
)

// New returns a manager that tells publish of each change.
func New(publish func(typ, subject string, payload any)) *Manager {
	return &Manager{publish: publish, now: time.Now, runs: map[string]*run{}}
}

// Start runs task in the background. It outlives the request that started
// it, until Cancel or Close.
func (m *Manager) Start(kind string, task Task) (api.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return api.Operation{}, problem.NewError(http.StatusServiceUnavailable, problem.Unavailable, "Backups is stopping. Try again in a moment.")
	}
	m.prune()
	ctx, cancel := context.WithCancelCause(context.Background())
	r := &run{
		op:     api.Operation{Id: rand.Text(), Kind: kind, State: api.RUNNING, Created: m.now().UTC()},
		cancel: cancel, done: make(chan struct{}),
	}
	m.runs[r.op.Id] = r
	m.tell(r)
	m.wg.Go(func() { m.execute(ctx, r, task) })
	return r.op, nil
}

func (m *Manager) execute(ctx context.Context, r *run, task Task) {
	defer close(r.done)
	result, err := safely(ctx, task, func(permille int, message string) { m.progress(r, permille, message) })
	var obj *map[string]any
	if err == nil {
		obj, err = object(result)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	r.op.Finished = &now
	switch cause := context.Cause(ctx); {
	case err == nil:
		r.op.State, r.op.Result, r.op.ProgressPermille = api.SUCCEEDED, obj, 1000
	case errors.Is(cause, errCancelled):
		r.op.State = api.CANCELLED
	default:
		p, ok := problem.From(err)
		switch {
		case errors.Is(cause, errStopped):
			p = problem.New(http.StatusServiceUnavailable, "interrupted", "Backups stopped before this finished. Start it again.")
		case !ok:
			p = problem.New(http.StatusInternalServerError, problem.Internal, err.Error())
		}
		r.op.State, r.op.Problem = api.FAILED, &p
	}
	m.tell(r)
}

// safely runs task, so that one that panics fails on its own.
func safely(ctx context.Context, task Task, progress func(int, string)) (result any, err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("operation panicked: %v", v)
		}
	}()
	return task(ctx, progress)
}

func (m *Manager) progress(r *run, permille int, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.op.ProgressPermille = max(0, min(1000, permille))
	if message != "" {
		r.op.Message = &message
	}
	now := m.now()
	if now.Sub(r.told) < progressEvery {
		return
	}
	r.told = now
	m.publish("operation.progress", r.op.Id,
		api.OperationProgress{Id: r.op.Id, ProgressPermille: r.op.ProgressPermille, Message: r.op.Message})
}

// tell publishes r's state; m.mu is held. The result can be large, so it is
// left for Get.
func (m *Manager) tell(r *run) {
	op := r.op
	op.Result = nil
	m.publish("operation.updated", op.Id, op)
}

// Get is the operation id as it is now.
func (m *Manager) Get(id string) (api.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prune()
	r, ok := m.runs[id]
	if !ok {
		return api.Operation{}, problem.NewError(http.StatusNotFound, problem.NotFound, "There is no operation "+id+".")
	}
	return r.op, nil
}

// Cancel asks the operation id to stop and waits a few seconds for it to.
func (m *Manager) Cancel(ctx context.Context, id string) (api.Operation, error) {
	op, err := m.Get(id)
	if err != nil {
		return op, err
	}
	if op.Finished != nil {
		return op, problem.NewError(http.StatusConflict, "operation-finished", "It has already finished.")
	}
	m.mu.Lock()
	r := m.runs[id]
	m.mu.Unlock()
	r.cancel(errCancelled)
	select {
	case <-r.done:
	case <-time.After(stopWait):
	case <-ctx.Done():
	}
	return m.Get(id)
}

// Close stops every operation and waits a few seconds for them; later Starts
// fail.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, r := range m.runs {
		r.cancel(errStopped)
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(stopWait):
	}
}

// prune forgets operations finished long ago; m.mu is held.
func (m *Manager) prune() {
	for id, r := range m.runs {
		if r.op.Finished != nil && m.now().Sub(*r.op.Finished) > retainFor {
			delete(m.runs, id)
		}
	}
}

// object marshals a task's result to a JSON object.
func object(result any) (*map[string]any, error) {
	if result == nil {
		return nil, nil
	}
	b, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("encode the result: %w", err)
	}
	obj := map[string]any{}
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, fmt.Errorf("the result is not a JSON object: %w", err)
	}
	return &obj, nil
}
