package restore

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/vms"
)

// Source is the contract's RestoreSource.
type Source struct {
	Kind       string   `json:"kind"`
	Source     string   `json:"source"`
	Name       string   `json:"name"`
	Label      string   `json:"label"`
	FolderKind string   `json:"folder_kind,omitempty"`
	InPlace    bool     `json:"in_place"`
	Size       *int64   `json:"size,omitempty"`
	Holders    []Holder `json:"holders"`
}

// Holder is the contract's Holder.
type Holder struct {
	BackupID        string         `json:"backup_id"`
	BackupName      string         `json:"backup_name"`
	Host            string         `json:"host"`
	ThisServer      bool           `json:"this_server"`
	DestinationID   string         `json:"destination_id"`
	DestinationName string         `json:"destination_name"`
	Copied          bool           `json:"copied"`
	Away            bool           `json:"away"`
	Schedule        *jobs.Schedule `json:"schedule,omitempty"`
}

// Date is the contract's Snapshot.
type Date struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	Kept string    `json:"kept"`
}

// Why a date is kept.
const (
	KeptLatest = "latest"
	KeptEvery  = "every"
	KeptWeek   = "week"
	KeptMonth  = "month"
	KeptYear   = "year"
	KeptFirst  = "first"
)

// Sources are what the backups at every destination hold, whoever made them:
// servers' settings, the apps, the virtual machines, then the folders, each with the backups and
// destinations it can come from, quickest first. A destination away and
// not listed since the start counts what this server's backups stored
// there.
func (r *Restorer) Sources(ctx context.Context) ([]Source, error) {
	backups := r.o.Jobs.Backups()
	type held struct {
		Holder
		at     int
		newest restic.Snapshot
	}
	bySource := map[string][]held{}
	for at, d := range r.order() {
		snaps, ok, err := r.listing(ctx, d)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		gone := away(d) || err != nil
		if !ok {
			for _, b := range backups {
				if !r.o.Runs.Stored(b.ID, d.ID) {
					continue
				}
				h := r.holder(b.ID, r.o.Server, d, backups)
				h.Away, h.Copied = gone, b.DestinationID != d.ID
				for _, src := range sourcesOf(b) {
					bySource[src.tag] = append(bySource[src.tag], held{Holder: h, at: at, newest: restic.Snapshot{Paths: src.paths}})
				}
			}
			continue
		}
		newest := map[[3]string]restic.Snapshot{}
		var order [][3]string
		for _, s := range snaps {
			b, src := tagged(s)
			if b == "" || src == "" {
				continue
			}
			k := [3]string{src, b, s.Host}
			n, seen := newest[k]
			if !seen {
				order = append(order, k)
			}
			if !seen || s.Time.After(n.Time) {
				newest[k] = s
			}
		}
		for _, k := range order {
			s := newest[k]
			h := r.holder(k[1], k[2], d, backups)
			h.Away, h.Copied = gone, s.Original != ""
			bySource[k[0]] = append(bySource[k[0]], held{Holder: h, at: at, newest: s})
		}
	}
	out := []Source{}
	for tag, hs := range bySource {
		slices.SortFunc(hs, func(a, b held) int {
			return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(others(a.Holder), others(b.Holder)), strings.Compare(a.BackupName, b.BackupName))
		})
		latest := slices.MaxFunc(hs, func(a, b held) int { return a.newest.Time.Compare(b.newest.Time) }).newest
		s := Source{Kind: kindOf(tag), Source: tag, Holders: make([]Holder, len(hs))}
		for i, h := range hs {
			s.Holders[i] = h.Holder
		}
		if latest.Bytes > 0 {
			n := int64(latest.Bytes)
			s.Size = &n
		}
		switch s.Kind {
		case KindSettings:
			s.Name, s.Label, s.InPlace = "settings", settingsLabel, true
		case KindSystem:
			s.Name, s.Label = "system", "Another system's settings"
		case KindApp, KindVM:
			s.Name = strings.TrimPrefix(tag, "app:")
			s.Label = r.o.Apps.Title(s.Name)
			// Listed from what this server's backups say, it has no paths.
			s.InPlace = len(latest.Paths) == 0 || remakes(latest, s.Name)
		default:
			if len(latest.Paths) == 0 {
				continue
			}
			s.Name = latest.Paths[0]
			s.Label, s.FolderKind = r.o.Folders.Label(s.Name), "folder"
			if path.Dir(s.Name) == folders.User {
				s.FolderKind = "share"
			}
			_, ours := r.o.Folders.Root(s.Name)
			s.InPlace = ours && r.o.Folders.Available(s.Name)
		}
		out = append(out, s)
	}
	rankOf := map[string]int{KindSettings: 0, KindSystem: 1, KindApp: 2, KindVM: 3, KindFolder: 4}
	slices.SortFunc(out, func(a, b Source) int {
		return cmp.Or(cmp.Compare(rankOf[a.Kind], rankOf[b.Kind]), strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)))
	})
	return out, nil
}

func others(h Holder) int {
	if h.ThisServer {
		return 0
	}
	return 1
}

// remakes reports whether the backup s of app id says how to make it again.
func remakes(s restic.Snapshot, id string) bool {
	return slices.Contains(s.Paths, definition(id))
}

// definition is where a backup of app id says what it was.
func definition(id string) string {
	if vms.Is(id) {
		return vms.Folder(id)
	}
	return path.Join(apps.Definitions, strings.TrimPrefix(id, "container:"))
}

// holder is backup id of host at d, as far as this server knows the backup.
func (r *Restorer) holder(id, host string, d dest.Destination, backups []jobs.Backup) Holder {
	h := Holder{BackupID: id, BackupName: id, Host: host, ThisServer: host == r.o.Server, DestinationID: d.ID, DestinationName: d.Name}
	if !h.ThisServer {
		return h
	}
	if i := slices.IndexFunc(backups, func(b jobs.Backup) bool { return b.ID == id }); i >= 0 {
		s := backups[i].Schedule
		h.BackupName, h.Schedule = backups[i].Name, &s
	}
	return h
}

type source struct {
	tag   string
	paths []string
}

// sourcesOf are what a backup reads, by their tags.
func sourcesOf(b jobs.Backup) []source {
	var out []source
	if b.Settings {
		out = append(out, source{tag: jobs.SettingsTag})
	}
	for _, a := range b.Apps {
		out = append(out, source{tag: jobs.AppTag(a.ID)})
	}
	for _, p := range b.Folders {
		out = append(out, source{tag: "folder:" + jobs.FolderKey(p), paths: []string{p}})
	}
	return out
}

// Dates are the dates a backup's source can come back from at a
// destination, newest first, each with why it is kept. host is the server that
// made the backup, this one when empty.
func (r *Restorer) Dates(ctx context.Context, destID, backupID, source, host string) ([]Date, error) {
	host = cmp.Or(host, r.o.Server)
	if destID == "" || backupID == "" || source == "" {
		return nil, refuse.Invalid("Give the destination, the backup and the source.")
	}
	d, err := r.open(destID)
	if err != nil {
		return nil, err
	}
	all, _, err := r.listing(ctx, d)
	if err != nil {
		return nil, err
	}
	var snaps []restic.Snapshot
	for _, s := range all {
		if b, src := tagged(s); b == backupID && src == source && s.Host == host {
			snaps = append(snaps, s)
		}
	}
	if len(snaps) == 0 {
		return nil, refuse.Missing(d.Name + " holds no such backup.")
	}
	why := map[string][]string{}
	if keep, ok := r.keep(backupID, d.ID); ok && host == r.o.Server {
		if g, err := restic.Policy(snaps, keep, r.o.Now()); err == nil {
			for _, k := range g.Keep {
				why[k.ID] = k.Reasons
			}
		}
	}
	slices.SortStableFunc(snaps, func(a, b restic.Snapshot) int { return b.Time.Compare(a.Time) })
	out := make([]Date, len(snaps))
	for i, s := range snaps {
		k := kept(why[s.ID])
		switch {
		case i == 0:
			k = KeptLatest
		case i == len(snaps)-1:
			k = KeptFirst
		case k != "":
		case out[i-1].Kept == KeptLatest:
			k = KeptEvery
		default:
			// Kept by no rule this server knows, as a backup another
			// server made: it goes with the date after it.
			k = out[i-1].Kept
		}
		out[i] = Date{ID: s.ID, Time: s.Time.UTC(), Kept: k}
	}
	return out, nil
}

// kept is the shortest span of a keep rule that keeps a date, by restic's
// reasons: "within 7d", "weekly within 28d", "monthly within 12m".
func kept(reasons []string) string {
	for _, k := range []struct{ kept, word string }{{KeptEvery, "within"}, {KeptWeek, "weekly"}, {KeptMonth, "monthly"}, {KeptYear, "yearly"}} {
		if slices.ContainsFunc(reasons, func(r string) bool { return strings.HasPrefix(strings.TrimPrefix(r, "oldest "), k.word) }) {
			return k.kept
		}
	}
	return ""
}

// keep is the rule backup id's backups at destination destID are kept by:
// its own where it goes, its copy's where it is copied to.
func (r *Restorer) keep(id, destID string) (restic.Keep, bool) {
	backups := r.o.Jobs.Backups()
	i := slices.IndexFunc(backups, func(b jobs.Backup) bool { return b.ID == id })
	if i < 0 {
		return restic.Keep{}, false
	}
	b := backups[i]
	k, ok := b.Keep, b.DestinationID == destID
	for _, c := range r.o.Jobs.Copies() {
		if !ok && c.ToID == destID && len(c.Carries([]jobs.Backup{b})) > 0 {
			k, ok = c.KeepFor(b), true
		}
	}
	f := k.Forget()
	return restic.Keep{Last: f.Last, Within: f.Within, WithinWeekly: f.WithinWeekly, WithinMonthly: f.WithinMonthly, WithinYearly: f.WithinYearly}, ok
}
