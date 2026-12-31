package jobs

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
)

// Copy is a copy as the owner defined it: the backups on From sent to To.
type Copy struct {
	ID string `json:"id"`
	// Name is empty for one named after its two ends.
	Name   string `json:"name"`
	FromID string `json:"from_id"`
	ToID   string `json:"to_id"`
	// All carries every backup that goes to From, ones made later too;
	// otherwise those in BackupIDs.
	All       bool     `json:"all"`
	BackupIDs []string `json:"backup_ids"`
	When      When     `json:"when"`
	Keep      Keep     `json:"keep"`
	// ExtraOptions are added to each restic copy it runs, after those of
	// its two destinations.
	ExtraOptions string `json:"extra_options"`
}

func (c Copy) clone() Copy {
	c.BackupIDs = slices.Clone(c.BackupIDs)
	return c
}

// Carries picks from backups those the copy takes now: the ones that go to
// its From, all of them or those chosen.
func (c Copy) Carries(backups []Backup) []Backup {
	var out []Backup
	for _, b := range backups {
		if b.DestinationID == c.FromID && (c.All || slices.Contains(c.BackupIDs, b.ID)) {
			out = append(out, b)
		}
	}
	return out
}

// CopyInput is the contract's CopyInput; what is nil is left as it is.
type CopyInput struct {
	Name      *string   `json:"name"`
	FromID    *string   `json:"from_id"`
	ToID      *string   `json:"to_id"`
	All       *bool     `json:"all"`
	BackupIDs *[]string `json:"backup_ids"`
	// When's schedule's fields left out stay as they are.
	When         *When   `json:"when"`
	Keep         *Keep   `json:"keep"`
	ExtraOptions *string `json:"extra_options"`
}

// CopyView is the contract's Copy: the definition and what follows from it.
type CopyView struct {
	Copy
	Carries     []string   `json:"carries"`
	Waiting     int        `json:"waiting"`
	WaitingSize int64      `json:"waiting_size,omitempty"`
	State       string     `json:"state"`
	Problem     string     `json:"problem,omitempty"`
	WaitingFor  string     `json:"waiting_for,omitempty"`
	UpTo        *time.Time `json:"up_to,omitempty"`
	NextRun     *time.Time `json:"next_run,omitempty"`
	LastRun     any        `json:"last_run,omitempty"`
}

func newCopy() Copy {
	return Copy{
		All: true, BackupIDs: []string{},
		When: When{Mode: ModeAfter, Schedule: Schedule{Frequency: Daily, Every: 4, Time: "05:00", Day: "sunday"}},
		Keep: Keep{Same, 7, 4, 12, 0},
	}
}

// ShowCopies returns the copies as the contract has them.
func (s *Store) ShowCopies() []CopyView {
	d := s.snapshot()
	out := []CopyView{}
	for _, c := range d.Copies {
		out = append(out, s.showCopy(c, d.Backups))
	}
	return out
}

// ShowCopy returns the copy with id as the contract has it.
func (s *Store) ShowCopy(id string) (CopyView, error) {
	c, ok := s.Copy(id)
	if !ok {
		return CopyView{}, noCopy(id)
	}
	return s.showCopy(c, s.Backups()), nil
}

// CreateCopy makes a copy of in, with defaults for what it leaves out.
func (s *Store) CreateCopy(in CopyInput) (CopyView, error) {
	var made Copy
	var backups []Backup
	err := s.edit(func(d *file) ([]change, error) {
		c := newCopy()
		var r [6]byte
		_, _ = rand.Read(r[:])
		c.ID = "c-" + hex.EncodeToString(r[:])
		if err := s.applyCopy(d, &c, in); err != nil {
			return nil, err
		}
		d.Copies = append(d.Copies, c)
		made, backups = c, d.Backups
		return []change{{KindCopy, c.ID, false}}, nil
	})
	if err != nil {
		return CopyView{}, err
	}
	return s.showCopy(made, backups), nil
}

// UpdateCopy changes the fields in gives. A new From clears the chosen
// backups unless in chooses again, since those on the new From are others.
func (s *Store) UpdateCopy(id string, in CopyInput) (CopyView, error) {
	var changed Copy
	var backups []Backup
	err := s.edit(func(d *file) ([]change, error) {
		i := slices.IndexFunc(d.Copies, func(c Copy) bool { return c.ID == id })
		if i < 0 {
			return nil, noCopy(id)
		}
		c := d.Copies[i].clone()
		if err := s.applyCopy(d, &c, in); err != nil {
			return nil, err
		}
		d.Copies[i] = c
		changed, backups = c, d.Backups
		return []change{{KindCopy, id, false}}, nil
	})
	if err != nil {
		return CopyView{}, err
	}
	return s.showCopy(changed, backups), nil
}

// RemoveCopy removes the copy. What it copied stays on To, kept by its rule.
func (s *Store) RemoveCopy(id string) error {
	return s.edit(func(d *file) ([]change, error) {
		i := slices.IndexFunc(d.Copies, func(c Copy) bool { return c.ID == id })
		if i < 0 {
			return nil, noCopy(id)
		}
		d.Copies = slices.Delete(d.Copies, i, i+1)
		return []change{{KindCopy, id, true}}, nil
	})
}

func (s *Store) applyCopy(d *file, c *Copy, in CopyInput) error {
	if in.Name != nil {
		c.Name = strings.TrimSpace(*in.Name)
		switch {
		case utf8.RuneCountInString(c.Name) > maxName:
			return refuse.Invalid("A copy's name is at most 60 characters.")
		case c.Name != "" && slices.ContainsFunc(d.Copies, func(o Copy) bool { return o.ID != c.ID && strings.EqualFold(o.Name, c.Name) }):
			return refuse.Invalid(fmt.Sprintf("There is already a copy called %s.", c.Name))
		}
	}
	if in.FromID != nil && *in.FromID != c.FromID {
		if err := s.usable(*in.FromID); *in.FromID != "" && err != nil {
			return err
		}
		c.FromID = *in.FromID
		c.BackupIDs = []string{}
	}
	if in.ToID != nil && *in.ToID != c.ToID {
		if err := s.usable(*in.ToID); *in.ToID != "" && err != nil {
			return err
		}
		c.ToID = *in.ToID
	}
	switch {
	case c.FromID == "":
		return refuse.Invalid("Choose the destination the copy takes backups from.")
	case c.ToID == "":
		return refuse.Invalid("Choose the destination the copy sends backups to.")
	case c.FromID == c.ToID:
		return refuse.Invalid("From and to have to be two different destinations.")
	case slices.ContainsFunc(d.Copies, func(o Copy) bool { return o.ID != c.ID && o.FromID == c.FromID && o.ToID == c.ToID }):
		return refuse.Invalid(fmt.Sprintf("There is already a copy from %s to %s.", s.destName(c.FromID), s.destName(c.ToID)))
	}
	if in.All != nil {
		c.All = *in.All
	}
	if in.BackupIDs != nil {
		c.BackupIDs = slices.Clone(*in.BackupIDs)
		for i, id := range c.BackupIDs {
			j := slices.IndexFunc(d.Backups, func(b Backup) bool { return b.ID == id })
			switch {
			case j < 0:
				return noBackup(id)
			case d.Backups[j].DestinationID != c.FromID:
				return refuse.Invalid(fmt.Sprintf("%s doesn't back up to %s.", d.Backups[j].Name, s.destName(c.FromID)))
			case slices.Contains(c.BackupIDs[:i], id):
				return refuse.Invalid(fmt.Sprintf("%s is chosen twice.", d.Backups[j].Name))
			}
		}
	}
	if in.When != nil {
		w := *in.When
		w.Schedule = w.Schedule.over(c.When.Schedule)
		if w.Mode != ModeAfter && w.Mode != ModeSchedule && w.Mode != ModeManual {
			return refuse.Invalid("A copy runs after each backup, on its own schedule, or only when you ask.")
		}
		if err := w.Schedule.validate(); err != nil {
			return err
		}
		c.When = w
	}
	if in.Keep != nil {
		k, err := in.Keep.set(true)
		if err != nil {
			return err
		}
		c.Keep = k
	}
	if in.ExtraOptions != nil {
		o, err := extraOptions(*in.ExtraOptions, restic.SplitOptions, "copy")
		if err != nil {
			return err
		}
		c.ExtraOptions = o
	}
	return nil
}

func noCopy(id string) error { return refuse.Missing(fmt.Sprintf("There is no copy %s.", id)) }

func (s *Store) showCopy(c Copy, backups []Backup) CopyView {
	v := CopyView{Copy: c, Carries: []string{}}
	for _, b := range c.Carries(backups) {
		v.Carries = append(v.Carries, b.ID)
	}
	var rs CopyState
	if s.Runs != nil {
		rs = s.Runs.CopyState(c.ID)
		v.LastRun = s.Runs.LastRun(KindCopy, c.ID)
	}
	v.Waiting, v.WaitingSize, v.Problem, v.WaitingFor = rs.Waiting, rs.WaitingSize, rs.Problem, rs.WaitingFor
	if !rs.UpTo.IsZero() {
		u := rs.UpTo.UTC()
		v.UpTo = &u
	}
	switch {
	case rs.State == "copying" || rs.State == "queued":
		v.State = rs.State
	case len(v.Carries) == 0:
		v.State = "nothing_to_copy"
	case rs.State != "":
		v.State = rs.State
	default:
		v.State = "not_run"
	}
	if t, ok := c.When.Next(s.now(), s.Zone()); ok {
		t = t.UTC()
		v.NextRun = &t
	}
	return v
}
