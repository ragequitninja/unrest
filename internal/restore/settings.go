package restore

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
)

// Assignments is the file that says which disk goes where in the array.
const Assignments = boot.Config + "/super.dat"

// SettingsInput is the contract's SettingsRestore.
type SettingsInput struct {
	DestinationID string `json:"destination_id"`
	Snapshot      string `json:"snapshot"`
	// One of Folder, where they go, and Paths, what goes back where it was, is
	// given.
	Folder      string   `json:"folder"`
	Paths       []string `json:"paths"`
	Assignments bool     `json:"assignments"`
}

// Part is the contract's SettingsPart.
type Part struct {
	Part  string   `json:"part"`
	Paths []string `json:"paths"`
}

// settingsParts are the files of a boot device's config folder that belong
// together. A later part can be inside an earlier one.
var settingsParts = []Part{
	{"shares", []string{"shares", "share.cfg", "smb-extra.conf", "smb-fruit.conf"}},
	{"templates", []string{"plugins/dockerMan/templates-user"}},
	{"plugins", []string{"plugins"}},
	{"users", []string{"passwd", "shadow", "smbpasswd"}},
	{"network", []string{"network.cfg", "network-rules.cfg"}},
	{"vpn", []string{"wireguard"}},
	{"identity", []string{"ident.cfg", "docker.cfg", "domain.cfg"}},
	{"assignments", []string{"super.dat"}},
}

// SettingsParts are the parts of a server's settings that a backup of them
// holds and that can go back in place.
func (r *Restorer) SettingsParts(ctx context.Context, destID, snap string) ([]Part, error) {
	a, err := r.find(ctx, destID, snap)
	if err != nil {
		return nil, err
	}
	if _, src := tagged(a.snap); src != jobs.SettingsTag {
		return nil, refuse.Missing("That backup holds no settings that can be put back in place.")
	}
	out := []Part{}
	for _, p := range settingsParts {
		has := Part{Part: p.Part}
		for _, f := range p.Paths {
			f = path.Join(boot.Config, f)
			_, ok, err := r.node(ctx, a, f)
			if err != nil {
				return nil, err
			}
			if ok {
				has.Paths = append(has.Paths, f)
			}
		}
		if len(has.Paths) > 0 {
			out = append(out, has)
		}
	}
	return out, nil
}

// RestoreSettings queues putting a server's settings into a folder, or chosen
// files of an Unraid server's back on the boot device.
func (r *Restorer) RestoreSettings(ctx context.Context, in SettingsInput) (runner.Run, error) {
	return r.submit(r.settings(ctx, in))
}

func (r *Restorer) settings(ctx context.Context, in SettingsInput) (runner.Spec, work, error) {
	a, err := r.find(ctx, in.DestinationID, in.Snapshot)
	if err != nil {
		return runner.Spec{}, nil, err
	}
	backup, src := tagged(a.snap)
	kind := kindOf(src)
	switch {
	case kind != KindSettings && kind != KindSystem:
		return runner.Spec{}, nil, refuse.Missing("That backup holds no settings.")
	case (in.Folder == "") == (len(in.Paths) == 0):
		return runner.Spec{}, nil, refuse.Invalid("Choose a folder, or the files to put back where they were.")
	case in.Folder == "" && kind == KindSystem:
		return runner.Spec{}, nil, refuse.Conflict("They belong to a different system, so they can only be restored into a folder.")
	}
	info := runner.RestoreInfo{Items: []string{settingsLabel}, ItemKinds: []string{"settings"}, SnapshotTime: a.snap.Time.UTC(), Existing: KeepBoth}
	if kind == KindSystem {
		info.Items[0] = "Another system's settings"
	}
	sp := runner.Spec{
		Kind: runner.KindRestore, Trigger: runner.TriggerUser,
		JobID: backup, JobName: r.backupName(a.snap), DestinationID: a.d.ID, Restore: &info,
	}
	if in.Folder != "" {
		f := path.Clean(in.Folder)
		if err := r.folder(f); err != nil {
			return runner.Spec{}, nil, err
		}
		pt := part{target: f}
		if !in.Assignments {
			pt.excludes = []string{Assignments}
		}
		plan := []part{pt}
		if err := r.writable(plan); err != nil {
			return runner.Spec{}, nil, err
		}
		info.To = r.o.Folders.Label(f)
		return sp, func(ctx context.Context, h handle) error {
			if err := r.ready(h, plan); err != nil {
				return err
			}
			// They hold passwords and keys.
			if err := r.makeFor(h, f, true); err != nil {
				return err
			}
			if err := r.closed(ctx, a, f); err != nil {
				return r.halted(ctx, h, a, err)
			}
			err := r.putFiles(ctx, h, a, plan, KeepBoth, info.To)
			if serr := r.shut(f, a.snap.Paths); serr != nil {
				h.Log(serr.Error())
				return runner.End(runner.Failed, "Others may be able to read the settings in "+info.To+", as their permissions couldn't be set. Delete them once you are done.")
			}
			return err
		}, nil
	}

	ps, err := items(a.snap, in.Paths)
	if err != nil {
		return runner.Spec{}, nil, err
	}
	for _, p := range ps {
		if err := boot.Allowed(p); err != nil {
			return runner.Spec{}, nil, err
		}
		if _, ok, err := r.node(ctx, a, p); err != nil {
			return runner.Spec{}, nil, err
		} else if !ok {
			return runner.Spec{}, nil, refuse.Missing(p + " wasn't there on that date.")
		}
	}
	if !in.Assignments {
		ps = slices.DeleteFunc(ps, func(p string) bool { return p == Assignments })
	}
	if len(ps) == 0 {
		return runner.Spec{}, nil, refuse.Invalid("Say that the disk assignments are to be put back too, or choose other files.")
	}
	info.Items, info.ItemKinds, info.Existing = ps, make([]string, len(ps)), Replace
	for i := range ps {
		info.ItemKinds[i] = "settings"
	}
	return sp, func(ctx context.Context, h handle) error {
		n, err := r.toBoot(ctx, h, a, ps, in.Assignments)
		h.Update(func(x *runner.Run) { x.Restore.Files = int64(n) })
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			h.Log(err.Error())
			return runner.End(runner.Failed, "Not everything could be put back on the boot device; the log says what was.")
		}
		h.Log(fmt.Sprintf("Finished: %s put back. They take effect after a restart", plural(n, "file")))
		return nil
	}, nil
}

// toBoot puts paths back on the boot device by way of a folder of their own,
// as restic can't write to it safely, and counts the files.
func (r *Restorer) toBoot(ctx context.Context, h handle, a found, paths []string, assignments bool) (int, error) {
	if err := os.MkdirAll(r.o.Temp, 0o700); err != nil {
		return 0, err
	}
	tmp, err := os.MkdirTemp(r.o.Temp, "restore-")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	sum, err := r.o.Restic.Restore(ctx, a.repo, a.snap.ID, paths, tmp, restic.RestoreOptions{}, nil)
	if err != nil {
		for _, f := range sum.Failed {
			h.Log("Couldn't read " + f.Path + ": " + f.Message)
		}
		return 0, err
	}
	if !assignments {
		if err := os.RemoveAll(filepath.Join(tmp, Assignments)); err != nil {
			return 0, err
		}
	}
	n := 0
	err = r.o.Boot.Put(ctx, tmp, paths, func(p string) {
		n++
		h.Log("Put back " + p)
	})
	return n, err
}
