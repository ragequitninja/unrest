package restore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/vms"
)

// halfway is what the folders put back so far are renamed to while an app
// goes back to those set aside.
const halfway = ".half-restored"

// Unfinished is an app's restore from before its folders are set aside until
// they are put back, or kept because it was cut short.
type Unfinished struct {
	RunID string    `json:"run_id"`
	App   string    `json:"app"`
	Title string    `json:"title"`
	At    time.Time `json:"at"`
	Moved []moved   `json:"moved"`
	// New are the folders it puts back that weren't there before.
	New []string `json:"new"`
	// Aside is whether all of Moved were set aside, so that its folders were
	// being put back.
	Aside bool `json:"aside"`
	// Left is whether the app is half restored, for the owner to put right.
	Left bool `json:"left"`

	// Back is whether its files are back, so that only its container is left
	// to be made again, if Make, and started. Apps knows of that until the
	// server restarts.
	Back bool `json:"back,omitempty"`
	Make bool `json:"make,omitempty"`
	// Waits is whether that is for the array or Docker to come back.
	Waits bool `json:"waits,omitempty"`
	// Had is the container it had, and Boot are the checksums of what its
	// backup has for the boot device, by path.
	Had  string            `json:"had,omitempty"`
	Boot map[string]string `json:"boot,omitempty"`
}

// moved is a folder set aside, and what it is renamed to while it goes back.
type moved struct {
	Path string `json:"path"`
	To   string `json:"to"`
	Half string `json:"half"`
}

func (r *Restorer) unfinished() []Unfinished {
	var us []Unfinished
	if _, err := r.o.Repo.Document(context.Background(), repository.Restores, &us); err != nil {
		slog.Warn("reading the restores cut short", "err", err)
	}
	return us
}

// note writes u down in place of what was kept of its run.
func (r *Restorer) note(u Unfinished) error {
	r.keeping.Lock()
	defer r.keeping.Unlock()
	us := slices.DeleteFunc(r.unfinished(), func(o Unfinished) bool { return o.RunID == u.RunID })
	return r.o.Repo.SetDocument(context.Background(), repository.Restores, append(us, u))
}

// forget drops the restores that over picks.
func (r *Restorer) forget(over func(Unfinished) bool) {
	r.keeping.Lock()
	defer r.keeping.Unlock()
	if err := r.o.Repo.SetDocument(context.Background(), repository.Restores, slices.DeleteFunc(r.unfinished(), over)); err != nil {
		slog.Warn("keeping the restores cut short", "err", err)
	}
}

func (r *Restorer) there(p string) bool {
	_, err := os.Lstat(r.at(p))
	return err == nil
}

// partly reports whether u put back part of an app that had no folders here
// before, so there is nothing to go back to.
func (r *Restorer) partly(u Unfinished) bool {
	return len(u.Moved) == 0 && slices.ContainsFunc(u.New, r.there)
}

// goBack puts back the folder m set aside. Stopped anywhere, it can be done
// again: what was set aside goes only by being renamed to its own name.
func (r *Restorer) goBack(m moved) error {
	if r.there(m.To) {
		if err := r.rename(m.Path, m.Half); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := r.rename(m.To, m.Path); err != nil {
			return err
		}
	}
	if err := r.remove(m.Half); err != nil {
		slog.Warn("removing a folder half restored", "path", m.Half, "err", err)
	}
	return nil
}

// filesBack notes that u's files are back, in place of what was kept of
// restores of its app before.
func (r *Restorer) filesBack(u *Unfinished, def apps.Definition) error {
	u.Boot = map[string]string{}
	for p, b := range def.Boot {
		u.Boot[p] = checksum(b)
	}
	if strings.HasPrefix(u.App, "container:") && len(u.Boot) > 0 {
		// With Docker just gone, it is as if it had none.
		u.Had, _ = r.o.Apps.Container(u.App)
		u.Make = u.Had == "" || !r.defined(*u)
	}
	u.Back = true
	if err := r.note(*u); err != nil {
		u.Back = false
		return err
	}
	r.forget(func(o Unfinished) bool { return o.App == u.App && o.RunID != u.RunID })
	return nil
}

func checksum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// defined reports whether what the backup has for the boot device is there.
func (r *Restorer) defined(u Unfinished) bool {
	for p, sum := range u.Boot {
		if b, err := os.ReadFile(r.at(p)); err != nil || checksum(b) != sum {
			return false
		}
	}
	return true
}

// lost reports whether u's container is still to be made.
func (r *Restorer) lost(u Unfinished) (bool, error) {
	if !u.Make {
		return false, nil
	}
	now, err := r.o.Apps.Container(u.App)
	return now == "" || now == u.Had, err
}

// Settled ends the restore that left app to be made or started, now that it
// was tried again. The run says already how that went.
func (r *Restorer) Settled(app string) {
	for _, u := range r.unfinished() {
		if u.App == app && u.Back && !u.Left {
			r.settle(u, false)
		}
	}
}

// settle forgets u, or leaves it to the owner when its container is lost.
// restarted is whether Apps had forgotten it, with the server restarted.
func (r *Restorer) settle(u Unfinished, restarted bool) {
	lost, err := r.lost(u)
	if err != nil {
		slog.Warn("looking for the container of an app put back", "app", u.App, "err", err)
		return
	}
	const before = "The server was restarted before that. "
	switch {
	case lost && r.defined(u):
		u.Left = true
		u.Had, _ = r.o.Apps.Container(u.App)
		if restarted {
			r.o.Runs.Amend(u.RunID, "", before+r.Advice(u))
		}
		if err := r.note(u); err != nil {
			slog.Warn("keeping the restores cut short", "err", err)
		}
		return
	case lost && restarted:
		r.o.Runs.Amend(u.RunID, "", before+u.Title+"'s files are back, but its template isn't. Restore it again.")
	case u.Waits && restarted && r.o.Apps.Idle(u.App):
		r.o.Runs.Amend(u.RunID, "", before+u.Title+" isn't running. Start it on the "+page(u.App)+" page.")
	}
	r.forget(func(o Unfinished) bool { return o.RunID == u.RunID })
}

// Mend puts back what the restores of apps that a run that died left halfway
// had set aside. It leaves one alone when the app can have run since, by
// held, or when something set aside is gone: what the app wrote, or the only
// good copy, could be lost. It answers false while their storage isn't there.
// Virtual machines are mended when machines, and apps when not.
func (r *Restorer) Mend(machines bool, held func(app string) bool) bool {
	for _, u := range r.unfinished() {
		if u.Left || vms.Is(u.App) != machines || !slices.Contains(r.cut, u.RunID) {
			continue
		}
		if u.Back {
			if !r.o.Apps.Holds(u.App) {
				r.settle(u, true)
			}
			continue
		}
		moved, sure := 0, held(u.App)
		for _, m := range u.Moved {
			if !r.o.Folders.Available(m.Path) {
				return false
			}
			sure = sure && r.straight(m.Path) == nil
			switch aside := r.there(m.To); {
			case aside && !u.Aside && r.there(m.Path):
				moved++
				sure = false
			case aside || r.there(m.Half):
				moved++
			case u.Aside:
				sure = false
			}
		}
		if moved == 0 && !r.partly(u) {
			r.forget(func(o Unfinished) bool { return o.RunID == u.RunID })
			continue
		}
		var err error
		if sure {
			for _, m := range u.Moved {
				err = errors.Join(err, r.goBack(m))
			}
		}
		if err != nil {
			slog.Warn("putting an app back as it was", "app", u.App, "err", err)
		}
		if !sure || moved == 0 || err != nil {
			u.Left = true
			if err := r.note(u); err != nil {
				slog.Warn("keeping the restores cut short", "err", err)
			}
			r.o.Runs.Amend(u.RunID, runner.Failed, u.Title+" is half restored. "+r.Advice(u))
			continue
		}
		r.forget(func(o Unfinished) bool { return o.RunID == u.RunID })
		r.o.Runs.Amend(u.RunID, "", u.Title+" was put back as it was before the restore.")
	}
	return true
}

// Half are the apps half restored that the owner hasn't put right yet.
func (r *Restorer) Half() []Unfinished {
	return slices.DeleteFunc(r.unfinished(), func(u Unfinished) bool {
		if u.Left && u.Back {
			now, err := r.o.Apps.Container(u.App)
			seen := err == nil && (now != u.Had || !r.defined(u))
			if seen {
				r.forget(func(o Unfinished) bool { return o.RunID == u.RunID })
			}
			return seen || err != nil
		}
		return !u.Left || !r.partly(u) && !slices.ContainsFunc(u.Moved, func(m moved) bool { return r.there(m.To) })
	})
}

// Advice is what the owner can do about u.
func (r *Restorer) Advice(u Unfinished) string {
	if u.Back {
		s := u.Title + "'s files and template are back, but the container wasn't made again. "
		if u.Had == "" {
			return s + "Add it from its template on the Docker page."
		}
		return s + "It is set up as it was before. Restore it again."
	}
	var had, now []string
	for _, m := range u.Moved {
		if r.there(m.To) {
			had, now = append(had, r.o.Folders.Label(m.To)), append(now, r.o.Folders.Label(m.Path))
		}
	}
	if len(had) == 0 {
		return "Stop " + u.Title + " on the " + page(u.App) + " page if it runs, and restore it again."
	}
	return fmt.Sprintf("What it had before is still in %s. Stop %s on the %s page and restore it again. Or go back yourself: move %s away, and give what it had before its old name.",
		listWords(had), u.Title, page(u.App), listWords(now))
}
