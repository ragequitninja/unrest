package health

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/vms"
)

// Attention is the contract's Attention.
type Attention struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Tone       string    `json:"tone"`
	Title      string    `json:"title"`
	Text       string    `json:"text"`
	Since      time.Time `json:"since"`
	Subject    Subject   `json:"subject"`
	Actions    []string  `json:"actions"`
	RunID      string    `json:"run_id,omitempty"`
	CopyID     string    `json:"copy_id,omitempty"`
	RepairFrom string    `json:"repair_from,omitempty"`
}

// Subject is the contract's Subject.
type Subject struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

const (
	toneFailed    = "failed"
	toneAttention = "attention"
)

// item is what needs attention, with the headline it gives when it is the
// worst.
type item struct {
	Attention
	head headline
	// quiet items are shown and not raised, and brief ones shown only once
	// they last.
	quiet, brief bool
}

type headline struct{ title, text string }

// items are what needs the owner, worst first. covered keeps a backup or
// copy named by one item out of the later ones.
func (l *look) items() []item {
	if l.lost != "" {
		return []item{l.settingsLost()}
	}
	if !l.up() {
		// The history that the others come from isn't there.
		return append(l.down(), l.keysUploaded(nil)...)
	}
	covered := map[string]bool{}
	var out []item
	for _, f := range []func(map[string]bool) []item{
		l.halfRestored, l.pausedTooLong, l.unreachable, l.failed, l.damaged, l.upkeep, l.overdue, l.notStarted, l.stuck, l.away, l.sourceAway, l.unreadable, l.warned, l.keysUploaded,
	} {
		out = append(out, f(covered)...)
	}
	return out
}

func (l *look) settingsLost() item {
	title := "The settings can't be read"
	text := "Nothing is backed up until they can, and nothing is written over them: " + l.lost + ". Put a good copy of the file, such as one from a backup of the boot device, in " + boot.Own +
		" and all goes on by itself. To set up anew instead, copy that folder somewhere safe, for the recovery keys in it, then delete only config.json, config.json.damaged and secrets from it and restart the server."
	if strings.Contains(l.lost, "newer release") {
		text = "Nothing is backed up until they can: " + l.lost + ". Update the plugin, and all goes on by itself."
	}
	return item{
		Attention: Attention{
			ID: "backup.settings", Kind: "settings_unreadable", Tone: toneFailed, Title: title, Text: text,
			Subject: Subject{Kind: "settings"}, Actions: []string{},
		},
		head: headline{title: title, text: "Nothing is backed up until they can. What needs attention says what to do."},
	}
}

// down is the array stopped, or the data folder's pool missing.
func (l *look) down() []item {
	if l.data.State == DataMissing {
		title := "The history of runs isn't there"
		text := "Nothing is backed up until it is. Its folder is " + l.data.Path + ", on a pool or in a share that is gone. Bring that back, or choose another data folder in Settings."
		if l.data.Path == "" {
			title = "There is no place for the history of runs"
			text = "Nothing is backed up until there is one. Choose a data folder in Settings."
		}
		return []item{{
			Attention: Attention{
				ID: "backup.data", Kind: "data_folder", Tone: toneFailed, Title: title, Text: text,
				Subject: Subject{Kind: "settings"}, Actions: []string{"open_settings", "open_main"},
			},
			head: headline{title: title, text: text},
		}}
	}
	title, text := "The array is stopped", "Backups and copies run once it is started."
	return []item{{
		Attention: Attention{
			ID: "backup.array", Kind: "array_stopped", Tone: toneAttention, Title: title, Text: text,
			Subject: Subject{Kind: "array"}, Actions: []string{"open_main"},
		},
		head: headline{title: title, text: text}, quiet: true,
	}}
}

// notStarted is an app that was stopped for a run and isn't running since.
func (l *look) notStarted(map[string]bool) []item {
	if l.running() != nil {
		return nil
	}
	var out []item
	page := func(id string) (name, action string) {
		if vms.Is(id) {
			return "VMs", "open_vms"
		}
		return "Docker", "open_docker"
	}
	add := func(id, why string) {
		_, action := page(id)
		title := l.apps.Title(id) + " wasn't started again"
		text := "It was stopped for a backup or a restore" + why
		out = append(out, item{
			Attention: Attention{
				ID: "backup.app:" + id, Kind: "app_not_started", Tone: toneFailed, Title: title, Text: text,
				Subject: Subject{Kind: "app", ID: id}, Actions: []string{action},
			},
			head: headline{title: title, text: text}, brief: true,
		})
	}
	left := l.apps.Left()
	for _, id := range left {
		add(id, ". "+l.apps.Why(id))
	}
	for _, id := range l.runs.Forgotten() {
		if !slices.Contains(left, id) {
			name, _ := page(id)
			add(id, ", and the server was restarted before it was started again. Start it on the "+name+" page.")
		}
	}
	return out
}

// stuck is a virtual machine that still writes beside its disk after a backup.
func (l *look) stuck(map[string]bool) []item {
	var out []item
	why := l.apps.Stuck()
	for _, id := range slices.Sorted(maps.Keys(why)) {
		title := l.apps.Title(id) + " still runs on a backup's snapshot"
		out = append(out, item{
			Attention: Attention{
				ID: "backup.snapshot:" + id, Kind: "snapshot_left", Tone: toneFailed, Title: title, Text: why[id],
				Subject: Subject{Kind: "app", ID: id}, Actions: []string{"open_vms"},
			},
			head: headline{title: title, text: firstSentence(why[id])}, brief: true,
		})
	}
	return out
}

// keysUploaded is Unraid Connect's copy of the boot device holding the
// recovery keys.
func (l *look) keysUploaded(map[string]bool) []item {
	if !l.uploaded {
		return nil
	}
	title := "Your recovery keys are in Unraid Connect's flash backup"
	text := "That copy of the boot device isn't encrypted, so whoever can read it can open your backups. Deactivate the flash backup in Unraid Connect's settings, delete what it uploaded, and activate it again: it leaves the keys out from then on."
	return []item{{
		Attention: Attention{
			ID: "backup.keys", Kind: "keys_uploaded", Tone: toneAttention, Title: title, Text: text,
			Subject: Subject{Kind: "settings"}, Actions: []string{},
		},
		head: headline{title: title, text: firstSentence(text)},
	}}
}

// halfRestored is an app whose restore was cut short, or whose container was
// lost to it.
func (l *look) halfRestored(map[string]bool) []item {
	var out []item
	for _, u := range l.rest.Half() {
		title, text := u.Title+" is half restored", "Its restore was cut short "+l.at(u.At)+". "+l.rest.Advice(u)
		actions := []string{}
		if u.Back {
			title, text, actions = u.Title+"'s container wasn't made again", l.rest.Advice(u), []string{"open_docker"}
		}
		out = append(out, item{
			Attention: Attention{
				ID: "backup.restore:" + u.App, Kind: "run_failed", Tone: toneFailed, Title: title, Text: text,
				Since: u.At, Subject: Subject{Kind: "app", ID: u.App}, Actions: actions, RunID: u.RunID,
			},
			head: headline{title: title, text: text},
		})
	}
	return out
}

// pausedTooLong is backups paused for longer than the owner asked to be
// told after.
func (l *look) pausedTooLong(map[string]bool) []item {
	if l.paused.IsZero() {
		return nil
	}
	last := l.lastBackup()
	from := l.paused
	if last.After(from) {
		from = last
	}
	warn := time.Duration(l.set.WarnDays) * 24 * time.Hour
	if l.now.Sub(from) < warn {
		return nil
	}
	text := "Paused on " + l.dateLong(l.paused) + ". "
	if last.After(l.paused) {
		text += "The last backup was " + l.lastRan(last) + ", and warnings start after " + warnWords(l.set.WarnDays) + "."
	} else {
		text += "Nothing has been backed up or copied since, and warnings start after " + warnWords(l.set.WarnDays) + "."
	}
	since := last
	if since.IsZero() {
		since = l.paused
	}
	head := headline{
		title: "Nothing backed up for " + plural(int(l.now.Sub(since).Hours()/24), "day", "days"),
		text:  "All backups and copies were paused on " + l.dateLong(l.paused) + ", in Settings.",
	}
	switch then := (clock{now: l.paused, loc: l.loc}); {
	case last.IsZero():
	case last.Before(l.paused) && then.night(last):
		head.text += " The last ones are from that night."
	case last.Before(l.paused):
		head.text += " The last ones are from " + l.dateLong(last) + "."
	default:
		head.text += " The last backup was " + l.lastRan(last) + "."
	}
	return []item{{
		Attention: Attention{
			ID: "backup.nothing", Kind: "nothing_backed_up", Tone: toneFailed, Title: "Backups are paused", Text: text,
			Since: from.Add(warn), Subject: Subject{Kind: "settings"}, Actions: []string{"resume", "backup_now"},
		},
		head: head,
	}}
}

// unreachable is a destination that refuses this server, or has changed,
// until the owner does something: its backups fail and its copies wait.
func (l *look) unreachable(covered map[string]bool) []item {
	var out []item
	for _, d := range l.confirmed() {
		if d.State != dest.Unreachable || !dest.Lasting(d.Problem) {
			continue
		}
		var behind *jobs.CopyView
		for i, c := range l.copies {
			if (c.ToID == d.ID || c.FromID == d.ID) && c.State == "behind" {
				covered["copy:"+c.ID] = true
				if behind == nil {
					behind = &l.copies[i]
				}
			}
		}
		own := l.backupsTo(d.ID)
		for _, b := range own {
			covered["backup:"+b.ID] = true
		}
		since := l.troubleSince(d.ID)
		refused, ok := strings.CutSuffix(d.Problem, " was refused")
		title := "Can't connect to " + d.Name
		lead := capital(d.Problem) + "."
		headLead := d.Name + " can't be reached " + l.since(since) + ": " + d.Problem + "."
		if ok {
			title = d.Name + " refused " + refused
			lead = refusedWhy(d, refused)
			headLead = d.Name + " has refused " + refused + " " + l.since(since) + "."
		}
		var parts []string
		var it item
		head := headline{title: title, text: headLead}
		if behind != nil {
			from, to := l.destName(behind.FromID), l.destName(behind.ToID)
			it.CopyID = behind.ID
			head.title = to + " is behind " + from
			if behind.Waiting > 0 {
				head.title = to + " is " + plural(behind.Waiting, "backup", "backups") + " behind " + from
			}
			if behind.ToID == d.ID {
				carried := l.backupNames(behind.Carries)
				waits, verb := "Backups", " wait on "
				if behind.Waiting > 0 {
					waits = plural(behind.Waiting, "backup", "backups")
				}
				if behind.Waiting == 1 {
					verb = " waits on "
				}
				parts = append(parts, waits+" of "+listWords(carried)+verb+the(from)+" to be copied there")
				if len(carried) == 1 {
					b, _ := l.backup(behind.Carries[0])
					head.text += " " + carried[0] + " is backed up to " + the(from) + " " + scheduleWord(b.Schedule) + " as usual; its copies wait."
				} else if len(carried) > 1 {
					head.text += " " + listWords(carried) + " are backed up to " + the(from) + " as usual; their copies wait."
				}
			} else {
				parts = append(parts, "the copy to "+to+" waits")
			}
		}
		if len(own) > 0 {
			parts = append(parts, listWords(names(own))+" can't back up")
			for _, b := range own {
				if r, ok := l.lastGood(b.ID); ok {
					head.text += " " + b.Name + " hasn't backed up " + l.since(when(r)) + "."
				} else {
					head.text += " " + b.Name + " hasn't backed up yet."
				}
			}
		}
		text := lead
		if len(parts) > 0 {
			text += " " + capital(strings.Join(parts, ", and ")) + "."
		}
		actions := []string{"update_key"}
		if behind != nil {
			actions = append(actions, "show_copy")
			if behind.ToID == d.ID {
				text += " Nothing on " + the(l.destName(behind.FromID)) + " is affected."
			}
		}
		it.Attention = Attention{
			ID: "backup.unreachable:" + d.ID, Kind: "destination_unreachable", Tone: toneFailed, Title: title, Text: text,
			Since: since, Subject: Subject{Kind: "destination", ID: d.ID}, Actions: actions, CopyID: it.CopyID,
		}
		it.head = head
		out = append(out, it)
	}
	return out
}

// refusedWhy says why a destination may refuse what it refused.
func refusedWhy(d dest.Destination, what string) string {
	switch {
	case d.Kind == dest.S3 && what == "the access key":
		if acct := accounts[d.S3.Provider]; acct != "" {
			return "The key may have been deleted or changed in your " + acct + " account."
		}
		return "The key may have been deleted or changed where it was made."
	case d.Kind == dest.SSH:
		return "This server's key may have been taken off that server."
	}
	return capital(what) + " was refused."
}

// accounts are the providers' names for the owner's account.
var accounts = map[string]string{"aws": "AWS", "b2": "Backblaze", "wasabi": "Wasabi", "r2": "Cloudflare"}

// failed is a backup whose last run failed, and a copy that is behind,
// that no destination's item explains.
func (l *look) failed(covered map[string]bool) []item {
	var out []item
	for _, b := range l.runnable() {
		if covered["backup:"+b.ID] {
			continue
		}
		r, ok := l.lastFinished(b.ID)
		if !ok || r.State != runner.Failed {
			continue
		}
		covered["backup:"+b.ID] = true
		title, text := b.Name+" failed", sentence(r.Detail)
		head := headline{title: b.Name + " failed " + l.lastRan(when(r)), text: text}
		if why, ok := reachWhy(r); ok {
			title = b.Name + " couldn't reach " + r.DestinationName
			text = capital(l.at(when(r))) + " " + why + "."
			head.text = "It couldn't reach " + r.DestinationName + " " + l.at(when(r)) + ": " + why + " then."
		}
		if b.NextRun != nil && l.paused.IsZero() {
			text += " It is tried again " + l.next(*b.NextRun) + ", or you can try now."
		} else {
			text += " You can try again now."
		}
		if fine := l.fine(b.ID); len(fine) == 1 {
			head.text += " " + fine[0] + " is fine."
		} else if len(fine) > 1 {
			head.text += " " + listWords(fine) + " are fine."
		}
		out = append(out, item{
			Attention: Attention{
				ID: "backup.failed:" + b.ID, Kind: "run_failed", Tone: toneFailed, Title: title, Text: text,
				Since: when(r), Subject: Subject{Kind: "backup", ID: b.ID}, Actions: []string{"retry", "show_run"}, RunID: r.ID,
			},
			head: head,
		})
	}
	for _, c := range l.copies {
		if c.State != "behind" || covered["copy:"+c.ID] {
			continue
		}
		covered["copy:"+c.ID] = true
		title := l.destName(c.ToID) + " is behind " + l.destName(c.FromID)
		if c.Waiting > 0 {
			title = l.destName(c.ToID) + " is " + plural(c.Waiting, "backup", "backups") + " behind " + l.destName(c.FromID)
		}
		text := sentence(c.Problem)
		if text == "" {
			text = "Its last copy failed; Activity says why."
		}
		out = append(out, item{
			Attention: Attention{
				ID: "backup.copy:" + c.ID, Kind: "run_failed", Tone: toneFailed, Title: title, Text: text,
				Since: l.troubleSince(c.ToID), Subject: Subject{Kind: "copy", ID: c.ID}, Actions: []string{"retry", "show_copy"},
			},
			head: headline{title: title, text: text},
		})
	}
	return out
}

// reachWhy is why a run couldn't reach its destination, as the runner
// says it: "Couldn't connect to Backblaze B2: why."
func reachWhy(r runner.Run) (string, bool) {
	why, ok := strings.CutPrefix(r.Detail, "Couldn't connect to "+r.DestinationName+": ")
	if !ok {
		return "", false
	}
	if i := strings.Index(why, ". "); i >= 0 {
		why = why[:i]
	}
	return strings.TrimSuffix(why, "."), true
}

// damaged is a destination whose last check found damage.
func (l *look) damaged(map[string]bool) []item {
	var out []item
	for _, d := range l.confirmed() {
		c := d.LastCheck
		if c == nil || c.Outcome != "damage" {
			continue
		}
		pieces := plural(c.Damaged, "piece didn't", "pieces didn't")
		read := fmt.Sprintf("%d%% of it", c.Percent)
		if c.Percent == 100 {
			read = "all of it"
		}
		text := capital(l.whose(c.At)) + " check read back " + read + ", and " + pieces + " match what was written."
		run, found := l.lastCheckRun(d.ID)
		if strings.HasPrefix(run.Detail, runner.BeforeWords) {
			text = capital(strings.Replace(pieces, "didn't", "that didn't", 1)) + " match what was written " + map[bool]string{true: "isn't", false: "aren't"}[c.Damaged == 1] + " repaired yet."
		}
		var headText []string
		var files []runner.DamagedFile
		empty := 0
		if found {
			if det, err := l.runs.Details(run.ID); err == nil {
				files, empty = det.DamagedFiles, det.RepairEmpty
			}
		}
		latest := ""
		if len(files) > 0 {
			var names []string
			copies := 0
			for _, f := range files {
				if !slices.Contains(names, f.BackupName) {
					names = append(names, f.BackupName)
				}
				copies = max(copies, f.Count)
			}
			uses := " use them"
			if len(files) == 1 {
				uses = " uses them"
			}
			s := plural(len(files), "file", "files") + " in " + plural(copies, "older copy", "older copies") + " of " + listWords(names) + uses
			if len(names) == 1 {
				latest = l.unhurt(names[0], files)
				if latest != "" {
					s += "; " + latest + " doesn't"
				}
			}
			text += " " + s + "."
			headText = append(headText, "It affects "+plural(len(files), "file", "files")+" in older copies of "+listWords(names)+".")
		}
		from := l.runs.RepairFrom(d.ID)
		switch {
		case latest != "" && from != "":
			headText = append(headText, capital(latest)+" backups are fine, and "+the(l.destName(from))+" has the originals.")
		case latest != "":
			headText = append(headText, capital(latest)+" backups are fine.")
		case from != "":
			headText = append(headText, capital(the(l.destName(from)))+" has the originals.")
		}
		if len(headText) == 0 {
			headText = append(headText, capital(pieces)+" match what was written.")
		}
		var actions []string
		if from != "" {
			text += " " + capital(the(l.destName(from))) + " has the originals, so " + d.Name + " can be repaired from it."
			actions = append(actions, "repair")
		}
		if empty > 0 {
			text += " Its last repair stopped, as it would remove " + plural(empty, "backup", "backups") + " nothing can be read of."
		}
		it := Attention{
			ID: "backup.damage:" + d.ID, Kind: "damage_found", Tone: toneFailed, Title: "Damage found on " + d.Name, Text: text,
			Since: c.At, Subject: Subject{Kind: "destination", ID: d.ID}, RepairFrom: from,
		}
		if found {
			it.RunID = run.ID
			actions = append(actions, "show_files")
		}
		it.Actions = actions
		out = append(out, item{Attention: it, head: headline{title: "A check found damage on " + d.Name, text: strings.Join(headText, " ")}})
	}
	return out
}

// unhurt is the newest backup of the backup called name, as "last night's",
// when none of files is in it; "" otherwise.
func (l *look) unhurt(name string, files []runner.DamagedFile) string {
	i := slices.IndexFunc(l.backups, func(b jobs.BackupView) bool { return b.Name == name })
	if i < 0 {
		return ""
	}
	r, ok := l.lastGood(l.backups[i].ID)
	if !ok {
		return ""
	}
	for _, f := range files {
		if f.Last != nil && !f.Last.Before(when(r)) {
			return ""
		}
	}
	return l.whose(when(r))
}

// overdue is a backup that hasn't backed up for longer than the owner
// asked to be told after, and that nothing else explains.
func (l *look) overdue(covered map[string]bool) []item {
	if !l.paused.IsZero() {
		return nil
	}
	warn := time.Duration(l.set.WarnDays) * 24 * time.Hour
	var out []item
	for _, b := range l.runnable() {
		wait, waits := l.waiting(b.ID)
		// One that waits for its destination has the item of that.
		if covered["backup:"+b.ID] || waits && len(wait.WaitsFor) == 0 {
			continue
		}
		last := b.Since
		r, ran := l.lastGood(b.ID)
		if ran {
			last = when(r)
		}
		// Counted from the run its schedule missed, so a weekly backup
		// isn't late after three days.
		due := b.Schedule.Next(last, l.loc)
		if l.now.Sub(due) < warn {
			continue
		}
		covered["backup:"+b.ID] = true
		title := b.Name + " hasn't backed up for " + plural(int(l.now.Sub(last).Hours()/24), "day", "days")
		text := "Its last backup was " + l.lastRan(last) + ", and warnings start after " + warnWords(l.set.WarnDays) + "."
		if !ran {
			title = b.Name + " has never backed up"
			text = "It was set up on " + l.dateLong(last) + ", and warnings start after " + warnWords(l.set.WarnDays) + "."
		}
		actions := []string{"retry"}
		if waits {
			text += " It waits: " + diskOf(wait.WaitsFor) + " isn't mounted."
			actions = []string{"open_main", "retry"}
		}
		out = append(out, item{
			Attention: Attention{
				ID: "backup.nothing:" + b.ID, Kind: "nothing_backed_up", Tone: toneFailed, Title: title, Text: text,
				Since: due.Add(warn), Subject: Subject{Kind: "backup", ID: b.ID}, Actions: actions,
			},
			head: headline{title: title, text: text},
		})
	}
	return out
}

// diskOf: "the disk of Photos".
func diskOf(parts []string) string { return "the disk of " + listWords(parts) }

// sourceAway is a backup that waits, or has left some out, because a disk it
// reads isn't mounted.
func (l *look) sourceAway(covered map[string]bool) []item {
	var out []item
	for _, b := range l.runnable() {
		r, ok := l.waiting(b.ID)
		if !ok || len(r.WaitsFor) == 0 || covered["backup:"+b.ID] {
			continue
		}
		title := capital(diskOf(r.WaitsFor)) + " isn't mounted"
		text := b.Name + " waits for it."
		if last, ok := l.lastFinished(b.ID); ok && strings.Contains(last.Detail, runner.WaitWords(r.WaitsFor, r.Detail)) {
			text = b.Name + " backed up the rest " + l.lastRan(when(last)) + "."
		} else if last, ok := l.lastGood(b.ID); ok {
			text += " Its last backup was " + l.lastRan(when(last)) + "."
		}
		text += " Mount it, and it is backed up then."
		out = append(out, item{
			Attention: Attention{
				ID: "backup.source:" + b.ID, Kind: "source_away", Tone: toneAttention, Title: title, Text: text,
				Since: r.Queued, Subject: Subject{Kind: "backup", ID: b.ID}, Actions: []string{"open_main", "retry"},
			},
			head: headline{title: title, text: text},
		})
	}
	return out
}

// upkeep is a destination whose last check or tidy-up couldn't finish. One that
// only couldn't connect is told of when the next can't either.
func (l *look) upkeep(map[string]bool) []item {
	type of struct{ dest, kind string }
	runs := map[of][]runner.Run{}
	for _, d := range l.confirmed() {
		if d.State != dest.Unreachable || !dest.Lasting(d.Problem) {
			runs[of{d.ID, runner.KindCheck}], runs[of{d.ID, runner.KindTidy}] = nil, nil
		}
	}
	known := func(rs []runner.Run) bool { return len(rs) > 1 || len(rs) == 1 && rs[0].State != runner.Failed }
	l.history(runner.Query{Kind: "upkeep"}, func(r runner.Run) bool {
		k := of{r.DestinationID, r.Kind}
		if rs, ok := runs[k]; ok && r.Finished != nil && r.State != runner.Stopped && !known(rs) {
			runs[k] = append(rs, r)
		}
		for _, rs := range runs {
			if !known(rs) {
				return true
			}
		}
		return false
	})
	var out []item
	for _, d := range l.confirmed() {
		for _, kind := range []string{runner.KindCheck, runner.KindTidy} {
			rs := runs[of{d.ID, kind}]
			if len(rs) == 0 || rs[0].State != runner.Failed || rs[0].Damaged > 0 {
				continue
			}
			if strings.HasPrefix(rs[0].Detail, "Couldn't connect") && (len(rs) < 2 || rs[1].State != runner.Failed) {
				continue
			}
			title, after := "Checking "+d.Name+" failed", " Until a check finishes, damage there isn't found."
			if kind == runner.KindTidy {
				title, after = "Pruning "+d.Name+" failed", " Until one finishes, expired backups go on taking up room."
			}
			text := sentence(rs[0].Detail) + after
			out = append(out, item{
				Attention: Attention{
					ID: "backup." + kind + ":" + d.ID, Kind: "run_failed", Tone: toneAttention, Title: title, Text: text,
					Since: when(rs[0]), Subject: Subject{Kind: "destination", ID: d.ID}, Actions: []string{"show_run"}, RunID: rs[0].ID,
				},
				head: headline{title: title + " " + l.lastRan(when(rs[0])), text: text},
			})
		}
	}
	return out
}

// away is a disk or a pool that isn't mounted while runs wait for it.
func (l *look) away(map[string]bool) []item {
	var out []item
	for _, d := range l.confirmed() {
		if d.State != dest.Away {
			continue
		}
		var backups, copies []runner.Run
		for _, r := range l.live {
			if r.State != runner.Waiting || r.DestinationID != d.ID && r.FromID != d.ID {
				continue
			}
			switch r.Kind {
			case runner.KindCopy:
				copies = append(copies, r)
			case runner.KindBackup:
				backups = append(backups, r)
			}
		}
		if len(backups)+len(copies) == 0 {
			continue
		}
		name := capital(the(d.Name)) + " isn't mounted"
		var text []string
		if d.LastSeen != nil {
			text = append(text, "Last seen "+l.dayAt(*d.LastSeen)+".")
		}
		owner := "its"
		if len(backups) > 1 {
			owner = "their"
		}
		var names []string
		for _, r := range backups {
			names = append(names, r.JobName)
		}
		switch {
		case len(backups) == 1:
			s := names[0] + " backs up to it, so " + l.whose(backups[0].Queued) + " backup waits"
			text = append(text, s+l.andCopies(d.ID, copies, owner)+".")
		case len(backups) > 1:
			s := listWords(names) + " back up to it, so " + l.whose(backups[0].Queued) + " backups wait"
			text = append(text, s+l.andCopies(d.ID, copies, owner)+".")
		default:
			verb := " waits for it."
			if len(copies) > 1 {
				verb = " wait for it."
			}
			text = append(text, capital(l.copyWords(d.ID, copies, "the"))+verb)
		}
		run := map[int]string{1: "it runs", 2: "both run"}[len(backups)+len(copies)]
		if run == "" {
			run = "they all run"
		}
		mount := "Mount it"
		if d.Disk != nil && d.Disk.USB {
			mount = "Plug it in and mount it"
		}
		text = append(text, mount+", and "+run+".")
		var later []string
		for _, b := range l.backupsTo(d.ID) {
			if !slices.ContainsFunc(backups, func(r runner.Run) bool { return r.JobID == b.ID }) {
				later = append(later, b.Name)
			}
		}
		if len(later) == 1 {
			text = append(text, later[0]+" waits for it too.")
		} else if len(later) > 1 {
			text = append(text, listWords(later)+" wait for it too.")
		}
		head := headline{title: name}
		if len(backups) > 0 {
			verb := " wasn't backed up "
			if len(backups) > 1 {
				verb = " weren't backed up "
			}
			head.title = listWords(names) + verb + l.lastRan(backups[0].Queued) + ": " + the(d.Name) + " isn't mounted"
			head.text = l.awayHead(d.ID, backups, copies)
		}
		if head.text == "" {
			head.text = strings.Join(text, " ")
		}
		since := backups
		if len(since) == 0 {
			since = copies
		}
		out = append(out, item{
			Attention: Attention{
				ID: "backup.away:" + d.ID, Kind: "destination_away", Tone: toneAttention, Title: name, Text: strings.Join(text, " "),
				Since: since[0].Queued, Subject: Subject{Kind: "destination", ID: d.ID}, Actions: []string{"look_again", "open_main"},
			},
			head: head,
		})
	}
	return out
}

// andCopies: ", and so does its copy to Backblaze B2".
func (l *look) andCopies(id string, copies []runner.Run, owner string) string {
	if len(copies) == 0 {
		return ""
	}
	verb := ", and so does "
	if len(copies) > 1 {
		verb = ", and so do "
	}
	return verb + l.copyWords(id, copies, owner)
}

// copyWords: "its copy to Backblaze B2", "the copy from Backblaze B2".
func (l *look) copyWords(id string, copies []runner.Run, owner string) string {
	var out []string
	for _, r := range copies {
		if r.FromID == id {
			out = append(out, owner+" copy to "+r.DestinationName)
		} else {
			out = append(out, "the copy from "+r.FromName)
		}
	}
	return listWords(out)
}

// awayHead is the headline's line under a backup that waits for a disk:
// what else waits, and what ran as usual.
func (l *look) awayHead(id string, backups, copies []runner.Run) string {
	var out []string
	if len(backups) == 1 {
		last := ""
		if r, ok := l.lastGood(backups[0].JobID); ok {
			last = l.whose(when(r))
		}
		switch {
		case len(copies) == 1 && last != "":
			out = append(out, capital(l.copyWords(id, copies, "its"))+" waits too, so its last backup is "+last+", in both places.")
		case last != "":
			out = append(out, "Its last backup is "+last+".")
		}
	}
	var fine []string
	to, one := "", true
	for _, b := range l.runnable() {
		if b.DestinationID == id {
			continue
		}
		if r, ok := l.lastFinished(b.ID); ok && good(r) {
			fine = append(fine, b.Name)
			one = one && (to == "" || to == b.DestinationID)
			to = b.DestinationID
		}
	}
	switch {
	case len(fine) > 0 && one:
		out = append(out, listWords(fine)+" went to "+l.destName(to)+" as usual.")
	case len(fine) > 0:
		out = append(out, listWords(fine)+" ran as usual.")
	}
	return strings.Join(out, " ")
}

// unreadable is a backup whose last run couldn't read some files.
func (l *look) unreadable(map[string]bool) []item {
	var out []item
	for _, b := range l.runnable() {
		r, ok := l.lastFinished(b.ID)
		if !ok || r.State != runner.Warnings || r.Unreadable == 0 {
			continue
		}
		det, err := l.runs.Details(r.ID)
		if err != nil {
			continue
		}
		n := r.Unreadable
		they := "They're"
		if n == 1 {
			they = "It's"
		}
		text := they + " left out of " + l.whose(when(r)) + " backup"
		if len(det.UnreadableFiles) > 0 && !slices.ContainsFunc(det.UnreadableFiles, func(f runner.UnreadableFile) bool { return !l.keptBefore(r, f.Path) }) {
			text += "; the backups before it are still kept."
		} else {
			text += "."
		}
		if where := whereUnread(b, det.UnreadableFiles); where != "" {
			text = "In " + b.Name + ": " + where + ". " + text
		}
		head := "They couldn't be read. Everything else is backed up"
		if n == 1 {
			head = "It couldn't be read. Everything else is backed up"
		}
		if fine := l.fine(b.ID); len(fine) > 0 && len(fine) == len(l.runnable())-1 {
			head += ", and the other backups ran as usual."
		} else {
			head += "."
		}
		out = append(out, item{
			Attention: Attention{
				ID: "backup.unreadable:" + b.ID, Kind: "files_unreadable", Tone: toneAttention, Title: plural(n, "file", "files") + " couldn't be read",
				Text: text, Since: *r.Finished, Subject: Subject{Kind: "backup", ID: b.ID}, Actions: []string{"show_files"}, RunID: r.ID,
			},
			head: headline{title: b.Name + " left out " + plural(n, "file", "files") + " " + l.lastRan(when(r)), text: head},
		})
	}
	return out
}

// warned is a backup whose last run left something undone that isn't a file
// it couldn't read: a folder that is gone or leads elsewhere, an app whose
// command failed.
func (l *look) warned(covered map[string]bool) []item {
	var out []item
	for _, b := range l.runnable() {
		r, ok := l.lastFinished(b.ID)
		if !ok || r.State != runner.Warnings || covered["backup:"+b.ID] {
			continue
		}
		// Files that couldn't be read, and disks waited for, have items of
		// their own.
		rest := r.Detail
		if r.Unreadable > 0 {
			rest = strings.TrimSuffix(rest, plural(r.Unreadable, "file", "files")+" couldn't be read.")
		}
		if x, ok := l.waiting(b.ID); ok && len(x.WaitsFor) > 0 {
			rest = strings.Replace(rest, runner.WaitWords(x.WaitsFor, x.Detail), "", 1)
		}
		if rest = strings.TrimSpace(rest); rest == "" {
			continue
		}
		title, text := b.Name+" finished with warnings", sentence(rest)
		out = append(out, item{
			Attention: Attention{
				ID: "backup.warnings:" + b.ID, Kind: "run_failed", Tone: toneAttention, Title: title, Text: text,
				Since: when(r), Subject: Subject{Kind: "backup", ID: b.ID}, Actions: []string{"show_run", "retry"}, RunID: r.ID,
			},
			head: headline{title: title + " " + l.lastRan(when(r)), text: text},
		})
	}
	return out
}

// whereUnread counts the files by the folder of b they are in: "two in
// Photos, one in Documents".
func whereUnread(b jobs.BackupView, files []runner.UnreadableFile) string {
	var places []string
	counts := map[string]int{}
	for _, f := range files {
		place, best := "", ""
		for _, fo := range b.Folders {
			if within(f.Path, fo.Path) && len(fo.Path) > len(best) {
				best, place = fo.Path, fo.Label
			}
		}
		if counts[place] == 0 {
			places = append(places, place)
		}
		counts[place]++
	}
	slices.SortStableFunc(places, func(a, b string) int { return counts[b] - counts[a] })
	var out []string
	for _, p := range places {
		if p == "" {
			out = append(out, count(counts[p])+" elsewhere")
		} else {
			out = append(out, count(counts[p])+" in "+p)
		}
	}
	return strings.Join(out, ", ")
}

func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// sentence ends s with a full stop.
func sentence(s string) string {
	if s == "" || strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}

// when is when a run started, or was queued.
func when(r runner.Run) time.Time {
	if r.Started != nil {
		return *r.Started
	}
	return r.Queued
}

func scheduleWord(s jobs.Schedule) string {
	switch s.Frequency {
	case jobs.Hourly:
		if s.Every <= 1 {
			return "every hour"
		}
		return fmt.Sprintf("every %d hours", s.Every)
	case jobs.Weekly:
		return "every " + capital(s.Day)
	}
	if s.Time >= "06:00" && s.Time < "18:00" {
		return "every day"
	}
	return "every night"
}
