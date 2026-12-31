package dest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
)

// kept is a destination in the settings, which hold none of its secrets.
type kept struct {
	ID string `json:"id"`
	Input
	HostKey  string     `json:"host_key,omitempty"`
	KeySaved *time.Time `json:"key_saved,omitempty"`
}

func (s *Store) load() ([]*record, error) {
	var ks []kept
	if _, err := s.o.Config.Read(config.Destinations, &ks); err != nil {
		return nil, err
	}
	var out []*record
	for _, k := range ks {
		r := &record{ID: k.ID, Input: k.Input, HostKey: k.HostKey, KeySaved: k.KeySaved}
		if r.Kind == S3 {
			b, err := os.ReadFile(s.secretFile(r.ID))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			r.secret = strings.TrimSpace(string(b))
		}
		out = append(out, r)
	}
	rows, err := s.o.Repo.Q().ListDestinations(context.Background())
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		for _, r := range out {
			if r.ID != row.ID {
				continue
			}
			if err := json.Unmarshal([]byte(row.Figures), &r.Figures); err != nil {
				return nil, err
			}
			if r.LastSeen, err = repository.ParseOptTime(row.LastSeen); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// save writes the destinations and the known hosts they make; the caller
// holds s.mu.
func (s *Store) save() error {
	ks := []kept{}
	for _, r := range s.recs {
		ks = append(ks, kept{r.ID, r.Input, r.HostKey, r.KeySaved})
	}
	if err := s.o.Config.Write(map[string]any{config.Destinations: ks}); err != nil {
		return err
	}
	return s.writeKnownHosts(s.recs, s.knownHostsFile())
}

// keep writes what runs learned about r; the caller holds s.mu.
func (s *Store) keep(r *record) error {
	err := s.o.Repo.Q().SetDestination(context.Background(), db.SetDestinationParams{
		ID: r.ID, LastSeen: repository.OptTime(r.LastSeen), Figures: repository.JSON(r.Figures),
	})
	if err != nil {
		return fmt.Errorf("saving what %s holds: %w", r.ID, err)
	}
	return nil
}
