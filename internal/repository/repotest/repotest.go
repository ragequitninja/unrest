// Package repotest opens what the daemon keeps, for tests.
package repotest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/operations"
	"github.com/ragequitninja/unrest/internal/repository"
)

// Store is the settings, a database and what is published.
type Store struct {
	Config *config.Store
	Repo   *repository.Repository
	Feed   *feed.Feed
	Ops    *operations.Manager

	mu     sync.Mutex
	events []Event
}

// New is Open's repository alone.
func New(t testing.TB, dir string) *repository.Repository { return Open(t, dir).Repo }

// Open opens the settings and the database in dir until the test ends.
// Opening the same dir again is a restart. An event the contract doesn't have
// fails the test.
func Open(t testing.TB, dir string) *Store {
	t.Helper()
	s := &Store{Feed: feed.New()}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	if s.Config, err = config.Open(filepath.Join(dir, "config")); err != nil {
		t.Fatal(err)
	}
	if s.Repo, err = repository.Open(t.Context(), filepath.Join(dir, "state.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Repo.Close() })
	schemas := eventSchemas(t)
	s.Feed.Watch(func(ev feed.Event) {
		b, _ := json.Marshal(ev.Payload)
		var v any
		_ = json.Unmarshal(b, &v)
		if sch := schemas[ev.Type]; sch == nil {
			t.Errorf("the contract has no event %s", ev.Type)
		} else if err := sch.VisitJSON(v); err != nil {
			t.Errorf("event %s: %v", ev.Type, err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.events = append(s.events, Event{ev.Type, ev.Subject, string(b)})
	})
	s.Ops = operations.New(s.Feed.Publish)
	t.Cleanup(s.Ops.Close)
	return s
}

// eventSchemas are the payloads of the contract's events by type.
func eventSchemas(t testing.TB) map[string]*openapi3.Schema {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*openapi3.Schema{}
	for _, ref := range spec.Components.Schemas {
		if typ, ok := ref.Extensions["x-event-type"].(string); ok {
			out[typ] = ref.Value
		} else if typ, ok := ref.Value.Extensions["x-event-type"].(string); ok {
			out[typ] = ref.Value
		}
	}
	return out
}

// Event is an event published.
type Event struct{ Type, Subject, Payload string }

// Events are the events published so far.
func (s *Store) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

// Finished waits for operation id to finish and returns it.
func Finished(t testing.TB, ops *operations.Manager, id string) api.Operation {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		op, err := ops.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if op.Finished != nil {
			return op
		}
	}
	t.Fatalf("operation %s didn't finish", id)
	return api.Operation{}
}
