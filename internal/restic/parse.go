package restic

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxFileErrors = 100
	tailLines     = 40
	maxLine       = 1000
)

// stderrLog reads what restic writes to stderr: its errors as JSON, and
// some plain lines from restic and ssh.
type stderrLog struct {
	tail   []string
	exit   string
	files  []FileError
	nfiles int
	notes  []string
	reason Reason
	// retrying is called once when restic starts retrying to read the
	// repository's config. It would go on for up to 15 minutes, and the
	// next scheduled run is a better retry.
	retrying func()
	retry    string
	// missing is whether something the repository said it has wasn't there.
	missing bool
}

func (l *stderrLog) line(b []byte) {
	s := string(b)
	if len(s) > maxLine {
		s = s[:maxLine]
	}
	if len(l.tail) == tailLines {
		l.tail = l.tail[1:]
	}
	l.tail = append(l.tail, s)

	text := s
	if b[0] == '{' {
		var m struct {
			MessageType string `json:"message_type"`
			Message     string `json:"message"`
			Error       struct{ Message string }
			During      string `json:"during"`
			Item        string `json:"item"`
		}
		if json.Unmarshal(b, &m) == nil {
			switch {
			case m.MessageType == "exit_error":
				l.exit = strings.TrimPrefix(m.Message, "Fatal: ")
				text = m.Message
			case m.Item != "":
				// The scanner only estimates the size and meets the same
				// files again when they are read.
				if m.During != "scan" {
					l.file(m.Item, m.Error.Message)
				}
				text = m.Error.Message
			case m.Message != "":
				if len(l.notes) < maxFileErrors {
					l.notes = append(l.notes, strings.TrimSpace(m.Message))
				}
				text = m.Message
			}
		}
	} else if p, ok := strings.CutSuffix(s, " does not exist, skipping"); ok {
		l.file(p, "does not exist")
	} else if l.retry == "" && strings.Contains(s, "(<config/>) returned error, retrying after") {
		l.retry = s
		if l.retrying != nil {
			l.retrying()
		}
	}
	if l.reason == ReasonUnknown {
		l.reason = classify(text)
	}
	l.missing = l.missing || Missing(text)
}

func (l *stderrLog) file(p, msg string) {
	l.nfiles++
	if len(l.files) < maxFileErrors {
		l.files = append(l.files, FileError{Path: p, Message: msg})
	}
}

func (l *stderrLog) err(op string, code int) *Error {
	e := &Error{Op: op, Code: code, Message: l.exit, Stderr: strings.Join(l.tail, "\n")}
	if e.Message == "" && len(l.tail) > 0 {
		e.Message = l.tail[len(l.tail)-1]
	}
	switch {
	case code == 10:
		e.Kind = NoRepository
	case code == 11:
		e.Kind, e.Holder = Locked, lockHolder(l.exit)
	case code == 12:
		e.Kind = WrongPassword
	case code == 3:
		e.Kind = Incomplete
	case l.retry != "":
		e.Kind, e.Reason, e.Message = Unreachable, l.reason, l.retry
		// restic retries a missing bucket as if the service were away.
		if strings.Contains(l.retry, "bucket does not exist") || strings.Contains(l.retry, "NoSuchBucket") {
			e.Kind = NoRepository
		}
	case l.reason != ReasonUnknown:
		e.Kind, e.Reason = Unreachable, l.reason
	}
	return e
}

// jsonLine holds the fields of backup's and restore's status and summary
// lines.
type jsonLine struct {
	MessageType      string   `json:"message_type"`
	PercentDone      float64  `json:"percent_done"`
	SecondsRemaining uint64   `json:"seconds_remaining"`
	TotalFiles       uint64   `json:"total_files"`
	FilesDone        uint64   `json:"files_done"`
	TotalBytes       uint64   `json:"total_bytes"`
	BytesDone        uint64   `json:"bytes_done"`
	CurrentFiles     []string `json:"current_files"`

	FilesNew            uint64  `json:"files_new"`
	FilesChanged        uint64  `json:"files_changed"`
	FilesUnmodified     uint64  `json:"files_unmodified"`
	DataAdded           uint64  `json:"data_added"`
	DataAddedPacked     uint64  `json:"data_added_packed"`
	TotalFilesProcessed uint64  `json:"total_files_processed"`
	TotalBytesProcessed uint64  `json:"total_bytes_processed"`
	TotalDuration       float64 `json:"total_duration"`
	SnapshotID          string  `json:"snapshot_id"`

	FilesRestored uint64 `json:"files_restored"`
	FilesSkipped  uint64 `json:"files_skipped"`
	BytesRestored uint64 `json:"bytes_restored"`
	BytesSkipped  uint64 `json:"bytes_skipped"`

	Action string `json:"action"`
	Item   string `json:"item"`
	Size   uint64 `json:"size"`
}

func readLine(b []byte) (jsonLine, bool) {
	var l jsonLine
	if len(b) == 0 || b[0] != '{' || json.Unmarshal(b, &l) != nil {
		return l, false
	}
	return l, true
}

// backupLine reads one line of backup's output and reports whether it was
// the summary.
func backupLine(b []byte, sum *BackupSummary, progress func(Progress)) bool {
	l, ok := readLine(b)
	switch {
	case !ok:
	case l.MessageType == "status" && progress != nil:
		progress(Progress{
			Fraction:  l.PercentDone,
			BytesDone: l.BytesDone, BytesTotal: l.TotalBytes,
			FilesDone: l.FilesDone, FilesTotal: l.TotalFiles,
			Current: l.CurrentFiles, SecondsLeft: l.SecondsRemaining,
		})
	case l.MessageType == "summary":
		*sum = BackupSummary{
			SnapshotID: l.SnapshotID,
			FilesNew:   l.FilesNew, FilesChanged: l.FilesChanged, FilesUnmodified: l.FilesUnmodified,
			DataAdded: l.DataAdded, DataStored: l.DataAddedPacked,
			TotalFiles: l.TotalFilesProcessed, TotalBytes: l.TotalBytesProcessed,
			Duration: time.Duration(l.TotalDuration * float64(time.Second)),
		}
		return true
	}
	return false
}

func restoreLine(b []byte, sum *RestoreSummary, progress func(Progress)) bool {
	l, ok := readLine(b)
	switch {
	case !ok:
	case l.MessageType == "status" && progress != nil:
		progress(Progress{
			Fraction:  l.PercentDone,
			BytesDone: l.BytesRestored + l.BytesSkipped, BytesTotal: l.TotalBytes,
			FilesDone: l.FilesRestored + l.FilesSkipped, FilesTotal: l.TotalFiles,
		})
	case l.MessageType == "summary":
		*sum = RestoreSummary{
			TotalFiles: l.TotalFiles, FilesRestored: l.FilesRestored, FilesSkipped: l.FilesSkipped,
			TotalBytes: l.TotalBytes, BytesRestored: l.BytesRestored, BytesSkipped: l.BytesSkipped,
		}
		return true
	}
	return false
}

type jsonSnapshot struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Hostname string    `json:"hostname"`
	Paths    []string  `json:"paths"`
	Tags     []string  `json:"tags"`
	Original string    `json:"original"`
	Tree     string    `json:"tree"`
	Summary  *struct {
		TotalFilesProcessed uint64 `json:"total_files_processed"`
		TotalBytesProcessed uint64 `json:"total_bytes_processed"`
	} `json:"summary"`
}

func (s jsonSnapshot) snapshot() Snapshot {
	out := Snapshot{ID: s.ID, Time: s.Time, Host: s.Hostname, Paths: s.Paths, Tags: s.Tags, Original: s.Original, Tree: s.Tree}
	if s.Summary != nil {
		out.Files, out.Bytes = s.Summary.TotalFilesProcessed, s.Summary.TotalBytesProcessed
	}
	return out
}

type jsonPrune struct {
	MessageType string `json:"message_type"`
	Bytes       struct {
		Unused          uint64 `json:"unused"`
		Unreferenced    uint64 `json:"unreferenced"`
		Total           uint64 `json:"total"`
		Repack          uint64 `json:"repack"`
		RemoveTotal     uint64 `json:"remove_total"`
		Remaining       uint64 `json:"remaining"`
		RemainingUnused uint64 `json:"remaining_unused"`
	} `json:"bytes"`
	Packfiles struct {
		Repack int `json:"repack"`
		Remove int `json:"remove_total"`
	} `json:"packfiles"`
}

func (p jsonPrune) summary() PruneSummary {
	return PruneSummary{
		TotalBytes:      p.Bytes.Total,
		UnusedBytes:     p.Bytes.Unused + p.Bytes.Unreferenced,
		RepackBytes:     p.Bytes.Repack,
		FreedBytes:      p.Bytes.RemoveTotal,
		RemainingBytes:  p.Bytes.Remaining,
		RemainingUnused: p.Bytes.RemainingUnused,
		RepackPacks:     p.Packfiles.Repack,
		RemovePacks:     p.Packfiles.Remove,
	}
}

type jsonCheck struct {
	MessageType        string   `json:"message_type"`
	NumErrors          int      `json:"num_errors"`
	BrokenPacks        []string `json:"broken_packs"`
	SuggestRepairIndex bool     `json:"suggest_repair_index"`
}

var (
	// check leaves a pack out of broken_packs when only a tree in it failed
	// to decrypt.
	treePackRE       = regexp.MustCompile(`from pack ([0-9a-f]{64}) failed`)
	brokenSnapshotRE = regexp.MustCompile(`^snapshot error ([0-9a-f]{64}):`)
)

func checkResult(v jsonCheck, notes []string) CheckResult {
	c := CheckResult{Errors: v.NumErrors, BrokenPacks: v.BrokenPacks, RepairIndex: v.SuggestRepairIndex, Messages: notes}
	for _, n := range notes {
		for _, m := range treePackRE.FindAllStringSubmatch(n, -1) {
			if !slices.Contains(c.BrokenPacks, m[1]) {
				c.BrokenPacks = append(c.BrokenPacks, m[1])
			}
		}
		if m := brokenSnapshotRE.FindStringSubmatch(n); m != nil && !slices.Contains(c.BrokenSnapshots, m[1]) {
			c.BrokenSnapshots = append(c.BrokenSnapshots, m[1])
		}
	}
	return c
}

// repairLog reads what repair snapshots prints, which is not JSON.
type repairLog struct {
	cur  *Repaired
	done []Repaired
}

var (
	repairSnapRE = regexp.MustCompile(`^snapshot ([0-9a-f]{8}) of `)
	idRE         = regexp.MustCompile(`^[0-9a-f]{64}$`)
	repairItemRE = regexp.MustCompile(`^(file|dir) ("(?:[^"\\]|\\.)*"): (.+)$`)
)

func (l *repairLog) line(b []byte) {
	s := string(b)
	if m := repairSnapRE.FindStringSubmatch(s); m != nil {
		l.cur = &Repaired{Old: Snapshot{ID: m[1]}}
		return
	}
	for _, did := range []string{"removed", "would remove"} {
		if id, ok := strings.CutPrefix(s, did+" unreadable snapshot "); ok {
			l.done = append(l.done, Repaired{Old: Snapshot{ID: id}, Dirs: []string{"/"}, Gone: true})
			return
		}
	}
	if l.cur == nil {
		return
	}
	if m := repairItemRE.FindStringSubmatch(s); m != nil {
		p, err := strconv.Unquote(m[2])
		if err != nil {
			return
		}
		if m[1] == "file" {
			l.cur.Files = append(l.cur.Files, p)
		} else {
			l.cur.Dirs = append(l.cur.Dirs, p)
		}
		return
	}
	switch {
	case strings.HasPrefix(s, "saved new snapshot "), s == "would save new snapshot":
		l.cur.New = strings.TrimPrefix(strings.TrimPrefix(s, "saved new snapshot "), "would save new snapshot")
		l.done = append(l.done, *l.cur)
		l.cur = nil
	case strings.HasPrefix(s, "removed empty snapshot "), s == "would delete empty snapshot":
		l.cur.Gone = true
		l.done = append(l.done, *l.cur)
		l.cur = nil
	}
}

// repaired fills in the snapshots restic named by short ids from the
// lists before and after the repair.
func (l *repairLog) repaired(before, after []Snapshot) []Repaired {
	for i := range l.done {
		r := &l.done[i]
		for _, s := range before {
			if strings.HasPrefix(s.ID, r.Old.ID) {
				r.Old = s
			}
		}
		for _, s := range after {
			if r.New != "" && strings.HasPrefix(s.ID, r.New) {
				r.New = s.ID
			}
		}
	}
	return l.done
}

type jsonNode struct {
	MessageType string    `json:"message_type"`
	Name        string    `json:"name"`
	Type        string    `json:"type"`
	Path        string    `json:"path"`
	Size        uint64    `json:"size"`
	Mode        uint32    `json:"mode"`
	ModTime     time.Time `json:"mtime"`
}

func (n jsonNode) node() Node {
	name := n.Name
	if name == "" {
		name = path.Base(n.Path)
	}
	return Node{Name: name, Path: n.Path, Type: n.Type, Size: n.Size, Mode: n.Mode, ModTime: n.ModTime}
}

func lsLine(b []byte) (Node, bool) {
	var n jsonNode
	if len(b) == 0 || b[0] != '{' || json.Unmarshal(b, &n) != nil || n.MessageType != "node" {
		return Node{}, false
	}
	return n.node(), true
}

type jsonFind struct {
	Snapshot string     `json:"snapshot"`
	Matches  []jsonNode `json:"matches"`
}

// jsonPackFind is a blob find --pack found, and where.
type jsonPackFind struct {
	ObjectType string `json:"object_type"`
	Path       string `json:"path"`
	Snapshot   string `json:"snapshot"`
}

type jsonStats struct {
	TotalSize             uint64 `json:"total_size"`
	TotalUncompressedSize uint64 `json:"total_uncompressed_size"`
	TotalFileCount        uint64 `json:"total_file_count"`
	SnapshotsCount        int    `json:"snapshots_count"`
}
