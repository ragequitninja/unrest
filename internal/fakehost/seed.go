package fakehost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/runner"
)

// serverID is the host of the server's backups.
const serverID = "tower-m3xe"

// nights is how far back the history goes.
const nights = 45

// keys are the recovery keys, by destination.
var keys = map[string]string{
	"usb-disk":      "7KQ2 M9XD 4WPR HT6C V3NB 8JYF Z5GA L2SE",
	"backblaze-b2":  "R4TN 6HZB Q8VK 3YWM D7PX F2CJ 9GSA U5LE",
	"office-server": "C9WY 5PJD X3NR K7TB 2FQH M6VG 8ZLS A4UE",
}

var (
	server = jobs.Backup{
		ID: "server-and-apps-k7qd", Name: "Server and apps", Settings: true, Folders: []string{},
		Exclude: []string{"/mnt/user/appdata/plex/Library/Application Support/Plex Media Server/Cache"}, DestinationID: "usb-disk",
		Apps:     chosen(),
		Schedule: jobs.Schedule{Frequency: jobs.Daily, Every: 1, Time: "03:00", Day: "sunday"}, Keep: recommended,
	}
	documents = jobs.Backup{
		ID: "documents-and-photos-m2xa", Name: "Documents and photos", Apps: []jobs.App{}, Exclude: []string{"*.tmp", ".Recycle.Bin", "nextcloud/data/nextcloud.log"}, DestinationID: "usb-disk",
		Folders:  []string{"/mnt/user/documents", "/mnt/user/nextcloud", "/mnt/user/photos"},
		Schedule: jobs.Schedule{Frequency: jobs.Daily, Every: 1, Time: "03:30", Day: "sunday"}, Keep: recommended,
	}
	films = jobs.Backup{
		ID: "films-and-music-t4ej", Name: "Films and music", Apps: []jobs.App{}, Exclude: []string{}, DestinationID: "usb-disk",
		Folders:  []string{"/mnt/user/media"},
		Schedule: jobs.Schedule{Frequency: jobs.Weekly, Every: 1, Time: "05:00", Day: "sunday"}, Keep: fewer,
	}
	machines = jobs.Backup{
		ID: "vm-disks-c5rw", Name: "VM disks", Folders: []string{}, Exclude: []string{}, DestinationID: "usb-disk",
		Apps:     []jobs.App{{ID: "vm:Home Assistant", Mode: jobs.ModeSnapshot}, {ID: "vm:Windows 11", Mode: jobs.ModeStop}},
		Schedule: jobs.Schedule{Frequency: jobs.Weekly, Every: 1, Time: "04:00", Day: "saturday"}, Keep: fewer,
	}
	backups = []jobs.Backup{server, documents, films, machines}

	offsite = jobs.Copy{
		ID: "usb-disk-to-backblaze-b2", FromID: "usb-disk", ToID: "backblaze-b2", BackupIDs: []string{server.ID, documents.ID},
		When: jobs.When{Mode: jobs.ModeAfter, Schedule: jobs.Schedule{Frequency: jobs.Daily, Every: 1, Time: "05:00", Day: "sunday"}},
		Keep: jobs.Keep{Preset: jobs.Same},
	}
	toOffice = jobs.Copy{
		ID: "usb-disk-to-office-server", FromID: "usb-disk", ToID: "office-server", BackupIDs: []string{server.ID},
		When: jobs.When{Mode: jobs.ModeSchedule, Schedule: jobs.Schedule{Frequency: jobs.Weekly, Every: 1, Time: "06:00", Day: "sunday"}},
		Keep: jobs.Keep{Preset: jobs.Custom, Weeks: 4, Months: 24},
	}
	recommended = jobs.Keep{Preset: jobs.Recommended, Days: 7, Weeks: 4, Months: 12}
	fewer       = jobs.Keep{Preset: jobs.Fewer, Days: 7, Weeks: 4, Months: 3}
	policy      = restic.Keep{Daily: 7, Weekly: 4, Monthly: 12}
)

// chosen are the apps backed up: all but the one that only downloads.
func chosen() []jobs.App {
	var out []jobs.App
	for _, a := range everything() {
		x := jobs.App{ID: a.id(), Mode: jobs.ModeStop}
		switch a.title() {
		case "qbittorrent":
			continue
		case "redis":
			x.Mode = jobs.ModeKeep
		case "forgejo":
			x.Commands = map[string]string{"forgejo-postgres": "pg_dump -U forgejo forgejo > /var/lib/postgresql/18/forgejo.sql"}
		}
		out = append(out, x)
	}
	return out
}

// seed gives a new server its destinations, backups and their history up to
// last night, unless it is empty.
func (h *Host) seed(ctx context.Context, conf *config.Store, repo *repository.Repository) error {
	if h.empty {
		return nil
	}
	if ds, err := conf.Read(config.Destinations, new([]any)); err != nil || ds {
		return err
	}
	now := time.Now()
	if err := h.seedDestinations(ctx, conf, repo, now); err != nil {
		return err
	}
	if err := seedJobs(conf, now); err != nil {
		return err
	}
	s := &seeder{h: h, ctx: ctx, now: now}
	ds, err := dest.New(dest.Options{
		Config: conf, Repo: repo, Secrets: filepath.Join(conf.Dir(), "secrets"), Restic: h.Restic, Feed: feed.New(), Files: h, Remote: h.Remote,
	})
	if err != nil {
		return err
	}
	if s.usb, err = ds.Repo("usb-disk"); err != nil {
		return err
	}
	if s.b2, err = ds.Repo("backblaze-b2"); err != nil {
		return err
	}
	if err := s.history(); err != nil {
		return err
	}
	if err := h.Restic.save(); err != nil {
		return err
	}
	return runner.Seed(ctx, repo, s.runs)
}

// destination is one as the settings keep it.
type destination struct {
	ID string `json:"id"`
	dest.Input
	HostKey  string     `json:"host_key,omitempty"`
	KeySaved *time.Time `json:"key_saved,omitempty"`

	secret  string
	figures dest.Figures
}

func (h *Host) seedDestinations(ctx context.Context, conf *config.Store, repo *repository.Repository, now time.Time) error {
	added, last := now.AddDate(0, -6, 0).UTC(), night(now, 0, 3).Add(30*time.Minute).UTC()
	check := &dest.Check{At: night(now, 12, 5).UTC(), Outcome: "ok", Percent: 5, Read: 1200 * mb}
	ds := []destination{
		{ID: "usb-disk", Input: dest.Input{Name: "USB disk", Kind: dest.Disk,
			Disk: &dest.DiskDetails{Place: usbDisk, Folder: "backups", Label: "WD Elements 14 TB", USB: true, FileSystem: "ext4"}},
			figures: dest.Figures{Stored: new(int64(10_340 * gb)), Held: 96, LastBackup: &last, LastCheck: check}},
		{ID: "backblaze-b2", secret: "K004-not-a-real-secret", Input: dest.Input{Name: "Backblaze B2", Kind: dest.S3,
			S3: &dest.S3Details{Provider: "b2", Address: "s3.eu-central-003.backblazeb2.com", Bucket: "tower-offsite", Folder: "unraid",
				AccessKeyID: "003f0a1b2c3d4e5", Connection: dest.ConnHTTPS}},
			figures: dest.Figures{Stored: new(int64(1_410 * gb)), Held: 52, HeldElsewhere: 2, LastBackup: &last, LastCheck: check, TidyDownload: new(int64(400 * mb))}},
		{ID: "office-server", HostKey: string(ssh.MarshalAuthorizedKey(h.Remote.Key)), Input: dest.Input{Name: "Office server", Kind: dest.SSH,
			SSH: &dest.SSHDetails{Host: office, Port: 22, User: "backup", Folder: "/srv/backups/tower", Fingerprint: ssh.FingerprintSHA256(h.Remote.Key)}},
			figures: dest.Figures{Free: new(int64(1_900 * gb))}},
	}
	for i := range ds {
		d := &ds[i]
		d.PackSize, d.Compression, d.KeySaved = 16, restic.CompressionAuto, &added
		dir := filepath.Join(conf.Dir(), "secrets", "destinations", d.ID)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "key"), []byte(keys[d.ID]+"\n"), 0o600); err != nil {
			return err
		}
		if d.secret != "" {
			if err := os.WriteFile(filepath.Join(dir, "s3_secret"), []byte(d.secret+"\n"), 0o600); err != nil {
				return err
			}
		}
		if err := repo.Q().SetDestination(ctx, db.SetDestinationParams{ID: d.ID, Figures: repository.JSON(d.figures)}); err != nil {
			return err
		}
	}
	return conf.Write(map[string]any{config.Destinations: ds})
}

func seedJobs(conf *config.Store, now time.Time) error {
	type backup struct {
		jobs.Backup
		Since time.Time `json:"since"`
	}
	var bs []backup
	var used []string
	for _, b := range backups {
		bs, used = append(bs, backup{b, now.UTC()}), append(used, b.ID)
	}
	return conf.Write(map[string]any{config.Backups: bs, config.Copies: []jobs.Copy{offsite, toOffice}, config.UsedIDs: used})
}

// night is hour o'clock, ago nights before the last one that is over.
func night(now time.Time, ago, hour int) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day()-ago, hour, 0, 0, 0, now.Location())
	if now.Hour() < 6 {
		return t.AddDate(0, 0, -1)
	}
	return t
}

// seeder makes the history: what the destinations hold, and the runs that
// put it there.
type seeder struct {
	h       *Host
	ctx     context.Context
	now     time.Time
	usb, b2 restic.Repo
	runs    []runner.Details
}

// source is what a step of a run reads.
type source struct {
	step  runner.Step
	tag   string
	paths []string
}

func sources(b jobs.Backup) []source {
	var out []source
	if b.Settings {
		out = append(out, source{runner.Step{Kind: runner.StepSettings, Name: "settings", Label: "This server's settings"}, jobs.SettingsTag, []string{"/boot", "/etc/libvirt/qemu"}})
	}
	for _, a := range everything() {
		if i := slices.IndexFunc(b.Apps, func(x jobs.App) bool { return x.ID == a.id() }); i >= 0 {
			out = append(out, source{runner.Step{Kind: runner.StepApp, Name: a.id(), Label: a.title(), Mode: b.Apps[i].Mode}, "app:" + a.id(), a.paths()})
		}
	}
	for _, g := range guests {
		if i := slices.IndexFunc(b.Apps, func(x jobs.App) bool { return x.ID == g.id() }); i >= 0 {
			out = append(out, source{runner.Step{Kind: runner.StepApp, Name: g.id(), Label: g.name, Mode: b.Apps[i].Mode}, g.id(), g.paths()})
		}
	}
	for _, f := range b.Folders {
		out = append(out, source{runner.Step{Kind: runner.StepFolder, Name: f, Label: filepath.Base(f)}, "folder:" + jobs.FolderKey(f), []string{f}})
	}
	return out
}

func (s *seeder) history() error {
	for _, r := range []restic.Repo{s.usb, s.b2} {
		if _, err := s.h.Restic.Fake.Init(s.ctx, r); err != nil {
			return err
		}
	}
	if err := s.attic(); err != nil {
		return err
	}
	for ago := 160; ago >= 0; ago-- {
		// Older than the runs, only the months' last backups are left.
		if ago >= nights && night(s.now, ago, 3).AddDate(0, 0, 1).Day() != 1 {
			continue
		}
		if err := s.night(ago); err != nil {
			return err
		}
	}
	for _, r := range []restic.Repo{s.usb, s.b2} {
		if err := s.forget(r); err != nil {
			return err
		}
	}
	return nil
}

func (s *seeder) forget(r restic.Repo) error {
	all, err := s.h.Restic.Snapshots(s.ctx, r, nil)
	if err != nil {
		return err
	}
	sets := map[string][]restic.Snapshot{}
	for _, x := range all {
		k := strings.Join(x.Tags, ",")
		sets[k] = append(sets[k], x)
	}
	var ids []string
	for _, set := range sets {
		g, err := restic.Policy(set, policy, s.now)
		if err != nil {
			return err
		}
		for _, x := range g.Remove {
			ids = append(ids, x.ID)
		}
	}
	return s.h.Restic.Fake.ForgetSnapshots(s.ctx, r, ids)
}

// attic is another server, which isn't an Unraid one, whose backups are at
// Backblaze B2 too.
func (s *seeder) attic() error {
	for tag, p := range map[string]string{"folder:" + jobs.FolderKey("/mnt/user/media"): "/mnt/user/media", jobs.SystemTag: "/mnt/user/documents/House"} {
		_, err := s.h.Restic.Fake.Backup(s.ctx, s.b2, []string{p}, restic.BackupOptions{
			Tags: []string{jobs.BackupTag("nightly-b2hd"), tag}, Host: "attic", Time: night(s.now, 30, 1),
		}, nil)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *seeder) night(ago int) error {
	for _, b := range backups {
		at, err := time.ParseInLocation("15:04", b.Schedule.Time, s.now.Location())
		if err != nil {
			return err
		}
		start := night(s.now, ago, at.Hour()).Add(time.Duration(at.Minute()) * time.Minute)
		if b.Schedule.Frequency == jobs.Weekly && strings.ToLower(start.Weekday().String()) != b.Schedule.Day {
			continue
		}
		if err := s.backup(b, start, ago); err != nil {
			return err
		}
	}
	if at := night(s.now, ago, 6); ago < nights && at.Weekday() == time.Sunday {
		s.toOffice(at)
	}
	if ago >= nights {
		return nil
	}
	switch {
	case ago%30 == 12:
		for i, d := range []string{"usb-disk", "backblaze-b2"} {
			s.add(runner.Run{Kind: runner.KindCheck, DestinationID: d, Percent: 5, Read: 1200 * mb},
				night(s.now, ago, 8).Add(time.Duration(i*20)*time.Minute), 14*time.Minute, "Reading back 5%", "Everything read back matches")
		}
	case ago%7 == 3:
		s.add(runner.Run{Kind: runner.KindTidy, DestinationID: "usb-disk", Removed: 12, Freed: 310 * mb},
			night(s.now, ago, 7), 6*time.Minute, "12 expired backups removed: 310 MB freed")
		s.add(runner.Run{Kind: runner.KindTidy, DestinationID: "backblaze-b2", Removed: 12, Freed: 180 * mb, Unused: 45 * mb},
			night(s.now, ago, 7).Add(10*time.Minute), 2*time.Minute, "12 expired backups removed without downloading: 180 MB freed, 45 MB left unused")
	case ago == 9:
		s.add(runner.Run{Kind: runner.KindRestore, Trigger: runner.TriggerUser, DestinationID: "usb-disk",
			JobID: documents.ID, JobName: documents.Name, Restore: &runner.RestoreInfo{
				Items: []string{"documents › Letters › Reference for Kim.odt"}, ItemKinds: []string{"file"},
				SnapshotTime: night(s.now, ago+1, 4).UTC(), Existing: "keep_both", Files: 1, Size: 412_000, Renamed: 1,
			}}, night(s.now, ago, 19), 4*time.Second, "Finished: 1 file put back")
	}
	return nil
}

func (s *seeder) backup(b jobs.Backup, at time.Time, ago int) error {
	x := runner.Run{Kind: runner.KindBackup, JobID: b.ID, JobName: b.Name, DestinationID: b.DestinationID}
	took := time.Duration(6+ago%5) * time.Minute
	log := []string{"Started " + b.Name + ", to USB disk"}
	for i, src := range sources(b) {
		_, err := s.h.Restic.Fake.Backup(s.ctx, s.usb, src.paths, restic.BackupOptions{Tags: []string{jobs.BackupTag(b.ID), src.tag}, Host: serverID, Time: at}, nil)
		if err != nil {
			return err
		}
		st := src.step
		start := at.Add(took * time.Duration(i) / 5)
		st.State, st.At = runner.Done, &start
		st.FilesNew, st.FilesChanged, st.Added = int64(ago+i)%4, int64(ago*3+i)%7, int64(1+(ago*7+i*13)%60)*mb
		x.FilesNew += st.FilesNew
		x.FilesChanged += st.FilesChanged
		x.Added += st.Added
		x.Steps = append(x.Steps, st)
		log = append(log, fmt.Sprintf("%s: %d MB new", st.Label, st.Added/mb))
	}
	carried, own := slices.Contains(offsite.BackupIDs, b.ID), restic.CopyOptions{Tags: []string{jobs.BackupTag(b.ID)}}
	if ago >= nights {
		if carried {
			_, err := s.h.Restic.Fake.Copy(s.ctx, s.usb, s.b2, own, nil)
			return err
		}
		return nil
	}
	var unread []runner.UnreadableFile
	if b.ID == documents.ID && ago == 4 {
		x.State, x.Unreadable, x.Detail = runner.Warnings, 2, "2 files couldn't be read."
		x.Steps[0].State, x.Steps[0].Detail = runner.Warnings, x.Detail
		for _, name := range []string{"Budget 2026.xlsx", "Passport scans.pdf"} {
			unread = append(unread, runner.UnreadableFile{Path: "/mnt/user/documents/" + name, Label: "documents › " + name, Reason: "Permission denied"})
			log = append(log, "Couldn't read documents › "+name)
		}
	}
	files := "files"
	if x.FilesChanged == 1 {
		files = "file"
	}
	d := s.add(x, at, took, append(log, fmt.Sprintf("Finished: %d %s changed, %d MB new", x.FilesChanged, files, x.Added/mb))...)
	d.UnreadableFiles = unread
	if !carried {
		return nil
	}
	copied, err := s.h.Restic.Fake.Copy(s.ctx, s.usb, s.b2, own, nil)
	if err != nil {
		return err
	}
	s.add(runner.Run{Kind: runner.KindCopy, Trigger: runner.TriggerAfter, JobID: offsite.ID, DestinationID: offsite.ToID, FromID: offsite.FromID,
		Carried: []string{b.Name}, Copied: min(len(copied), 1), Sent: x.Added,
		Steps: []runner.Step{{Kind: runner.StepBackup, Name: b.ID, Label: b.Name, State: runner.Done}},
	}, at.Add(took), took*2, fmt.Sprintf("Finished: 1 backup copied, %d MB sent", x.Added/mb))
	return nil
}

func (s *seeder) toOffice(at time.Time) {
	why := "Couldn't connect to Office server: there's no answer from " + office + "."
	s.add(runner.Run{Kind: runner.KindCopy, State: runner.Failed, JobID: toOffice.ID, DestinationID: toOffice.ToID, FromID: toOffice.FromID, Detail: why,
		Carried: []string{server.Name}, Steps: []runner.Step{{Kind: runner.StepBackup, Name: server.ID, Label: server.Name, State: runner.Failed, Detail: why}},
	}, at, 40*time.Second, "ssh: connect to host "+office+" port 22: No route to host")
}

// add ends x's run took after at, with log.
func (s *seeder) add(x runner.Run, at time.Time, took time.Duration, log ...string) *runner.Details {
	names := map[string]string{"usb-disk": "USB disk", "backblaze-b2": "Backblaze B2", "office-server": "Office server"}
	started, finished := at.UTC(), at.Add(took).UTC()
	x.ID = fmt.Sprintf("%s-%d", x.Kind, len(s.runs)+1)
	x.Queued, x.Started, x.Finished = started, &started, &finished
	x.DestinationName, x.FromName = names[x.DestinationID], names[x.FromID]
	if x.State == "" {
		x.State = runner.Done
	}
	if x.Trigger == "" {
		x.Trigger = runner.TriggerSchedule
	}
	d := runner.Details{Run: x}
	for i, l := range log {
		d.Log = append(d.Log, runner.LogLine{At: started.Add(took * time.Duration(i) / time.Duration(len(log))), Text: l})
	}
	s.runs = append(s.runs, d)
	return &s.runs[len(s.runs)-1]
}
