package restic

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// feed writes a captured file through lines in uneven pieces, as a pipe
// would, with a line that is not JSON in front.
func feed(t *testing.T, name string, fn func([]byte)) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	w := &lines{fn: fn}
	_, _ = w.Write([]byte("not json\n{\"cut off\n"))
	for len(b) > 0 {
		n := min(len(b), 37)
		_, _ = w.Write(b[:n])
		b = b[n:]
	}
	w.flush()
}

func answer(t *testing.T, name string, v any) {
	t.Helper()
	var bad error
	feed(t, name, decode(v, &bad))
	if bad != nil {
		t.Errorf("%s: %v", name, bad)
	}
}

func stderr(t *testing.T, name string) *stderrLog {
	l := &stderrLog{}
	feed(t, name, l.line)
	return l
}

func TestParseBackup(t *testing.T) {
	var sum BackupSummary
	var last Progress
	n, done := 0, false
	feed(t, "backup.jsonl", func(b []byte) {
		done = backupLine(b, &sum, func(p Progress) { n++; last = p }) || done
	})
	if !done || sum.SnapshotID != "2ed4d4ed7ec91acc3908f3c329d11edea0a8df1012519d5cb3857c07068d856d" ||
		sum.FilesNew != 46 || sum.TotalBytes != 83000030 || sum.DataStored != 80012683 || sum.Duration.Seconds() < 1 {
		t.Errorf("summary %+v", sum)
	}
	if n == 0 || last.Fraction != 1 || last.FilesTotal != 46 || last.BytesTotal != 83000030 {
		t.Errorf("%d progress, last %+v", n, last)
	}

	done = false
	feed(t, "backup-unreadable.jsonl", func(b []byte) { done = backupLine(b, &sum, nil) || done })
	l := stderr(t, "backup-unreadable.stderr")
	want := []FileError{
		{"src-missing", "does not exist"},
		{"src7/locked", "openfile for readdirnames failed: open src7/locked: permission denied"},
		{"/mnt/user/src7/secret.txt", "/mnt/user/src7/secret.txt: open src7/secret.txt: permission denied"},
	}
	if !done || sum.FilesNew != 1 || !slices.Equal(l.files, want) || l.nfiles != 3 {
		t.Errorf("unreadable %v %+v %q", done, sum, l.files)
	}
	if e := l.err("backup", 3); e.Kind != Incomplete || e.Message != "Warning: at least one source file could not be read" {
		t.Errorf("error %+v", e)
	}
}

func TestParseRestore(t *testing.T) {
	var sum RestoreSummary
	n, done := 0, false
	feed(t, "restore.jsonl", func(b []byte) { done = restoreLine(b, &sum, func(Progress) { n++ }) || done })
	if !done || n == 0 || sum.FilesRestored != 41 || sum.BytesRestored != 80000000 {
		t.Errorf("%d progress, summary %+v", n, sum)
	}
	feed(t, "restore-errors.jsonl", func(b []byte) { restoreLine(b, &sum, nil) })
	l := stderr(t, "restore-errors.stderr")
	if sum.FilesRestored != 7 || l.nfiles != 5 || l.files[0] != (FileError{"/src/sub/deep", "mkdir /mnt/user/rout/src/sub/deep: permission denied"}) {
		t.Errorf("%+v %+v", sum, l.files)
	}
}

func TestParseAnswers(t *testing.T) {
	var groups []jsonForgetGroup
	answer(t, "forget-dryrun.json", &groups)
	fg := forgetGroups(groups)
	if len(fg) != 1 || len(fg[0].Keep) != 2 || len(fg[0].Remove) != 3 || !slices.Equal(fg[0].Tags, []string{"backup:x", "share:a"}) ||
		!slices.Equal(fg[0].Keep[0].Reasons, []string{"last snapshot", "daily snapshot"}) || fg[0].Remove[2].ID[:8] != "8e930ee3" {
		t.Errorf("forget %+v", fg)
	}

	var p jsonPrune
	answer(t, "prune-dryrun.jsonl", &p)
	if s := p.summary(); s != (PruneSummary{TotalBytes: 10024845, UnusedBytes: 5565847, RepackBytes: 10016636, FreedBytes: 5565847,
		RemainingBytes: 4458998, RepackPacks: 1, RemovePacks: 1}) {
		t.Errorf("prune %+v", s)
	}

	var c jsonCheck
	answer(t, "check-damaged.jsonl", &c)
	l := stderr(t, "check-damaged.stderr")
	if c.NumErrors != 1 || len(c.BrokenPacks) != 1 || len(l.notes) != 4 || l.err("check", 1).Kind != Failed {
		t.Errorf("check %+v %q", c, l.notes)
	}

	var snaps []jsonSnapshot
	answer(t, "snapshots.json", &snaps)
	if len(snaps) == 0 {
		t.Fatal("no snapshots")
	}
	if s := snaps[0].snapshot(); s.Host != "nas" || s.Files != 6 || s.Bytes != 3000030 || !slices.Equal(s.Tags, []string{"backup:x", "share:a"}) || s.Time.IsZero() {
		t.Errorf("snapshot %+v", s)
	}

	var nodes []Node
	feed(t, "ls.jsonl", func(b []byte) {
		if n, ok := lsLine(b); ok {
			nodes = append(nodes, n)
		}
	})
	if len(nodes) != 3 || nodes[1] != (Node{Name: "deep", Path: "/src/sub/deep", Type: "dir", Mode: 2147484141, ModTime: nodes[1].ModTime}) || nodes[2].Size != 4 {
		t.Errorf("ls %+v", nodes)
	}

	var found []jsonFind
	answer(t, "find.json", &found)
	if len(found) != 4 || found[0].Matches[0].node().Name != "f1.txt" || found[0].Matches[0].Size != 7 {
		t.Errorf("find %+v", found)
	}

	var raw, restore jsonStats
	answer(t, "stats-raw.json", &raw)
	answer(t, "stats-restore.json", &restore)
	if raw.TotalUncompressedSize == 0 || raw.SnapshotsCount != 7 || restore.TotalFileCount != 9 || restore.TotalSize != 3000030 {
		t.Errorf("stats %+v %+v", raw, restore)
	}

	var v struct{ Version string }
	answer(t, "version.json", &v)
	if v.Version != "0.20.0" {
		t.Errorf("version %q", v.Version)
	}
}

func TestParseCopy(t *testing.T) {
	var copied []Copied
	var fractions []float64
	feed(t, "copy.txt", func(b []byte) {
		copied = copyLine(string(b), copied, func(p Progress) { fractions = append(fractions, p.Fraction) })
	})
	if !slices.Equal(copied, []Copied{{From: "162a77ac", To: "4dd8b559"}}) || len(fractions) != 11 || fractions[10] != 1 || !slices.IsSorted(fractions) {
		t.Errorf("%+v %v", copied, fractions)
	}
}

func TestParseFailures(t *testing.T) {
	for _, tc := range []struct {
		file   string
		code   int
		kind   Kind
		reason Reason
		holder string
	}{
		{"norepo.stderr", 10, NoRepository, 0, ""},
		{"wrongpw.stderr", 12, WrongPassword, 0, ""},
		{"locked.stderr", 11, Locked, 0, "PID 26384 on nas by owner (UID 501, GID 20)"},
		{"s3-dns.stderr", 130, Unreachable, DNS, ""},
		{"sftp-refused.stderr", 1, Unreachable, Refused, ""},
	} {
		retried := 0
		l := &stderrLog{retrying: func() { retried++ }}
		feed(t, tc.file, l.line)
		e := l.err("x", tc.code)
		if e.Kind != tc.kind || e.Reason != tc.reason || e.Holder != tc.holder || e.Message == "" || e.Stderr == "" {
			t.Errorf("%s: %+v", tc.file, e)
		}
		if want := tc.file == "s3-dns.stderr"; (retried == 1) != want {
			t.Errorf("%s: retrying called %d times", tc.file, retried)
		}
	}
}

func TestClassify(t *testing.T) {
	for line, want := range map[string]Reason{
		"subprocess ssh: Host key verification failed.":                                                               HostKey,
		"subprocess ssh: @@@@@@@@@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@@@@@@@@@":                    HostKey,
		"subprocess ssh: No ED25519 host key is known for nas and you have requested strict checking.":                HostKey,
		"subprocess ssh: bob@nas: Permission denied (publickey).":                                                     Auth,
		"Stat: The AWS Access Key Id you provided does not exist in our records. (InvalidAccessKeyId)":                Auth,
		`Get "https://10.0.0.5/b/": tls: failed to verify certificate: x509: certificate signed by unknown authority`: Certificate,
		"subprocess ssh: ssh: Could not resolve hostname nas: Name or service not known":                              DNS,
		"dial tcp 10.0.0.5:9000: connect: no route to host":                                                           Network,
		"open /mnt/user/a: permission denied":                                                                         ReasonUnknown,
	} {
		if got := classify(line); got != want {
			t.Errorf("%q: %v, want %v", line, got, want)
		}
	}
}

func TestParseCheckDamage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		packs       []string
		snapshots   []string
		repairIndex bool
	}{
		{"check-damaged", []string{"3bde6e6ed86c74bd802cd42bb7cd9d98fd650cfa441daad21e5244644518fd35"}, nil, false},
		{"check-tree", []string{"8657c0ac23a72f59391ab1d8e1970e67185a1cd8c899a42dac480b3b726132b0"}, nil, false},
		{"check-index", nil, nil, true},
		{"check-snapshot", nil, []string{"59893e1b2eb4ec895e098b4003f5419e1715ba77b99085d9548b46777c1b3997"}, false},
	} {
		var v jsonCheck
		answer(t, tc.name+".jsonl", &v)
		c := checkResult(v, stderr(t, tc.name+".stderr").notes)
		if !c.Damaged() || !slices.Equal(c.BrokenPacks, tc.packs) || !slices.Equal(c.BrokenSnapshots, tc.snapshots) || c.RepairIndex != tc.repairIndex {
			t.Errorf("%s: %+v", tc.name, c)
		}
	}
}

func TestParseRepair(t *testing.T) {
	var l repairLog
	feed(t, "repair-snapshots.txt", l.line)
	before := []Snapshot{
		{ID: "d0f307bfb07651397070f61c0ade38334a8b38c97f65aaa06a7014218bcb9205", Tags: []string{"backup:1"}},
		{ID: "6788f93495f6fec6fa49545b944ad4a4eb8b30ce5e6cd2f0137977bc4b662ebc", Original: "8c3366e6"},
	}
	after := []Snapshot{{ID: "b3d9eedd" + strings.Repeat("0", 56), Original: before[0].ID}}
	got := l.repaired(before, after)
	want := []Repaired{
		{Old: Snapshot{ID: "59893e1b2eb4ec895e098b4003f5419e1715ba77b99085d9548b46777c1b3997"}, Dirs: []string{"/"}, Gone: true},
		{Old: before[0], New: after[0].ID, Files: []string{"/src/f4.bin", "/src/f5.bin", "/src/f6.bin"}, Dirs: []string{"/src/sub"}},
		{Old: before[1], Dirs: []string{"/"}, Gone: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Old.ID != w.Old.ID || g.Old.Original != w.Old.Original || g.New != w.New || g.Gone != w.Gone || !slices.Equal(g.Files, w.Files) || !slices.Equal(g.Dirs, w.Dirs) {
			t.Errorf("%d: got %+v, want %+v", i, g, w)
		}
	}
}
