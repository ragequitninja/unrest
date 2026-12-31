package docker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// version is the API spoken: Docker 25's, the oldest that Docker 29.0 takes,
// and one that Unraid 7.2's Docker 27 has.
const version = "/v1.44"

// scripts is where Unraid's Docker manager has its own.
const scripts = "/usr/local/emhttp/plugins/dynamix.docker.manager/scripts"

// Client is Docker on its socket.
type Client struct {
	http *http.Client
	// scripts is where Make's and Rebuild's are.
	scripts string
}

// New is the Docker listening on socket.
func New(socket string) *Client {
	return &Client{scripts: scripts, http: &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}}
}

func (c *Client) ask(ctx context.Context, method, path string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+version+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ECONNREFUSED):
		return nil, fmt.Errorf("%w: %w", ErrOff, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrDown, err)
	case resp.StatusCode < 400:
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	var e struct{ Message string }
	_ = json.NewDecoder(resp.Body).Decode(&e)
	if resp.StatusCode == http.StatusNotFound && strings.HasPrefix(e.Message, "No such container") {
		return nil, ErrMissing
	}
	return nil, errors.New(cmp.Or(strings.TrimSpace(e.Message), resp.Status))
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	resp, err := c.ask(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func at(name, what string) string { return "/containers/" + url.PathEscape(name) + what }

// Containers implements Engine.
func (c *Client) Containers(ctx context.Context) ([]Container, error) {
	var list []struct {
		ID         string `json:"Id"`
		Names      []string
		Image      string
		State      string
		Labels     map[string]string
		HostConfig struct{ NetworkMode string }
		Mounts     []struct {
			Type, Name, Source, Destination string
			RW                              bool
		}
	}
	if err := c.call(ctx, http.MethodGet, "/containers/json?all=1", nil, &list); err != nil {
		return nil, err
	}
	var out []Container
	for _, l := range list {
		name := ""
		for _, n := range l.Names {
			// Another container's link to it has two slashes.
			if n = strings.TrimPrefix(n, "/"); !strings.Contains(n, "/") {
				name = n
			}
		}
		// Unraid leaves the dead ones out too: they can't be used.
		if name == "" || l.State == "dead" || l.State == "removing" {
			continue
		}
		ct := Container{ID: l.ID, Name: name, Image: l.Image, Running: l.State == "running" || l.State == "restarting", Paused: l.State == "paused",
			Network: l.HostConfig.NetworkMode, Labels: l.Labels}
		for _, m := range l.Mounts {
			ct.Mounts = append(ct.Mounts, Mount{Type: m.Type, Name: m.Name, Source: m.Source, Target: m.Destination, ReadOnly: !m.RW})
		}
		out = append(out, ct)
	}
	return out, nil
}

// Volumes implements Engine.
func (c *Client) Volumes(ctx context.Context) ([]Volume, error) {
	var l struct{ Volumes []Volume }
	err := c.call(ctx, http.MethodGet, "/volumes", nil, &l)
	return l.Volumes, err
}

// Networks implements Engine.
func (c *Client) Networks(ctx context.Context) ([]string, error) {
	var l []struct{ Name string }
	if err := c.call(ctx, http.MethodGet, "/networks", nil, &l); err != nil {
		return nil, err
	}
	var out []string
	for _, n := range l {
		out = append(out, n.Name)
	}
	return out, nil
}

// Inspect implements Engine.
func (c *Client) Inspect(ctx context.Context, names []string) ([]byte, error) {
	out := []json.RawMessage{}
	for _, n := range names {
		var one json.RawMessage
		if err := c.call(ctx, http.MethodGet, at(n, "/json"), nil, &one); err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return json.Marshal(out)
}

type inspected struct {
	ID    string `json:"Id"`
	State struct {
		Running, Paused bool
		StartedAt       string
		Pid, ExitCode   int
		Health          *struct{ Status string }
	}
	Config          struct{ StopTimeout *int }
	NetworkSettings struct{ Networks map[string]struct{} }
}

// Look implements Engine.
func (c *Client) Look(ctx context.Context, name string) (State, error) {
	var i inspected
	if err := c.call(ctx, http.MethodGet, at(name, "/json"), nil, &i); err != nil {
		return State{}, err
	}
	s := State{ID: i.ID, Running: i.State.Running && !i.State.Paused, Paused: i.State.Paused, Started: i.State.StartedAt,
		ExitCode: i.State.ExitCode}
	if t := i.Config.StopTimeout; t != nil {
		// 0 is to be killed at once, which leaves no time to write anything.
		s.StopLimit = time.Duration(cmp.Or(*t, 1)) * time.Second
	}
	if strings.HasPrefix(s.Started, "0001-") {
		s.Started = ""
	}
	if i.State.Health != nil && i.State.Health.Status != "none" {
		s.Health = i.State.Health.Status
	}
	return s, nil
}

// HasImage implements Engine.
func (c *Client) HasImage(ctx context.Context, image string) (bool, error) {
	if !strings.Contains(image[strings.LastIndex(image, "/")+1:], ":") {
		// The filter takes one without a tag to be any.
		image += ":latest"
	}
	filter, err := json.Marshal(map[string][]string{"reference": {image}})
	if err != nil {
		return false, err
	}
	var l []struct{}
	err = c.call(ctx, http.MethodGet, "/images/json?filters="+url.QueryEscape(string(filter)), nil, &l)
	return len(l) > 0, err
}

// followed are the events that change what Containers says. A health check
// makes three others each time.
const followed = `{"type":["container"],"event":["create","start","die","destroy","rename","pause","unpause"]}`

// Follow implements Engine.
func (c *Client) Follow(ctx context.Context, changed func()) error {
	resp, err := c.ask(ctx, http.MethodGet, "/events?filters="+url.QueryEscape(followed), nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	changed()
	for d := json.NewDecoder(resp.Body); ; {
		var e json.RawMessage
		if err := d.Decode(&e); err != nil {
			return cmp.Or(ctx.Err(), ErrDown)
		}
		changed()
	}
}

// Stop implements Engine.
func (c *Client) Stop(ctx context.Context, name string, limit time.Duration) error {
	return c.call(ctx, http.MethodPost, at(name, "/stop?t="+strconv.Itoa(int(limit.Seconds()))), nil, nil)
}

// Start implements Engine.
func (c *Client) Start(ctx context.Context, name string) error {
	if err := c.call(ctx, http.MethodPost, at(name, "/start"), nil, nil); err != nil {
		return err
	}
	var i inspected
	if err := c.call(ctx, http.MethodGet, at(name, "/json"), nil, &i); err == nil && i.State.Pid > 0 {
		for n := range i.NetworkSettings.Networks {
			route(ctx, i.State.Pid, n)
		}
	}
	return nil
}

// Remove implements Engine.
func (c *Client) Remove(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodDelete, at(name, "?force=1"), nil, nil)
}

// Exec implements Engine.
func (c *Client) Exec(ctx context.Context, name, command string, out io.Writer) error {
	var made struct {
		ID string `json:"Id"`
	}
	err := c.call(ctx, http.MethodPost, at(name, "/exec"), map[string]any{"Cmd": []string{"sh", "-c", command}, "AttachStdout": true, "AttachStderr": true}, &made)
	if err != nil {
		return err
	}
	resp, err := c.ask(ctx, http.MethodPost, "/exec/"+made.ID+"/start", map[string]any{"Detach": false, "Tty": false})
	if err != nil && ctx.Err() == nil {
		return err
	}
	if err == nil {
		defer func() { _ = resp.Body.Close() }()
		if err := unframe(out, resp.Body); err != nil && ctx.Err() == nil {
			return fmt.Errorf("Docker stopped telling how it goes: %w", err)
		}
	}
	late := ctx.Err()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var ended struct {
		Running     bool
		ExitCode    int
		Pid         int
		ContainerID string
	}
	if err := c.call(ctx, http.MethodGet, "/exec/"+made.ID+"/json", nil, &ended); err != nil {
		return cmp.Or(late, err)
	}
	switch {
	case late != nil:
		if ended.Running {
			end(ended.Pid, ended.ContainerID)
		}
		return late
	case ended.ExitCode != 0:
		return fmt.Errorf("it ended with code %d", ended.ExitCode)
	}
	return nil
}

// unframe writes what a command said to out: Docker puts eight bytes before
// each piece, the last four its length.
func unframe(out io.Writer, in io.Reader) error {
	var head [8]byte
	for {
		if _, err := io.ReadFull(in, head[:]); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if _, err := io.CopyN(out, in, int64(binary.BigEndian.Uint32(head[4:]))); err != nil {
			return err
		}
	}
}

// end kills a command run in a container, which Docker has no way to do, with
// all it started: it leads a process group of its own. The process has to be
// the container's, as its number is Docker's, whose processes may not be ours.
func end(pid int, container string) {
	if pid <= 1 || !inside(pid, container) {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	time.Sleep(2 * time.Second)
	if inside(pid, container) {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func inside(pid int, container string) bool {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup"))
	return err == nil && container != "" && strings.Contains(string(b), container)
}

// Make implements Engine.
func (c *Client) Make(ctx context.Context, name string, out io.Writer) error {
	return c.script(ctx, "update_container", name, out)
}

// Rebuild implements Engine.
func (c *Client) Rebuild(ctx context.Context, name string, out io.Writer) error {
	return c.script(ctx, "rebuild_container", name, out)
}

// script runs one of the Docker manager's. When ctx is done only the script is
// ended: the docker command it may be waiting for goes on.
func (c *Client) script(ctx context.Context, script, name string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, filepath.Join(c.scripts, script), name)
	cmd.Dir, cmd.Stdout, cmd.Stderr = "/", out, out
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/sbin:/sbin:/usr/local/bin:/usr/bin:/bin", "HOME=/root", "LANG=en_US.UTF-8"}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("Unraid's %s script failed: %w", script, err)
	}
	return ctx.Err()
}

var _ Engine = (*Client)(nil)
