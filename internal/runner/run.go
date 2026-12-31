package runner

import (
	"context"
	"slices"
	"time"
)

// Kinds of run.
const (
	KindBackup  = "backup"
	KindCopy    = "copy"
	KindTidy    = "tidy"
	KindCheck   = "check"
	KindRestore = "restore"
	KindRepair  = "repair"
	KindPause   = "pause"
	KindResume  = "resume"
)

// States of a run. A step is Waiting, Running, Done, Warnings, Failed or
// Skipped.
const (
	Queued   = "queued"
	Running  = "running"
	Done     = "done"
	Warnings = "warnings"
	Failed   = "failed"
	Stopped  = "stopped"
	Waiting  = "waiting"
	Skipped  = "skipped"
)

// What a run was started by.
const (
	TriggerSchedule = "schedule"
	TriggerUser     = "user"
	TriggerMissed   = "missed"
	TriggerArray    = "array"
	TriggerAfter    = "after"
)

// Step kinds.
const (
	StepSettings = "settings"
	StepApp      = "app"
	StepFolder   = "folder"
	StepBackup   = "backup"
)

// Run is the contract's Run. Counters a kind doesn't have stay 0 and are
// left out.
type Run struct {
	ID              string       `json:"id"`
	Kind            string       `json:"kind"`
	State           string       `json:"state"`
	Trigger         string       `json:"trigger"`
	JobID           string       `json:"job_id,omitempty"`
	JobName         string       `json:"job_name,omitempty"`
	DestinationID   string       `json:"destination_id,omitempty"`
	DestinationName string       `json:"destination_name,omitempty"`
	FromID          string       `json:"from_id,omitempty"`
	FromName        string       `json:"from_name,omitempty"`
	First           bool         `json:"first,omitempty"`
	FullRead        bool         `json:"full_read,omitempty"`
	Queued          time.Time    `json:"queued"`
	Started         *time.Time   `json:"started,omitempty"`
	Finished        *time.Time   `json:"finished,omitempty"`
	Added           int64        `json:"added,omitempty"`
	FilesNew        int64        `json:"files_new,omitempty"`
	FilesChanged    int64        `json:"files_changed,omitempty"`
	Unreadable      int          `json:"unreadable,omitempty"`
	Carried         []string     `json:"carried,omitempty"`
	Copied          int          `json:"copied,omitempty"`
	Sent            int64        `json:"sent,omitempty"`
	Removed         int          `json:"removed,omitempty"`
	Freed           int64        `json:"freed,omitempty"`
	Unused          int64        `json:"unused,omitempty"`
	Downloaded      int64        `json:"downloaded,omitempty"`
	Percent         int          `json:"percent,omitempty"`
	Read            int64        `json:"read,omitempty"`
	Damaged         int          `json:"damaged,omitempty"`
	Restore         *RestoreInfo `json:"restore,omitempty"`
	Detail          string       `json:"detail,omitempty"`
	Steps           []Step       `json:"steps,omitempty"`
	Progress        *Progress    `json:"progress,omitempty"`
	// WaitsFor are the parts of a backup whose own disk it waits for.
	WaitsFor []string `json:"-"`
}

func (r Run) clone() Run {
	r.Steps = slices.Clone(r.Steps)
	r.Carried = slices.Clone(r.Carried)
	if r.Progress != nil {
		p := *r.Progress
		r.Progress = &p
	}
	if r.Restore != nil {
		x := *r.Restore
		x.Items = slices.Clone(x.Items)
		x.ItemKinds = slices.Clone(x.ItemKinds)
		x.Aside = slices.Clone(x.Aside)
		r.Restore = &x
	}
	return r
}

// Step is the contract's RunStep.
type Step struct {
	Kind         string     `json:"kind"`
	Name         string     `json:"name"`
	Label        string     `json:"label"`
	State        string     `json:"state"`
	Mode         string     `json:"mode,omitempty"`
	At           *time.Time `json:"at,omitempty"`
	Added        int64      `json:"added,omitempty"`
	FilesNew     int64      `json:"files_new,omitempty"`
	FilesChanged int64      `json:"files_changed,omitempty"`
	Detail       string     `json:"detail,omitempty"`
}

// Progress is the contract's RunProgress.
type Progress struct {
	Permille     int    `json:"permille"`
	Step         int    `json:"step"`
	FilesDone    int64  `json:"files_done,omitempty"`
	FilesTotal   int64  `json:"files_total,omitempty"`
	BytesDone    int64  `json:"bytes_done,omitempty"`
	BytesTotal   int64  `json:"bytes_total,omitempty"`
	BackupsDone  int    `json:"backups_done,omitempty"`
	BackupsTotal int    `json:"backups_total,omitempty"`
	Speed        int64  `json:"speed,omitempty"`
	SecondsLeft  int    `json:"seconds_left,omitempty"`
	Reading      string `json:"reading,omitempty"`
}

// RestoreInfo is the contract's RestoreInfo.
type RestoreInfo struct {
	Items        []string  `json:"items"`
	ItemKinds    []string  `json:"item_kinds,omitempty"`
	SnapshotTime time.Time `json:"snapshot_time"`
	To           string    `json:"to,omitempty"`
	Existing     string    `json:"existing"`
	Files        int64     `json:"files,omitempty"`
	Size         int64     `json:"size,omitempty"`
	Renamed      int       `json:"renamed,omitempty"`
	Aside        []string  `json:"aside,omitempty"`
}

// UnreadableFile is the contract's UnreadableFile.
type UnreadableFile struct {
	Path   string `json:"path"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

// DamagedFile is the contract's DamagedFile.
type DamagedFile struct {
	Label      string     `json:"label"`
	BackupName string     `json:"backup_name"`
	Count      int        `json:"count"`
	First      *time.Time `json:"first,omitempty"`
	Last       *time.Time `json:"last,omitempty"`
}

// LogLine is the contract's LogLine.
type LogLine struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Details is the contract's RunDetails.
type Details struct {
	Run
	notes
	// RepairFrom is, for the last check of a destination that found damage
	// not yet repaired, the destination to repair it from.
	RepairFrom string `json:"repair_from,omitempty"`
	// RepairEmpty is, for the same check, how many backups its repair stopped
	// over, as nothing can be read of them.
	RepairEmpty int `json:"repair_empty,omitempty"`
}

// notes are what a run's details add to its line.
type notes struct {
	UnreadableFiles []UnreadableFile `json:"unreadable_files"`
	DamagedFiles    []DamagedFile    `json:"damaged_files"`
	Log             []LogLine        `json:"log"`
}

// Bounds on a run's details, so one run can't fill the pool.
const (
	maxLog        = 500
	maxUnreadable = 100
	maxDamaged    = 100
)

func (n notes) clone() notes {
	return notes{
		UnreadableFiles: append([]UnreadableFile{}, n.UnreadableFiles...),
		DamagedFiles:    append([]DamagedFile{}, n.DamagedFiles...),
		Log:             append([]LogLine{}, n.Log...),
	}
}

// Work is a run's work. It reports through h and ends by returning: nil
// is done, or the worst of its steps' states when one is worse; an error
// from End or Wait ends it as that says; any other error fails it. When
// ctx is done the run is stopped, whatever Work returns: it should return
// soon, having put back what it changed, as an app it stopped.
type Work func(ctx context.Context, h *Handle) error

// Spec is a run to queue: what the owner sees of it before it starts, and
// its work. The destinations' names are filled in, and they show as busy
// with it while it runs.
type Spec struct {
	Kind    string
	Trigger string
	JobID   string
	JobName string
	// DestinationID is where a backup goes, a copy goes to, what is tidied,
	// checked or repaired, or where a restore comes from.
	DestinationID string
	// FromID is where a copy or a repair takes backups from.
	FromID  string
	Restore *RestoreInfo
	Steps   []Step
	// Key, when set, keeps the run from being queued twice: Submit returns
	// the run with the same Key already queued or running instead.
	Key  string
	Work Work

	// valid, when set, says whether the run still has a job to do; one
	// whose backup or destination was removed is dropped from the queue.
	valid func() bool
	// awayFails, when set, fails the run when its destination isn't there,
	// saying after its name why that matters, instead of waiting for it.
	awayFails string
}

// Ended is how a run's work ended other than done.
type Ended struct {
	State  string
	Detail string
	ready  func() bool
	parts  []string
}

func (e *Ended) Error() string { return e.State + ": " + e.Detail }

// End ends a run as Warnings, Failed or Stopped, with what happened in the
// owner's words.
func End(state, detail string) error { return &Ended{State: state, Detail: detail} }

// Wait puts a run back in its place in the queue, Waiting with detail
// until ready says it can run. It is asked every few seconds.
func Wait(detail string, ready func() bool) error {
	return &Ended{State: Waiting, Detail: detail, ready: ready}
}

// Handle is how a run's work reports. Its methods may be called from any
// goroutine.
type Handle struct {
	r *Runner
	x *run
}

// Run returns the run as it is now.
func (h *Handle) Run() Run {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	return h.x.Run.clone()
}

// Update changes the run's own fields, such as its counters; not its id,
// kind or state.
func (h *Handle) Update(f func(*Run)) {
	h.r.mu.Lock()
	f(&h.x.Run)
	h.r.mu.Unlock()
}

// Step changes step i and tells those watching; a step set running
// becomes the one the live numbers are about.
func (h *Handle) Step(i int, f func(*Step)) {
	h.r.mu.Lock()
	f(&h.x.Steps[i])
	if h.x.Steps[i].State == Running && h.x.Progress != nil {
		h.x.Progress.Step = i
	}
	h.r.mu.Unlock()
	h.r.publish(h.x)
	h.r.tune()
}

// Progress sets the run's live numbers, sent on about once a second.
func (h *Handle) Progress(p Progress) {
	now := h.r.now()
	h.r.mu.Lock()
	h.x.Progress = &p
	send := now.Sub(h.x.sent) >= time.Second
	if send {
		h.x.sent = now
	}
	h.r.mu.Unlock()
	if send {
		h.r.Feed.Publish("run.progress", h.x.ID, map[string]any{"id": h.x.ID, "progress": p})
	}
}

// Log adds a line, in the owner's words, to the run's log.
func (h *Handle) Log(text string) {
	at := h.r.now().UTC()
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	h.x.Log = append(h.x.Log, LogLine{At: at, Text: text})
	if n := len(h.x.Log); n > maxLog {
		h.x.Log = slices.Delete(h.x.Log, 0, n-maxLog)
	}
}

// Holding says that the run has app stopped from now on, so that the run is
// told should the app not be started again.
func (h *Handle) Holding(app string) {
	// One that doesn't run isn't started again either.
	if h.r.Apps.Idle(app) {
		return
	}
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	h.r.holders[app] = h.x.ID
	h.r.saveQueue()
}

// Unfinished says what the run leaves undone should it be stopped from now on,
// or the server go down: its detail adds it.
func (h *Handle) Unfinished(text string) {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	h.x.unfinished = text
	h.r.saveQueue()
}

// Unreadable lists files the run couldn't read, with why.
func (h *Handle) Unreadable(files ...UnreadableFile) {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	n := &h.x.notes
	n.UnreadableFiles = append(n.UnreadableFiles, files[:min(len(files), maxUnreadable-len(n.UnreadableFiles))]...)
}

// Damaged lists files a check found damaged.
func (h *Handle) Damaged(files ...DamagedFile) {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	n := &h.x.notes
	n.DamagedFiles = append(n.DamagedFiles, files[:min(len(files), maxDamaged-len(n.DamagedFiles))]...)
}

// Reading says which folders on this server the run reads or writes from
// now on, so that it is stopped when the disk they are on goes.
func (h *Handle) Reading(paths ...string) {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	h.x.paths = slices.Clone(paths)
}
