package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// real is the Docker of a throwaway server, for which UNREST_TEST_DOCKER
// has to be set: these tests make and remove containers called ub-test-*, and
// restart nothing.
func real(t *testing.T) *Client {
	if os.Getenv("UNREST_TEST_DOCKER") == "" {
		t.Skip("UNREST_TEST_DOCKER isn't set")
	}
	return New("/var/run/docker.sock")
}

func run(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v\n%s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

// box makes a container from args, and removes it when the test ends.
func box(t *testing.T, how, name string, args ...string) string {
	t.Helper()
	_ = exec.Command("docker", "rm", "-f", name).Run()
	id := run(t, append([]string{how, "--name", name}, args...)...)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", name).Run() })
	return id[strings.LastIndex(id, "\n")+1:]
}

const image = "alpine:3.22"

func TestRealList(t *testing.T) {
	c := real(t)
	run(t, "volume", "create", "--label", "x=y", "--opt", "type=tmpfs", "--opt", "device=tmpfs", "ub-test-vol")
	t.Cleanup(func() { _ = exec.Command("docker", "volume", "rm", "-f", "ub-test-vol").Run() })
	a := box(t, "run", "ub-test-a", "-d", "-l", "net.unraid.docker.managed=dockerman", "-v", "/mnt/user/appdata/a:/config", "-v", "/mnt/user/appdata:/all:ro,rslave", "-v", "ub-test-vol:/vol", "-v", "/anonymous",
		image, "sleep", "600")
	box(t, "run", "ub-test-b", "-d", "--network", "container:ub-test-a", image, "sleep", "600")
	run(t, "pause", "ub-test-b")
	box(t, "create", "ub-test-c", "--network", "host", image)
	l, err := c.Containers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Container{}
	for _, x := range l {
		by[x.Name] = x
	}
	x := by["ub-test-a"]
	if !x.Running || x.ID != a || x.Network != "bridge" && x.Network != "default" || x.Labels["net.unraid.docker.managed"] != "dockerman" || x.Image != image || len(x.Mounts) != 4 {
		t.Errorf("a: %+v", x)
	}
	for _, m := range x.Mounts {
		switch m.Target {
		case "/config":
			if m.Type != "bind" || m.Source != "/mnt/user/appdata/a" || m.ReadOnly {
				t.Errorf("%+v", m)
			}
		case "/all":
			if m.Source != "/mnt/user/appdata" || !m.ReadOnly {
				t.Errorf("%+v", m)
			}
		case "/vol":
			if m.Type != "volume" || m.Name != "ub-test-vol" || !strings.HasPrefix(m.Source, "/var/lib/docker/volumes/ub-test-vol") {
				t.Errorf("%+v", m)
			}
		case "/anonymous":
			if m.Type != "volume" || len(m.Name) != 64 {
				t.Errorf("%+v", m)
			}
		}
	}
	if x := by["ub-test-b"]; x.Running || !x.Paused || x.Network != "container:"+a {
		t.Errorf("b: %+v", x)
	}
	if x := by["ub-test-c"]; x.Running || x.Network != "host" {
		t.Errorf("c: %+v", x)
	}
	vs, err := c.Volumes(t.Context())
	if i := slices.IndexFunc(vs, func(v Volume) bool { return v.Name == "ub-test-vol" }); err != nil || i < 0 || vs[i].Driver != "local" || vs[i].Options["type"] != "tmpfs" {
		t.Errorf("volumes: %+v %v", vs, err)
	}
	ns, err := c.Networks(t.Context())
	if err != nil || !slices.Contains(ns, "bridge") || !slices.Contains(ns, "host") || !slices.Contains(ns, "none") {
		t.Errorf("networks: %v %v", ns, err)
	}
	b, err := c.Inspect(t.Context(), []string{"ub-test-a", "ub-test-b"})
	var is []struct{ Name string }
	if err != nil || json.Unmarshal(b, &is) != nil || len(is) != 2 || is[1].Name != "/ub-test-b" {
		t.Errorf("inspect: %s %v", b, err)
	}
	for img, want := range map[string]bool{image: true, "alpine": false, "ub-test/none": false} {
		if has, err := c.HasImage(t.Context(), img); err != nil || has != want {
			t.Errorf("%s: %v %v", img, has, err)
		}
	}
}

func TestRealLook(t *testing.T) {
	c := real(t)
	id := box(t, "create", "ub-test-l", "--stop-timeout", "77", "--health-cmd", "true", "--health-interval", "1s", image, "sh", "-c", "sleep 3; exit 3")
	s, err := c.Look(t.Context(), "ub-test-l")
	if err != nil || s.ID != id || s.Running || s.Started != "" || s.StopLimit != 77*time.Second {
		t.Errorf("created: %+v %v", s, err)
	}
	if err := c.Start(t.Context(), "ub-test-l"); err != nil {
		t.Fatal(err)
	}
	s, _ = c.Look(t.Context(), "ub-test-l")
	if !s.Running || s.Started == "" || s.Health != "starting" {
		t.Errorf("started: %+v", s)
	}
	if err := c.Start(t.Context(), "ub-test-l"); err != nil {
		t.Errorf("starting it twice: %v", err)
	}
	time.Sleep(2 * time.Second)
	if s, _ := c.Look(t.Context(), "ub-test-l"); s.Health != "healthy" {
		t.Errorf("health: %+v", s)
	}
	time.Sleep(2 * time.Second)
	n, _ := c.Look(t.Context(), "ub-test-l")
	if n.Running || n.ExitCode != 3 || n.Started != s.Started {
		t.Errorf("ended: %+v", n)
	}
	_ = c.Start(t.Context(), "ub-test-l")
	if n, _ := c.Look(t.Context(), "ub-test-l"); n.Started == s.Started {
		t.Error("started again at the same time")
	}
	if _, err := c.Look(t.Context(), "ub-test-none"); !errors.Is(err, ErrMissing) {
		t.Errorf("missing: %v", err)
	}
	if err := c.Stop(t.Context(), "ub-test-none", time.Second); !errors.Is(err, ErrMissing) {
		t.Errorf("stopping none: %v", err)
	}
	if err := New("/var/run/none.sock").Start(t.Context(), "x"); !errors.Is(err, ErrDown) {
		t.Errorf("no socket: %v", err)
	}
	box(t, "create", "ub-test-bad", image, "/no/such/file")
	if err := c.Start(t.Context(), "ub-test-bad"); err == nil || errors.Is(err, ErrDown) || errors.Is(err, ErrMissing) {
		t.Errorf("a container that can't start: %v", err)
	} else {
		t.Log(err)
	}
}

// slowly stops 4 seconds after it is asked to.
var slowly = []string{image, "sh", "-c", "trap 'sleep 4; exit 5' TERM; while :; do sleep 0.1; done"}

func TestRealStop(t *testing.T) {
	c := real(t)
	box(t, "run", "ub-test-s", append([]string{"-d"}, slowly...)...)
	time.Sleep(500 * time.Millisecond)
	if err := c.Stop(t.Context(), "ub-test-s", 20*time.Second); err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Look(t.Context(), "ub-test-s"); s.Running || s.ExitCode != 5 {
		t.Errorf("not given its time: %+v", s)
	}
	if err := c.Stop(t.Context(), "ub-test-s", time.Second); err != nil {
		t.Errorf("stopping it twice: %v", err)
	}
	_ = c.Start(t.Context(), "ub-test-s")
	time.Sleep(500 * time.Millisecond)
	if err := c.Stop(t.Context(), "ub-test-s", time.Second); err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Look(t.Context(), "ub-test-s"); s.ExitCode != 137 {
		t.Errorf("not killed: %+v", s)
	}
}

// TestRealStopGoesOn: Docker stops a container although who asked has gone,
// and also one that was told to start meanwhile.
func TestRealStopGoesOn(t *testing.T) {
	c := real(t)
	box(t, "run", "ub-test-g", append([]string{"-d"}, slowly...)...)
	time.Sleep(500 * time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if err := c.Stop(ctx, "ub-test-g", 20*time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("stop: %v", err)
	}
	t.Logf("starting it while it stops: %v", c.Start(t.Context(), "ub-test-g"))
	time.Sleep(6 * time.Second)
	if s, _ := c.Look(t.Context(), "ub-test-g"); s.Running {
		t.Error("it runs on: halt needn't wait then")
	}
}

func TestRealExec(t *testing.T) {
	c := real(t)
	box(t, "run", "ub-test-e", "-d", image, "sleep", "600")
	var out bytes.Buffer
	if err := c.Exec(t.Context(), "ub-test-e", "echo one; echo two >&2; seq 100000 | tail -1", &out); err != nil || !strings.Contains(out.String(), "one\n") || !strings.Contains(out.String(), "two\n") || !strings.HasSuffix(out.String(), "100000\n") {
		t.Errorf("%q %v", out.String(), err)
	}
	if err := c.Exec(t.Context(), "ub-test-e", "exit 7", &out); err == nil || err.Error() != "it ended with code 7" {
		t.Errorf("code: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	if err := c.Exec(ctx, "ub-test-e", "trap '' TERM; (sleep 301; echo x) | cat", &out); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("late: %v", err)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("it took %v", d)
	}
	time.Sleep(300 * time.Millisecond)
	if top := run(t, "exec", "ub-test-e", "ps"); strings.Contains(top, "301") || !strings.Contains(top, "sleep 600") {
		t.Errorf("still there:\n%s", top)
	}
	run(t, "stop", "-t", "1", "ub-test-e")
	if err := c.Exec(t.Context(), "ub-test-e", "true", &out); err == nil {
		t.Error("a command ran in a stopped container")
	}
}

func TestRealFollow(t *testing.T) {
	c := real(t)
	changed := make(chan struct{}, 100)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- c.Follow(ctx, func() { changed <- struct{}{} }) }()
	next := func(what string) {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(5 * time.Second):
			t.Fatalf("not told: %s", what)
		}
	}
	next("that it follows")
	box(t, "run", "ub-test-f", "-d", image, "sleep", "600")
	next("created")
	next("started")
	run(t, "exec", "ub-test-f", "true")
	time.Sleep(300 * time.Millisecond)
	if len(changed) != 0 {
		t.Error("told of a command")
	}
	run(t, "kill", "ub-test-f")
	next("died")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
}
