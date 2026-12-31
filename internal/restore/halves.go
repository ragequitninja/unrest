package restore

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/ragequitninja/unrest/internal/repository"
)

// half is a restore of files that didn't end well. A file it was writing can be
// as long as it should be with parts of it missing, and only its date tells.
type half struct {
	RunID    string `json:"run_id"`
	Snapshot string `json:"snapshot"`
	// Paths are what it was to write.
	Paths []string `json:"paths"`
	// Replaced is whether it wrote over what was there.
	Replaced bool `json:"replaced,omitempty"`
	// From and To are when it wrote, To zero while it does.
	From time.Time `json:"from"`
	To   time.Time `json:"to,omitzero"`
	// Died is whether the daemon went with it. To is then when the daemon was
	// back, and the owner can have written files of their own before that.
	Died bool `json:"died,omitempty"`
}

// halfFor is how long one is kept.
const halfFor = 90 * 24 * time.Hour

func (r *Restorer) halves() []half {
	var hs []half
	if _, err := r.o.Repo.Document(context.Background(), repository.Halves, &hs); err != nil {
		slog.Warn("reading the restores of files cut short", "err", err)
	}
	return hs
}

func (r *Restorer) editHalves(edit func([]half) []half) {
	r.keeping.Lock()
	defer r.keeping.Unlock()
	if err := r.o.Repo.SetDocument(context.Background(), repository.Halves, edit(r.halves())); err != nil {
		slog.Warn("keeping the restores of files cut short", "err", err)
	}
}

// writing notes that h begins to write.
func (r *Restorer) writing(h half) {
	r.editHalves(func(hs []half) []half {
		return append(slices.DeleteFunc(hs, func(o half) bool { return h.From.Sub(o.From) > halfFor }), h)
	})
}

// wrote ends h. Once whole, it has put right those of the same date before it
// that wrote no more than it did.
func (r *Restorer) wrote(h half, whole bool) {
	r.editHalves(func(hs []half) []half {
		if whole {
			return slices.DeleteFunc(hs, func(o half) bool {
				return o.RunID == h.RunID || o.Snapshot == h.Snapshot && !slices.ContainsFunc(o.Paths, func(p string) bool {
					return !slices.ContainsFunc(h.Paths, func(q string) bool { return within(p, q) })
				})
			})
		}
		for i := range hs {
			if hs[i].RunID == h.RunID {
				hs[i].To = time.Now()
			}
		}
		return hs
	})
}

// died ends those a daemon that died left going.
func (r *Restorer) died() {
	if !slices.ContainsFunc(r.halves(), func(h half) bool { return h.To.IsZero() }) {
		return
	}
	r.editHalves(func(hs []half) []half {
		for i := range hs {
			if hs[i].To.IsZero() {
				hs[i].To, hs[i].Died = time.Now(), true
			}
		}
		return hs
	})
}

// halfWritten returns a test for the files that a restore cut short was writing
// to plan, nil when there was none. made is whether restic surely made it, not
// wrote over it: it gives a file its owner, mode and date only once all are
// written, and until then one it made is root's alone.
func (r *Restorer) halfWritten(plan []part) func(p string) (made, half bool) {
	var hs []half
	for _, h := range r.halves() {
		if !h.To.IsZero() && slices.ContainsFunc(plan, func(pt part) bool {
			return slices.ContainsFunc(pt.writes(), func(p string) bool {
				return slices.ContainsFunc(h.Paths, func(q string) bool { return within(p, q) || within(q, p) })
			})
		}) {
			hs = append(hs, h)
		}
	}
	if hs == nil {
		return nil
	}
	return func(p string) (made, half bool) {
		fi, err := os.Lstat(r.at(p))
		if err != nil || !fi.Mode().IsRegular() {
			return false, false
		}
		st, _ := fi.Sys().(*syscall.Stat_t)
		roots := int(st.Uid) == os.Geteuid() && fi.Mode().Perm() == 0o600
		for _, h := range hs {
			if (h.Replaced || roots) && slices.ContainsFunc(h.Paths, func(q string) bool { return within(p, q) }) &&
				!fi.ModTime().Before(h.From.Add(-time.Second)) && !fi.ModTime().After(h.To.Add(time.Second)) {
				half = true
				made = made || roots && !h.Died
			}
		}
		return made, half
	}
}

// clear removes those of there that a restore cut short made and left half
// written. It returns the rest, or with halves only those that can hold what
// the owner changed meanwhile, which are only renamed.
func (r *Restorer) clear(h handle, there []string, halfWritten func(string) (bool, bool), halves bool) ([]string, error) {
	var rest []string
	for _, p := range there {
		made, half := halfWritten(p)
		switch {
		case made && half:
			h.Log(r.o.Folders.Label(p) + " was left half written by a restore that was cut short, so it is put back")
			if err := r.remove(p); err != nil {
				return nil, err
			}
		case half || !halves:
			rest = append(rest, p)
		}
	}
	return rest, nil
}
