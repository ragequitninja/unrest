// Package cli is the commands for a console without the webGui, and the one
// the array's event scripts run. They talk to the daemon on its socket.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/ragequitninja/unrest/internal/product"
)

const prefix = "/v1"

// CLI is the commands.
type CLI struct {
	Out io.Writer
	// Socket is the daemon's.
	Socket string
	client *http.Client
	base   string
	// loc is the zone times are shown in.
	loc *time.Location
}

// New writes to out.
func New(out io.Writer) *CLI {
	c := &CLI{Out: out, base: "http://daemon", loc: time.Local}
	c.client = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", c.Socket)
		},
	}}
	return c
}

const runUsage = "usage: " + product.Name + " run BACKUP, or several"

// Commands are the commands, for the root command.
func (c *CLI) Commands() []*cli.Command {
	return []*cli.Command{
		{Name: "status", Usage: "what is running, what waits its turn, and what needs attention", Action: action(c.status)},
		{Name: "backups", Usage: "your backups: where each goes, how it last went, when it runs next", Action: action(c.backups)},
		{
			Name: "run", Usage: "back up now, by name, and make the copies that follow", ArgsUsage: "BACKUP...",
			Action: func(ctx context.Context, cmd *cli.Command) error { return c.run(ctx, cmd.Args().Slice()) },
		},
		{Name: "stop", Usage: "stop what is running; the next run carries on from there", Action: action(c.stop)},
		{
			Name: "activity", Usage: "what ran lately, newest first",
			Flags:  []cli.Flag{&cli.IntFlag{Name: "limit", Value: 20, Usage: "how many runs"}},
			Action: func(ctx context.Context, cmd *cli.Command) error { return c.activity(ctx, cmd.Int("limit")) },
		},
		{Name: "destinations", Usage: "where backups go, and whether each can be reached", Action: action(c.destinations)},
		{Name: "pause", Usage: "pause backups and copies on schedule", Action: c.setting("pause",
			"Backups are paused: nothing runs on schedule until you resume them.")},
		{Name: "resume", Usage: "let backups and copies on schedule run again", Action: c.setting("resume",
			"Backups run on schedule again.")},
		{
			Name: "event", Usage: "tell the daemon of an event of the array, as emhttp's scripts do", ArgsUsage: "NAME", Hidden: true,
			Action: func(ctx context.Context, cmd *cli.Command) error { return c.event(ctx, cmd.Args().First()) },
		},
	}
}

func action(f func(context.Context) error) cli.ActionFunc {
	return func(ctx context.Context, _ *cli.Command) error { return f(ctx) }
}

// setting asks for /settings/<op> and says said once it is done.
func (c *CLI) setting(op, said string) cli.ActionFunc {
	return func(ctx context.Context, _ *cli.Command) error {
		if err := c.do(ctx, "POST", "/settings/"+op, nil, nil); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(c.Out, said)
		return nil
	}
}

var errDown = errors.New("the backup daemon isn't answering")

// event reports name. A daemon that isn't there has nothing open under /mnt.
func (c *CLI) event(ctx context.Context, name string) error {
	err := c.do(ctx, "POST", "/array/events/"+url.PathEscape(name), nil, nil)
	if errors.Is(err, errDown) {
		return nil
	}
	return err
}

func (c *CLI) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+prefix+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errDown, err)
	}
	if resp.StatusCode >= 400 {
		defer func() { _ = resp.Body.Close() }()
		var p struct {
			Detail string `json:"detail"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&p)
		if p.Detail != "" {
			return nil, errors.New(p.Detail)
		}
		return nil, errors.New(resp.Status)
	}
	return resp, nil
}

func (c *CLI) do(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// run is a Run as the command shows it.
type run struct {
	ID              string     `json:"id"`
	Kind            string     `json:"kind"`
	State           string     `json:"state"`
	JobName         string     `json:"job_name"`
	DestinationName string     `json:"destination_name"`
	FromName        string     `json:"from_name"`
	Queued          time.Time  `json:"queued"`
	Started         *time.Time `json:"started"`
	Finished        *time.Time `json:"finished"`
	Detail          string     `json:"detail"`
	Progress        *struct {
		Permille int `json:"permille"`
	} `json:"progress"`
}

func (r run) title() string {
	switch r.Kind {
	case "backup":
		return r.JobName
	case "copy":
		if r.JobName != "" {
			return r.JobName
		}
		return "Copy from " + r.FromName + " to " + r.DestinationName
	case "tidy":
		return "Pruning " + r.DestinationName
	case "check":
		return "Checking " + r.DestinationName
	case "restore":
		return "Restoring from " + r.DestinationName
	case "repair":
		return "Repairing " + r.DestinationName
	case "pause":
		return "Backups paused"
	case "resume":
		return "Backups resumed"
	}
	return r.Kind
}

func (r run) word() string {
	switch r.State {
	case "running":
		if r.Progress != nil {
			return fmt.Sprintf("Running, %d%%", r.Progress.Permille/10)
		}
		return "Running"
	case "queued":
		return "Waiting its turn"
	case "waiting":
		return "Waiting"
	case "done":
		return "Done"
	case "warnings":
		return "Done with warnings"
	case "failed":
		return "Failed"
	case "stopped":
		return "Stopped"
	}
	return r.State
}

func (c *CLI) runs(ctx context.Context) ([]run, error) {
	var list struct {
		Runs []run `json:"runs"`
	}
	err := c.do(ctx, "GET", "/runs", nil, &list)
	return list.Runs, err
}

func (c *CLI) status(ctx context.Context) error {
	runs, err := c.runs(ctx)
	if err != nil {
		return err
	}
	var st struct {
		Paused    bool `json:"paused"`
		Attention []struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"attention"`
	}
	if err := c.do(ctx, "GET", "/status", nil, &st); err != nil {
		return err
	}
	if len(runs) == 0 {
		_, _ = fmt.Fprintln(c.Out, "Nothing is running.")
	}
	tw := tabwriter.NewWriter(c.Out, 0, 4, 2, ' ', 0)
	for _, r := range runs {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", r.title(), r.word(), r.Detail)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if st.Paused {
		_, _ = fmt.Fprintln(c.Out, "Backups are paused: nothing runs on schedule.")
	}
	for _, a := range st.Attention {
		_, _ = fmt.Fprintf(c.Out, "\n%s\n  %s\n", a.Title, a.Text)
	}
	return nil
}

type backup struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	DestinationID string     `json:"destination_id"`
	NotRunning    string     `json:"not_running"`
	NextRun       *time.Time `json:"next_run"`
	LastRun       *run       `json:"last_run"`
}

func (c *CLI) listBackups(ctx context.Context) ([]backup, error) {
	var list struct {
		Backups []backup `json:"backups"`
	}
	err := c.do(ctx, "GET", "/backups", nil, &list)
	return list.Backups, err
}

func (c *CLI) backups(ctx context.Context) error {
	bs, err := c.listBackups(ctx)
	if err != nil {
		return err
	}
	if len(bs) == 0 {
		_, _ = fmt.Fprintln(c.Out, "There are no backups yet. Set one up on the Unrest page.")
		return nil
	}
	var ds struct {
		Destinations []destination `json:"destinations"`
	}
	if err := c.do(ctx, "GET", "/destinations", nil, &ds); err != nil {
		return err
	}
	names := map[string]string{}
	for _, d := range ds.Destinations {
		names[d.ID] = d.Name
	}
	tw := tabwriter.NewWriter(c.Out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "BACKUP\tTO\tLAST RUN\tNEXT RUN")
	for _, b := range bs {
		last, next := "Never", ""
		if b.LastRun != nil {
			last = b.LastRun.word()
			if b.LastRun.Finished != nil {
				last += ", " + c.when(*b.LastRun.Finished)
			}
		}
		switch {
		case b.NotRunning == "nothing_included":
			next = "Includes nothing yet"
		case b.NotRunning == "no_destination":
			next = "Goes nowhere yet"
		case b.NextRun != nil:
			next = c.when(*b.NextRun)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", b.Name, names[b.DestinationID], last, next)
	}
	return tw.Flush()
}

func (c *CLI) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(runUsage)
	}
	bs, err := c.listBackups(ctx)
	if err != nil {
		return err
	}
	var ids []string
	for _, a := range args {
		i := -1
		for j, b := range bs {
			if strings.EqualFold(b.Name, a) || b.ID == a {
				i = j
			}
		}
		if i < 0 {
			return fmt.Errorf("there is no backup called %s", a)
		}
		ids = append(ids, bs[i].ID)
	}
	var out struct {
		Runs []run `json:"runs"`
	}
	if err := c.do(ctx, "POST", "/backups/run", map[string]any{"backup_ids": ids}, &out); err != nil {
		return err
	}
	for _, r := range out.Runs {
		_, _ = fmt.Fprintf(c.Out, "%s: %s\n", r.title(), strings.ToLower(r.word()))
	}
	_, _ = fmt.Fprintln(c.Out, product.Name+" status shows how it goes.")
	return nil
}

func (c *CLI) stop(ctx context.Context) error {
	runs, err := c.runs(ctx)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.State == "running" {
			if err := c.do(ctx, "POST", "/runs/"+url.PathEscape(r.ID)+"/stop", nil, nil); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(c.Out, "Stopping %s. What waited its turn behind it won't run now.\n", r.title())
			return nil
		}
	}
	return errors.New("nothing is running")
}

func (c *CLI) activity(ctx context.Context, limit int) error {
	var page struct {
		Runs []run `json:"runs"`
	}
	if err := c.do(ctx, "GET", "/activity?limit="+strconv.Itoa(limit), nil, &page); err != nil {
		return err
	}
	if len(page.Runs) == 0 {
		_, _ = fmt.Fprintln(c.Out, "Nothing has run yet.")
		return nil
	}
	tw := tabwriter.NewWriter(c.Out, 0, 4, 2, ' ', 0)
	for _, r := range page.Runs {
		at := r.Queued
		switch {
		case r.Finished != nil:
			at = *r.Finished
		case r.Started != nil:
			at = *r.Started
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", c.when(at), r.title(), r.word(), r.Detail)
	}
	return tw.Flush()
}

type destination struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Problem string `json:"problem"`
}

var destWords = map[string]string{
	"ready":            "Ready",
	"receiving_backup": "Receiving a backup",
	"receiving_copy":   "Receiving a copy",
	"copying_from":     "Being copied from",
	"restoring_from":   "Being restored from",
	"checking":         "Being checked",
	"tidying":          "Being pruned",
	"repairing":        "Being repaired",
	"away":             "Away",
	"unreachable":      "Can't be reached",
	"not_confirmed":    "Waiting for you to confirm its recovery key is saved",
}

func (c *CLI) destinations(ctx context.Context) error {
	var list struct {
		Destinations []destination `json:"destinations"`
	}
	if err := c.do(ctx, "GET", "/destinations", nil, &list); err != nil {
		return err
	}
	if len(list.Destinations) == 0 {
		_, _ = fmt.Fprintln(c.Out, "There are no destinations yet. Add one on the Unrest page.")
		return nil
	}
	tw := tabwriter.NewWriter(c.Out, 0, 4, 2, ' ', 0)
	for _, d := range list.Destinations {
		word := destWords[d.State]
		if d.Problem != "" {
			word += ": " + d.Problem
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", d.Name, word)
	}
	return tw.Flush()
}

// when is t on this server's clock: "today at 03:00", "Mon 23 Nov at 03:00".
func (c *CLI) when(t time.Time) string {
	t = t.In(c.loc)
	now := time.Now().In(c.loc)
	if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return "today at " + t.Format("15:04")
	}
	return t.Format("Mon 2 Jan") + " at " + t.Format("15:04")
}
