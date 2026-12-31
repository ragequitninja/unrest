package restic

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
)

func TestFake(t *testing.T) {
	ctx := context.Background()
	f := &Fake{Files: map[string]string{"/mnt/user/docs/a.txt": "one", "/mnt/user/docs/sub/b.txt": "bee"}}
	a := Repo{Dir: "/a", PasswordFile: "/k/a"}
	b := Repo{Dir: "/b", PasswordFile: "/k/b"}

	if _, err := f.Open(ctx, a); KindOf(err) != NoRepository {
		t.Errorf("open missing: %v", err)
	}
	id, _ := f.Init(ctx, a)
	if got, err := f.Open(ctx, a); err != nil || got != id {
		t.Errorf("open %q %v", got, err)
	}
	if _, err := f.Open(ctx, Repo{Dir: "/a", PasswordFile: "/k/other"}); KindOf(err) != WrongPassword {
		t.Errorf("wrong password: %v", err)
	}

	tags := []string{"backup:1", "share:docs"}
	for range 3 {
		if _, err := f.Backup(ctx, a, []string{"/mnt/user/docs"}, BackupOptions{Tags: tags}, nil); err != nil {
			t.Fatal(err)
		}
	}
	snaps, _ := f.Snapshots(ctx, a, []string{"backup:1"})
	nodes, _ := f.Ls(ctx, a, snaps[0].ID, "/mnt/user/docs")
	if len(snaps) != 3 || snaps[0].Files != 2 || len(nodes) != 2 || nodes[0].Name != "a.txt" || nodes[1].Type != "dir" {
		t.Errorf("snapshots %+v, ls %+v", snaps, nodes)
	}
	var out bytes.Buffer
	if err := f.Dump(ctx, a, snaps[0].ID, "/mnt/user/docs/a.txt", &out, ""); err != nil || out.String() != "one" {
		t.Errorf("dump %q %v", out.String(), err)
	}

	if _, err := f.InitFrom(ctx, b, a); err != nil {
		t.Fatal(err)
	}
	copied, _ := f.Copy(ctx, a, b, CopyOptions{Tags: []string{"backup:1"}}, nil)
	again, _ := f.Copy(ctx, a, b, CopyOptions{}, nil)
	if len(copied) != 3 || len(again) != 0 {
		t.Errorf("copied %d then %d", len(copied), len(again))
	}

	if err := f.ForgetSnapshots(ctx, a, []string{snaps[0].ID, snaps[1].ID}); err != nil {
		t.Fatal(err)
	}
	if left, _ := f.Snapshots(ctx, a, nil); len(left) != 1 || left[0].ID != snaps[2].ID {
		t.Errorf("left %+v", left)
	}

	boom := errors.New("boom")
	f.Fail = func(op string, _ Repo) error {
		if op == "prune" {
			return boom
		}
		return nil
	}
	if _, err := f.Prune(ctx, a, PruneOptions{}); !errors.Is(err, boom) {
		t.Errorf("prune %v", err)
	}
	if c := f.Calls(); !slices.Contains(c, "prune local:/a") || c[0] != "open local:/a" {
		t.Errorf("calls %q", c)
	}
}

func TestFakeRepair(t *testing.T) {
	ctx := context.Background()
	f := &Fake{Files: map[string]string{"/mnt/user/docs/a.txt": "one", "/mnt/user/docs/b.txt": "bee"}, Packs: map[string][]string{"p1": {"/mnt/user/docs/a.txt"}}}
	a, b := Repo{Dir: "/a"}, Repo{Dir: "/b"}
	_, _ = f.Init(ctx, a)
	_, _ = f.Init(ctx, b)
	_, _ = f.Backup(ctx, a, []string{"/mnt/user/docs"}, BackupOptions{}, nil)
	_, _ = f.Copy(ctx, a, b, CopyOptions{}, nil)
	f.Break(a, "p1")

	c, _ := f.Check(ctx, a, 100)
	found, _ := f.FindPacks(ctx, a, c.BrokenPacks)
	if !c.Damaged() || len(found) != 1 || found[0].Path != "/mnt/user/docs/a.txt" {
		t.Fatalf("check %+v, found %+v", c, found)
	}
	reps, _ := repair(ctx, f, a, c)
	if len(reps) != 1 || reps[0].New == "" || !slices.Equal(reps[0].Files, []string{"/mnt/user/docs/a.txt"}) {
		t.Fatalf("repair %+v", reps)
	}
	if c, _ := f.Check(ctx, a, 100); c.Damaged() {
		t.Errorf("after repair %+v", c)
	}
	inB, _ := f.Snapshots(ctx, b, nil)
	if !inB[0].SameAs(reps[0].Old) {
		t.Fatalf("%+v is not %+v", inB[0], reps[0].Old)
	}
	if got, _ := f.Copy(ctx, b, a, CopyOptions{Snapshots: []string{inB[0].ID}}, nil); len(got) != 1 {
		t.Errorf("copied back %+v", got)
	}
}
