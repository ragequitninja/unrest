package jobs

import (
	"time"

	"github.com/ragequitninja/unrest/internal/config"
)

// keptBackup is a backup with what the page isn't shown.
type keptBackup struct {
	Backup
	Since time.Time `json:"since"`
}

func load(conf *config.Store) (file, error) {
	var f file
	var bs []keptBackup
	if _, err := conf.Read(config.Backups, &bs); err != nil {
		return f, err
	}
	for _, k := range bs {
		k.Backup.Since = k.Since
		f.Backups = append(f.Backups, k.Backup)
	}
	if _, err := conf.Read(config.Copies, &f.Copies); err != nil {
		return f, err
	}
	_, err := conf.Read(config.UsedIDs, &f.Used)
	return f, err
}

func save(conf *config.Store, f file) error {
	bs := []keptBackup{}
	for _, b := range f.Backups {
		bs = append(bs, keptBackup{b, b.Since})
	}
	return conf.Write(map[string]any{config.Backups: bs, config.Copies: append([]Copy{}, f.Copies...), config.UsedIDs: append([]string{}, f.Used...)})
}
