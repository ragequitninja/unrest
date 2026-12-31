package restic

import (
	"context"
	"strconv"
)

// Forget has restic apply keep itself, to hold Policy against.
func (e *Exec) Forget(ctx context.Context, r Repo, tags []string, k Keep, dryRun bool) ([]ForgetGroup, error) {
	args, err := forgetArgs(tags, k, dryRun)
	if err != nil {
		return nil, err
	}
	var v []jsonForgetGroup
	if _, err := e.ask(ctx, job{words: "forget", repo: &r, background: true, args: args}, &v); err != nil {
		return nil, err
	}
	return forgetGroups(v), nil
}

func forgetArgs(tags []string, k Keep, dryRun bool) ([]string, error) {
	args, err := tagFlags(tags)
	if err != nil {
		return nil, err
	}
	// Grouping by tags keeps a backup's history in one group when its paths
	// or the server's name change.
	args = append(args, "--group-by=tags")
	for _, p := range []struct {
		flag string
		n    int
	}{{"last", k.Last}, {"hourly", k.Hourly}, {"daily", k.Daily}, {"weekly", k.Weekly}, {"monthly", k.Monthly}, {"yearly", k.Yearly}} {
		if p.n > 0 {
			args = append(args, "--keep-"+p.flag+"="+strconv.Itoa(p.n))
		}
	}
	for _, p := range []struct{ flag, d string }{
		{"within", k.Within}, {"within-weekly", k.WithinWeekly}, {"within-monthly", k.WithinMonthly}, {"within-yearly", k.WithinYearly},
	} {
		if p.d == "" {
			continue
		}
		if _, err := parseDuration(p.d); err != nil {
			return nil, err
		}
		args = append(args, "--keep-"+p.flag+"="+p.d)
	}
	if dryRun {
		args = append(args, "--dry-run")
	}
	return args, nil
}

type jsonForgetGroup struct {
	Tags    []string       `json:"tags"`
	Keep    []jsonSnapshot `json:"keep"`
	Remove  []jsonSnapshot `json:"remove"`
	Reasons []struct {
		Snapshot jsonSnapshot `json:"snapshot"`
		Matches  []string     `json:"matches"`
	} `json:"reasons"`
}

func forgetGroups(v []jsonForgetGroup) []ForgetGroup {
	out := make([]ForgetGroup, 0, len(v))
	for _, g := range v {
		why := map[string][]string{}
		for _, r := range g.Reasons {
			why[r.Snapshot.ID] = r.Matches
		}
		fg := ForgetGroup{Tags: g.Tags}
		for _, s := range g.Keep {
			fg.Keep = append(fg.Keep, Kept{Snapshot: s.snapshot(), Reasons: why[s.ID]})
		}
		for _, s := range g.Remove {
			fg.Remove = append(fg.Remove, s.snapshot())
		}
		out = append(out, fg)
	}
	return out
}
