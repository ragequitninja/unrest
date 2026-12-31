// Package restic is how the daemon runs restic: every backup, copy,
// tidy-up, check and restore goes through Engine, which builds restic's
// command line and reads its JSON. Nothing else in the daemon knows restic's
// flags or output, and other packages' tests run on Fake.
package restic

import (
	"context"
	"io"
	"os"
	"time"
)

// Engine is restic as the daemon uses it. Every call stops restic when ctx
// is done and then returns an error that matches ctx.Err().
type Engine interface {
	Version(ctx context.Context) (string, error)
	// Init makes a repository and returns its id.
	Init(ctx context.Context, r Repo) (string, error)
	// InitFrom makes a repository with from's chunker parameters, so that
	// copies between them store each file once.
	InitFrom(ctx context.Context, r, from Repo) (string, error)
	// Open returns the repository's id: NoRepository when there is none,
	// WrongPassword when the password does not open it.
	Open(ctx context.Context, r Repo) (string, error)
	// Backup stores paths as one snapshot. When some files could not be
	// read it returns the summary with an Incomplete error.
	Backup(ctx context.Context, r Repo, paths []string, opts BackupOptions, progress func(Progress)) (BackupSummary, error)
	// Free returns once no other run keeps a backup out of the repository, or
	// with a Locked error when that takes too long.
	Free(ctx context.Context, r Repo) error
	// Copy copies the snapshots of from that to does not have yet.
	Copy(ctx context.Context, from, to Repo, opts CopyOptions, progress func(Progress)) ([]Copied, error)
	Prune(ctx context.Context, r Repo, opts PruneOptions) (PruneSummary, error)
	// Check reads the repository's structure and, when readPercent is above
	// 0, that share of its data. Damage is in the result, not an error.
	Check(ctx context.Context, r Repo, readPercent float64) (CheckResult, error)
	// Snapshots lists the snapshots with any of tags, all when tags is
	// empty, oldest first.
	Snapshots(ctx context.Context, r Repo, tags []string) ([]Snapshot, error)
	// Ls lists what is directly inside dir, an absolute path in the
	// snapshot.
	Ls(ctx context.Context, r Repo, snapshot, dir string) ([]Node, error)
	// Find looks for names matching pattern, ignoring case, in the
	// snapshots with any of tags.
	Find(ctx context.Context, r Repo, pattern string, tags []string) ([]Match, error)
	// FindPacks lists the files and folders with data in packs, once for
	// each snapshot that holds them. It walks every snapshot's tree.
	FindPacks(ctx context.Context, r Repo, packs []string) ([]Match, error)
	Stats(ctx context.Context, r Repo, opts StatsOptions) (Stats, error)
	// Restore writes the paths in includes, all when it is empty, below
	// target. When some could not be written it returns the summary with an
	// Incomplete error.
	Restore(ctx context.Context, r Repo, snapshot string, includes []string, target string, opts RestoreOptions, progress func(Progress)) (RestoreSummary, error)
	// Dump writes the file at path to w, or the folder as an archive:
	// "tar" or "zip".
	Dump(ctx context.Context, r Repo, snapshot, path string, w io.Writer, archive string) error
	// Unlock removes the locks left by runs that are no longer running.
	Unlock(ctx context.Context, r Repo) error
	// RepairIndex writes the index again from what the packs hold. A lost
	// index file makes whole backups look lost.
	RepairIndex(ctx context.Context, r Repo) error
	// RepairPacks salvages what can be read from packs and removes them. One
	// that isn't there is no error.
	RepairPacks(ctx context.Context, r Repo, packs []string) error
	// RepairSnapshots rewrites every snapshot that refers to lost data without
	// it, and removes those nothing is left of and those in broken, whose
	// files can't be read. What is lost stays lost; a copy from another
	// repository can bring it back. A dry run changes nothing.
	RepairSnapshots(ctx context.Context, r Repo, broken []string, dryRun bool) ([]Repaired, error)
	// ForgetSnapshots removes the snapshots with these ids.
	ForgetSnapshots(ctx context.Context, r Repo, ids []string) error
}

// Repo is a repository and how to open it. Exactly one of Dir, S3 and SFTP
// is set.
type Repo struct {
	Dir  string
	S3   *S3
	SFTP *SFTP
	// PasswordFile holds the repository's password.
	PasswordFile string
	// PackSize is the target pack size in MiB, 0 for restic's own.
	PackSize    int
	Compression Compression
	// Extra is the owner's extra options, checked by SplitOptions.
	Extra string
}

// S3 is a bucket on an S3-compatible service.
type S3 struct {
	// Endpoint is host[:port], without a scheme.
	Endpoint  string
	Bucket    string
	Folder    string
	Region    string
	AccessKey string
	SecretKey string
	PlainHTTP bool
	// CACert, when set, is a PEM file trusted as the only authority.
	CACert string
}

// SFTP is a folder on a server restic reaches by running ssh. The files
// must not have spaces in their paths: restic splits ssh's arguments on
// them.
type SFTP struct {
	Host string
	Port int
	User string
	// Folder is relative to the user's home unless it starts with a slash.
	Folder         string
	IdentityFile   string
	KnownHostsFile string
}

type Compression string

const (
	CompressionAuto Compression = "auto"
	CompressionMax  Compression = "max"
	CompressionOff  Compression = "off"
)

// Progress is how far a run has got. Copy gives only Fraction.
type Progress struct {
	Fraction   float64
	BytesDone  uint64
	BytesTotal uint64
	FilesDone  uint64
	FilesTotal uint64
	Current    []string
	// SecondsLeft is restic's estimate, 0 when it gives none.
	SecondsLeft uint64
}

type BackupOptions struct {
	Tags     []string
	Host     string
	Excludes []string
	// Time is the snapshot's time, now when zero.
	Time time.Time
	// IgnoreInode tells a changed file by its size and date alone, for a
	// file system whose inode numbers don't stay the same.
	IgnoreInode bool
	// Force reads every file, whatever its size and date say.
	Force bool
	// Behind has, for each of the paths that is itself a link, the folder to
	// read as it: restic would store the link.
	Behind map[string]string
	// NoWait has the backup fail when another run holds the repository, rather
	// than wait for it.
	NoWait bool
	// Extra is the job's extra options, checked by SplitBackupOptions.
	Extra string
}

type BackupSummary struct {
	SnapshotID      string
	FilesNew        uint64
	FilesChanged    uint64
	FilesUnmodified uint64
	// DataAdded is the new data before compression, DataStored as stored.
	DataAdded  uint64
	DataStored uint64
	TotalFiles uint64
	TotalBytes uint64
	Duration   time.Duration
	// Unreadable holds the first files that could not be read, of
	// UnreadableCount.
	Unreadable      []FileError
	UnreadableCount int
}

type FileError struct {
	Path    string
	Message string
}

// CopyOptions picks what Copy carries: the snapshots with any of Tags, or
// those in Snapshots, or all.
type CopyOptions struct {
	Tags      []string
	Snapshots []string
	// Extra is the job's extra options, checked by SplitOptions.
	Extra string
}

// Copied is one snapshot copy made, by short ids.
type Copied struct {
	From string
	To   string
}

// Keep is a forget policy; a zero field is not applied. The Within fields
// are restic durations such as "7d", "12m" or "1y6m", counted back from the
// newest snapshot of each group.
type Keep struct {
	Last    int
	Hourly  int
	Daily   int
	Weekly  int
	Monthly int
	Yearly  int
	// Within keeps every snapshot newer than this.
	Within string
	// WithinWeekly, WithinMonthly and WithinYearly keep the newest snapshot
	// of each week, month or year newer than this.
	WithinWeekly  string
	WithinMonthly string
	WithinYearly  string
}

type ForgetGroup struct {
	Tags   []string
	Keep   []Kept
	Remove []Snapshot
}

// Kept is a snapshot forget kept, with restic's reasons: "daily snapshot".
type Kept struct {
	Snapshot
	Reasons []string
}

type PruneOptions struct {
	// MaxUnused is restic's --max-unused: "10%", "unlimited"; empty for
	// its default.
	MaxUnused string
	DryRun    bool
}

type PruneSummary struct {
	TotalBytes  uint64
	UnusedBytes uint64
	// RepackBytes is what repacking reads back from the repository.
	RepackBytes uint64
	// FreedBytes is what is removed in all, by repacking and deleting.
	FreedBytes      uint64
	RemainingBytes  uint64
	RemainingUnused uint64
	RepackPacks     int
	RemovePacks     int
}

type CheckResult struct {
	Errors      int
	BrokenPacks []string
	// BrokenSnapshots are snapshot files that cannot be read.
	BrokenSnapshots []string
	// RepairIndex is set when restic found the index damaged.
	RepairIndex bool
	// Messages are restic's words about the damage.
	Messages []string
}

// Repaired is a snapshot RepairSnapshots rewrote without its lost data, or
// removed when none of it could be read; in a dry run, would have.
type Repaired struct {
	// Old is the snapshot as it was; only its ID is known when its file
	// could not be read.
	Old Snapshot
	// New is the rewritten snapshot's id, empty when it was removed and in a
	// dry run.
	New string
	// Gone is whether nothing was left of it.
	Gone bool
	// Files lost some of their content. restic keeps them with what is
	// left, so they are shorter than they were.
	Files []string
	// Dirs could not be read and are empty in New; "/" is the whole
	// snapshot.
	Dirs []string
}

// Damaged reports whether the check found anything wrong.
func (c CheckResult) Damaged() bool { return c.Errors > 0 }

type Snapshot struct {
	ID    string
	Time  time.Time
	Host  string
	Paths []string
	Tags  []string
	// Original is the id of the snapshot this one was copied from.
	Original string
	// Tree is the id of what it holds, the same in its copies.
	Tree string
	// Files and Bytes are what the backup read, 0 for snapshots made
	// before restic recorded them.
	Files uint64
	Bytes uint64
}

// SameAs reports whether s and o are copies of one backup run, in this
// repository or another. restic gives a snapshot it repairs the old one's
// id as its Original, so match Repaired.Old, not New.
func (s Snapshot) SameAs(o Snapshot) bool { return s.Root() == o.Root() }

// Root is the id of the snapshot that s was copied or rewritten from, its own
// when it was made here.
func (s Snapshot) Root() string {
	if s.Original != "" {
		return s.Original
	}
	return s.ID
}

type Node struct {
	Name    string
	Path    string
	Type    string // file, dir, symlink, dev, chardev, fifo, socket
	Size    uint64
	Mode    uint32
	ModTime time.Time
}

type Match struct {
	Snapshot string
	Node
}

type StatsMode string

const (
	// RestoreSize counts what restoring would write.
	RestoreSize StatsMode = "restore-size"
	// RawData counts what is stored, after deduplication and compression.
	RawData StatsMode = "raw-data"
)

// StatsOptions picks the snapshots counted: those in Snapshots, or those
// with any of Tags, or all.
type StatsOptions struct {
	Mode      StatsMode
	Tags      []string
	Snapshots []string
}

type Stats struct {
	TotalSize uint64
	// UncompressedSize is only counted by RawData.
	UncompressedSize uint64
	// FileCount is only counted by RestoreSize, and includes folders.
	FileCount     uint64
	SnapshotCount int
}

type RestoreOptions struct {
	// Root restores the snapshot's tree below this folder, so includes and
	// what is written are relative to it.
	Root string
	// Overwrite is restic's --overwrite: always (its default), if-changed,
	// if-newer or never.
	Overwrite string
	// Excludes are paths left out, for a restore without includes.
	Excludes []string
	DryRun   bool
	// Into, when set, is the target opened. The restore fails if the target's
	// path has come to lead elsewhere since, and nothing done to the path
	// after that has restic write anywhere else.
	Into *os.File
	// Updated, when set, is given each file there already that restore
	// overwrites, or would in a dry run, by its path below the target.
	Updated func(path string)
	// Restored, when set with Updated, is given each file and folder it
	// makes, and its size, 0 for a folder. One of another type there already
	// is replaced.
	Restored func(path string, size uint64)
}

type RestoreSummary struct {
	TotalFiles    uint64
	FilesRestored uint64
	FilesSkipped  uint64
	TotalBytes    uint64
	BytesRestored uint64
	BytesSkipped  uint64
	// Failed holds the first files that could not be written, of
	// FailedCount.
	Failed      []FileError
	FailedCount int
}
