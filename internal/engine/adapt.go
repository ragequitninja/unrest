package engine

import (
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
)

// Each type here is one package as another sees it, named for the one
// that takes it: destJobs is the jobs as dest asks for them.

type destJobs struct{ *jobs.Store }

func (j destJobs) BackupName(id string) (string, bool) {
	b, ok := j.Backup(id)
	return b.Name, ok
}

func (j destJobs) Using(destID string) []dest.Using {
	var out []dest.Using
	bs := j.Backups()
	for _, b := range bs {
		if b.DestinationID == destID {
			out = append(out, dest.Using{BackupID: b.ID, Name: b.Name})
		}
	}
	for _, c := range j.Copies() {
		if c.ToID == destID {
			for _, b := range c.Carries(bs) {
				out = append(out, dest.Using{BackupID: b.ID, Name: b.Name, From: c.FromID})
			}
		}
	}
	return out
}

type destPlaces struct{ f *folders.Folders }

func (p destPlaces) Place(path string) (dest.Place, bool) {
	pl, ok := p.f.PlaceAt(path)
	return dest.Place{Label: pl.Label, USB: pl.USB, FileSystem: pl.FileSystem}, ok
}

func (p destPlaces) Makes(path string) error { return p.f.Makes(path) }

type jobsDests struct{ d *dest.Store }

func (j jobsDests) Destination(id string) (name string, confirmed, ok bool) {
	d, err := j.d.Get(id)
	return d.Name, d.KeySaved != nil, err == nil
}

type jobsFolders struct{ *folders.Folders }

func (j jobsFolders) Describe(path string) jobs.Folder {
	a := j.Folders.Describe(path)
	return jobs.Folder{Path: path, Kind: a.Kind, Label: a.Label, Apps: a.Apps, Machines: a.Machines, PartOfShare: a.PartOfShare, Missing: a.Missing}
}

type jobsSystem struct{ b Boot }

func (j jobsSystem) Size() (bytes, files int64, ok bool) {
	bytes, files, err := j.b.Size()
	return bytes, files, err == nil
}

type foldersBackups struct{ j *jobs.Store }

func (f foldersBackups) BackupFolders(id string) []string {
	b, _ := f.j.Backup(id)
	return b.Folders
}

type foldersDests struct{ d *dest.Store }

func (f foldersDests) DestinationFolders() []string { return f.d.LocalFolders() }

type appsHolders struct{ j *jobs.Store }

func (a appsHolders) AppBackups() map[string][]string {
	out := map[string][]string{}
	for _, b := range a.j.Backups() {
		for _, ap := range b.Apps {
			out[ap.ID] = append(out[ap.ID], b.ID)
		}
	}
	return out
}
