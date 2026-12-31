package apps

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/docker"
)

var errFake = errors.New("it was told to fail")

func fails(calls ...string) func(string) error {
	return func(c string) error {
		for _, f := range calls {
			if c == f {
				return errFake
			}
		}
		return nil
	}
}

// hold backs app up as how says, with during done meanwhile.
func (w *world) hold(id string, how How, during func()) (err, start error) {
	w.t.Helper()
	called := false
	err, start = w.Hold(w.t.Context(), id, how, w, func(context.Context) error {
		called = true
		if during != nil {
			during()
		}
		return nil
	})
	if !called {
		w.t.Error("it wasn't read")
	}
	return err, start
}

func none(t *testing.T, errs ...error) {
	t.Helper()
	if err := errors.Join(errs...); err != nil {
		t.Error(err)
	}
}

func says(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Errorf("got %v, want %q", err, text)
	}
}

func TestHold(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	err, start := w.hold("container:app", How{Mode: Stop}, func() {
		w.running()
		if !strings.Contains(w.read("/var/run/held.json"), `"app"`) {
			t.Error("it isn't written down")
		}
		if l := w.Left(); l != nil {
			t.Errorf("a run of now left %v", l)
		}
	})
	none(t, err, start)
	w.running("app")
	w.calls("stop app", "start app")
	w.free()
}

// TestHoldWritesFirst: an app is written down before it is stopped, and isn't
// stopped when it can't be.
func TestHoldWritesFirst(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.d.Fail = func(c string) error {
		if c == "stop app" && !strings.Contains(w.read("/var/run/held.json"), `"app"`) {
			t.Error("stopped before it was written down")
		}
		return nil
	}
	err, start := w.hold("container:app", How{Mode: Stop}, nil)
	none(t, err, start)
	w.dir("/var/run/held.json.new")
	err, start = w.hold("container:app", How{Mode: Stop}, func() { w.running("app") })
	says(t, err, "couldn't be written down")
	none(t, start)
	w.running("app")
}

func TestHoldLeavesStoppedAlone(t *testing.T) {
	w := newWorld(t)
	off, paused := managed("off"), managed("paused")
	off.Running, paused.Running, paused.Paused = false, false, true
	w.has(off, paused)
	for _, id := range []string{"container:off", "container:paused", "container:gone"} {
		err, start := w.hold(id, How{Mode: Stop, Commands: map[string]string{"": "dump"}}, nil)
		none(t, err, start)
	}
	w.running()
	w.calls()
	err, _ := w.hold("container:off", How{Mode: Stop}, func() { _ = w.d.Start(t.Context(), "off") })
	says(t, err, "off was started while it was backed up")
	w.running("off")
}

func TestHoldKeep(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.d.Execed = func(_ context.Context, _, _ string, out io.Writer) error {
		_, _ = io.WriteString(out, "42 tables\n")
		return nil
	}
	err, start := w.hold("container:app", How{Mode: Keep, Commands: map[string]string{"": "dump"}}, func() { w.running("app") })
	none(t, err, start)
	if w.log.String() != "42 tables\n" {
		t.Errorf("log: %q", w.log.String())
	}
	w.d.Execed = func(context.Context, string, string, io.Writer) error { return errors.New("it ended with code 2") }
	err, start = w.hold("container:app", How{Mode: Keep, Commands: map[string]string{"": "dump"}}, nil)
	says(t, err, "app's command before its backup failed: it ended with code 2")
	none(t, start)

	defer func(d time.Duration) { commandLimit = d }(commandLimit)
	commandLimit = 10 * time.Millisecond
	w.d.Execed = func(ctx context.Context, _, _ string, _ io.Writer) error { <-ctx.Done(); return ctx.Err() }
	err, _ = w.hold("container:app", How{Mode: Stop, Commands: map[string]string{"": "dump"}}, func() { w.running() })
	says(t, err, "took longer")
	w.running("app")
	err, _ = w.hold("container:app", How{Mode: Keep, Commands: map[string]string{"other": "dump"}}, nil)
	says(t, err, "no container other")
	w.running("app")
}

// TestCommands: each container's command runs before the stack is stopped, in
// the order the containers start, whatever becomes of the others.
func TestCommands(t *testing.T) {
	w := newWorld(t)
	w.has(service("media", "web", "db:service_started:false"), service("media", "cache", ""), service("media", "db", "cache:service_started:false"))
	stopped := []string{"stop media-web-1", "stop media-db-1", "stop media-cache-1", "start media-cache-1", "start media-db-1", "start media-web-1"}
	how := How{Mode: Stop, Commands: map[string]string{"media-web-1": "c", "media-cache-1": "a", "media-db-1": "b"}}
	err, start := w.hold("media", how, func() { w.running() })
	none(t, err, start)
	w.calls(append([]string{"exec media-cache-1 a", "exec media-db-1 b", "exec media-web-1 c"}, stopped...)...)

	w = newWorld(t)
	w.has(service("media", "web", "db:service_started:false"), service("media", "db", ""))
	w.d.Execed = func(_ context.Context, name, _ string, _ io.Writer) error {
		w.running("media-web-1", "media-db-1")
		if name == "media-db-1" {
			return errors.New("it ended with code 2")
		}
		return nil
	}
	err, start = w.hold("media", How{Mode: Stop, Commands: map[string]string{"media-web-1": "b", "media-db-1": "a"}}, func() { w.running() })
	says(t, err, "media-db-1's command before its backup failed: it ended with code 2")
	none(t, start)
	w.running("media-web-1", "media-db-1")
	err, start = w.hold("media", How{Mode: Keep, Commands: map[string]string{"media-gone-1": "x", "": "a", "media-web-1": "b"}}, nil)
	says(t, err, "The commands in media-db-1 and media-gone-1 before the backup didn't work: ")
	says(t, err, "it has no container media-gone-1 any more")
	none(t, start)
	w.calls("exec media-db-1 a", "exec media-web-1 b", "stop media-web-1", "stop media-db-1", "start media-db-1", "start media-web-1", "exec media-db-1 a", "exec media-web-1 b")
}

// TestCommandsAreCancelled: with the run stopped nothing more is run, and
// nothing is stopped or read.
func TestCommandsAreCancelled(t *testing.T) {
	w := newWorld(t)
	w.has(service("media", "web", "db:service_started:false"), service("media", "db", ""))
	ctx, cancel := context.WithCancel(t.Context())
	w.d.Execed = func(ctx context.Context, _, _ string, _ io.Writer) error { cancel(); return ctx.Err() }
	how := How{Mode: Stop, Commands: map[string]string{"media-web-1": "b", "media-db-1": "a"}}
	err, start := w.Hold(ctx, "media", how, w, func(context.Context) error { t.Error("it was read"); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	none(t, start)
	w.calls("exec media-db-1 a")
}

func TestCommandOutputIsCapped(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.d.Execed = func(_ context.Context, _, _ string, out io.Writer) error {
		for range 100 {
			if n, err := out.Write(make([]byte, 5000)); n != 5000 || err != nil {
				return errors.New("the command is held up")
			}
		}
		return nil
	}
	err, _ := w.hold("container:app", How{Mode: Keep, Commands: map[string]string{"": "dump"}}, nil)
	none(t, err)
	if n := w.log.Len(); n > maxOutput+100 || !strings.HasSuffix(w.log.String(), "is left out.\n") {
		t.Errorf("%d bytes were kept", n)
	}
}

func TestHoldWhenStopFails(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.d.Fail = fails("stop app")
	err, start := w.hold("container:app", How{Mode: Stop}, nil)
	says(t, err, "app couldn't be stopped: it was told to fail")
	none(t, start)
	w.running("app")
	w.free()
}

func TestStartIsTriedAgain(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	n := 0
	w.d.Fail = func(c string) error {
		if n++; c == "start app" && n < 4 {
			return errFake
		}
		return nil
	}
	err, start := w.hold("container:app", How{Mode: Stop}, nil)
	none(t, err, start)
	w.running("app")
	w.free()
}

// TestStartFails: an app that can't be started is told of until its owner has
// seen to it, and isn't started behind their back later.
func TestStartFails(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.d.Fail = fails("start app")
	_, start := w.hold("container:app", How{Mode: Stop}, nil)
	says(t, start, "app couldn't be started again: it was told to fail")
	if l := w.Left(); !reflect.DeepEqual(l, []string{"container:app"}) {
		t.Errorf("left: %v", l)
	}
	if why := w.Why("container:app"); why != "app couldn't be started again: it was told to fail. Start it on the Docker page." || w.Holds("container:app") {
		t.Errorf("why: %q", why)
	}
	w.d.Fail = nil
	w.take("container:app")
	w.running()
	w.again()
	if w.Why("container:app") == "" {
		t.Error("why is forgotten")
	}
	w.take("container:app")
	w.running()
	if len(w.Left()) != 1 {
		t.Error("it is forgotten")
	}
	_ = w.d.Start(t.Context(), "app")
	w.take("container:app")
	if w.Left() != nil {
		t.Error("it runs, and is still told of")
	}
	w.free()
}

// TestHoldAfterFailedStart: a later run stops nothing, and its app left
// stopped before is still told of.
func TestHoldAfterFailedStart(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.d.Fail = fails("start app")
	_, _ = w.hold("container:app", How{Mode: Stop}, nil)
	err, start := w.hold("container:app", How{Mode: Stop}, nil)
	none(t, err, start)
	if len(w.Left()) != 1 {
		t.Error("it is forgotten")
	}
	// Putting its files back tries once more.
	w.d.Fail = nil
	err, start = w.WhileStopped(t.Context(), "container:app", func(context.Context) error { return nil })
	none(t, err, start)
	w.running("app")
	w.free()
}

// TestMeanwhile is what the owner does with an app while it is held.
func TestMeanwhile(t *testing.T) {
	for _, c := range []struct {
		name    string
		do      func(w *world)
		running []string
		err     string
	}{
		{"starts it", func(w *world) { _ = w.d.Start(context.Background(), "app") }, []string{"app"}, "was started while"},
		{"starts and stops it", func(w *world) {
			_ = w.d.Start(context.Background(), "app")
			_ = w.d.Stop(context.Background(), "app", 0)
		}, nil, "was started while"},
		{"removes it", func(w *world) { w.d.Lose("app") }, nil, ""},
		{"updates it", func(w *world) { w.d.Remake("app") }, []string{"app"}, ""},
		{"updates and starts it, and stops it", func(w *world) {
			w.d.Remake("app")
			_ = w.d.Start(context.Background(), "app")
			_ = w.d.Stop(context.Background(), "app", 0)
		}, nil, "was started while"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.has(managed("app"))
			err, start := w.hold("container:app", How{Mode: Stop}, func() { c.do(w) })
			none(t, start)
			if c.err == "" {
				none(t, err)
			} else {
				says(t, err, c.err)
			}
			w.running(c.running...)
			w.free()
		})
	}
}

func TestDaemonDies(t *testing.T) {
	for _, c := range []struct {
		name    string
		do      func(w *world)
		running []string
	}{
		{"while it is stopped", func(*world) {}, []string{"app"}},
		{"and the owner starts it", func(w *world) { _ = w.d.Start(context.Background(), "app") }, []string{"app"}},
		{"and the owner starts and stops it", func(w *world) {
			_ = w.d.Start(context.Background(), "app")
			_ = w.d.Stop(context.Background(), "app", 0)
		}, nil},
		{"and the owner removes it", func(w *world) { w.d.Lose("app") }, nil},
		{"and the owner updates it", func(w *world) { w.d.Remake("app") }, []string{"app"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			off := managed("off")
			off.Running = false
			w.has(managed("app"), off)
			w.dies("container:app")
			w.running()
			c.do(w)
			w.again()
			w.take("")
			w.running(c.running...)
			if !reflect.DeepEqual(w.settled, []string{"container:app true"}) {
				t.Errorf("settled: %v", w.settled)
			}
			w.free()
		})
	}
}

// dies leaves the server as a daemon does that is killed while it holds app id.
func (w *world) dies(id string) {
	w.t.Helper()
	_, p := w.take(id)
	none(w.t, w.stop(context.Background(), p, nil, io.Discard))
}

// TestDaemonDiesBeforeTheStop: written down, but not stopped yet.
func TestDaemonDiesBeforeTheStop(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.d.Fail = fails("stop app")
	_, p := w.take("container:app")
	_ = w.stop(t.Context(), p, nil, io.Discard)
	w.again()
	w.take("")
	w.running("app")
	w.free()
}

// TestMendComesFirst: nothing is started before what a restore left is put
// right.
func TestMendComesFirst(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"), managed("other"))
	w.dies("container:app")
	w.again()
	ready := false
	var held []bool
	w.Mend = func(is func(string) bool) bool {
		w.running("other")
		if ready {
			held = []bool{is("container:app"), is("container:other"), is("container:never")}
		}
		return ready
	}
	w.take("")
	w.running("other")
	ready = true
	w.take("")
	w.running("app", "other")
	if !reflect.DeepEqual(held, []bool{true, false, true}) {
		t.Errorf("held: %v", held)
	}
	w.take("")
	if len(w.settled) != 1 {
		t.Errorf("settled: %v", w.settled)
	}
}

func TestMendKnowsWhatRan(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.dies("container:app")
	_ = w.d.Start(t.Context(), "app")
	_ = w.d.Stop(t.Context(), "app", 0)
	w.again()
	w.Mend = func(is func(string) bool) bool {
		if is("container:app") {
			t.Error("it ran, and is said not to have")
		}
		return true
	}
	w.take("")
}

// TestArrayStops: what is held stays stopped, and is started by the next
// daemon once the array and Docker are back.
func TestArrayStops(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	ctx, cancel := context.WithCancel(t.Context())
	_, start := w.Hold(ctx, "container:app", How{Mode: Stop}, w, func(context.Context) error {
		w.stays = true
		cancel()
		return nil
	})
	if !errors.Is(start, ErrStays) {
		t.Errorf("start: %v", start)
	}
	w.running()
	w.take("")
	w.running()
	w.d.Down(true)
	w.stays = false
	w.again()
	w.take("")
	if len(w.settled) != 0 {
		t.Errorf("settled without Docker: %v", w.settled)
	}
	w.d.Down(false)
	w.take("")
	w.running("app")
	w.free()
}

// TestDockerStops: Docker goes while an app is held, and is waited for.
func TestDockerStops(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	_, start := w.hold("container:app", How{Mode: Stop}, func() { w.d.Down(true) })
	says(t, start, "once Docker runs again")
	w.d.Down(false)
	w.take("")
	w.running("app")
	w.free()
}

func TestStopped(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	ctx, cancel := context.WithCancel(t.Context())
	err, start := w.Hold(ctx, "container:app", How{Mode: Stop}, w, func(ctx context.Context) error { cancel(); return ctx.Err() })
	if !errors.Is(err, context.Canceled) || start != nil {
		t.Errorf("%v, %v", err, start)
	}
	w.running("app")
	w.free()
}

// slow is a Docker that takes until go is closed to stop a container, whatever
// becomes of who asked.
type slow struct {
	*docker.Fake
	asked, done chan struct{}
}

func (s *slow) Stop(ctx context.Context, name string, limit time.Duration) error {
	close(s.asked)
	<-s.done
	return s.Fake.Stop(ctx, name, limit)
}

// TestCancelWhileStopping: started before it had stopped, it would stop after
// all, and stay so.
func TestCancelWhileStopping(t *testing.T) {
	for _, stays := range []bool{false, true} {
		w := newWorld(t)
		w.has(managed("app"))
		s := &slow{w.d, make(chan struct{}), make(chan struct{})}
		w.Engine = s
		ctx, cancel := context.WithCancel(t.Context())
		type answer struct{ err, start error }
		got := make(chan answer)
		go func() {
			err, start := w.Hold(ctx, "container:app", How{Mode: Stop}, w, func(context.Context) error { t.Error("it was read"); return nil })
			got <- answer{err, start}
		}()
		<-s.asked
		w.stays = stays
		cancel()
		if stays {
			// The array's stop doesn't wait for a slow app.
			if a := <-got; !errors.Is(a.start, ErrStays) {
				t.Errorf("start: %v", a.start)
			}
			close(s.done)
			continue
		}
		close(s.done)
		if a := <-got; !errors.Is(a.err, context.Canceled) || a.start != nil {
			t.Errorf("%v", a)
		}
		w.running("app")
	}
}

func TestStackInOrder(t *testing.T) {
	w := newWorld(t)
	off := service("media", "off", "")
	off.Running = false
	w.has(service("media", "web", "db:service_healthy:false"), service("media", "db", ""), off)
	err, start := w.hold("media", How{Mode: Stop}, nil)
	none(t, err, start)
	w.calls("stop media-web-1", "stop media-db-1", "start media-db-1", "start media-web-1")
	w.running("media-web-1", "media-db-1")
}

func TestWaitsUntilHealthy(t *testing.T) {
	w := newWorld(t)
	w.has(service("media", "web", "db:service_healthy:false"), service("media", "db", ""))
	w.d.Fail = func(c string) error {
		switch c {
		case "start media-db-1":
			w.d.Change("media-db-1", func(s *docker.State) { s.Health = "starting" })
			time.AfterFunc(30*time.Millisecond, func() { w.d.Change("media-db-1", func(s *docker.State) { s.Health = "healthy" }) })
		case "start media-web-1":
			if st, _ := w.d.Look(context.Background(), "media-db-1"); st.Health != "healthy" {
				t.Error("web was started before db was well")
			}
		}
		return nil
	}
	err, start := w.hold("media", How{Mode: Stop}, nil)
	none(t, err, start)
}

// TestOneOfAStackFails: the others are started all the same.
func TestOneOfAStackFails(t *testing.T) {
	w := newWorld(t)
	w.has(service("media", "web", "db:service_started:false"), service("media", "db", ""))
	w.d.Fail = fails("start media-db-1")
	_, start := w.hold("media", How{Mode: Stop}, nil)
	says(t, start, "media-db-1 couldn't be started again")
	w.running("media-web-1")
	if !reflect.DeepEqual(w.Left(), []string{"media"}) {
		t.Errorf("left: %v", w.Left())
	}
}

// TestSharedNetwork: containers on another's network lose it when that one
// stops, so they go with it.
func TestSharedNetwork(t *testing.T) {
	w := newWorld(t)
	client, second, off := managed("client"), managed("second"), managed("off")
	client.Network, second.Network, off.Network = "container:id-vpn", "container:client", "container:id-vpn"
	off.Running = false
	w.has(client, managed("vpn"), second, off, managed("other"))
	err, start := w.hold("container:vpn", How{Mode: Stop}, func() { w.running("other") })
	none(t, err, start)
	w.calls("stop second", "stop client", "stop vpn", "start vpn", "start client", "start second")
	w.running("vpn", "client", "second", "other")
	if !strings.Contains(w.log.String(), "client goes with it") {
		t.Errorf("log: %q", w.log.String())
	}
	err, start = w.hold("container:client", How{Mode: Stop}, func() { w.running("vpn", "other") })
	none(t, err, start)
	w.running("vpn", "client", "second", "other")
}

// TestFolderGone: Docker would make a folder that isn't there, in memory when
// its disk isn't mounted.
func TestFolderGone(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app", bind("/mnt/disks/usb/app", "/config")))
	_, start := w.hold("container:app", How{Mode: Stop}, func() { _ = os.RemoveAll(w.Host.Path("/mnt/disks")) })
	says(t, start, "its folder /mnt/disks/usb/app isn't there")
	w.running()
	if len(w.Left()) != 1 {
		t.Error("it isn't told of")
	}
}

func TestStopLimit(t *testing.T) {
	w := newWorld(t)
	l := &limits{Fake: w.d}
	w.Engine = l
	w.has(managed("own"), managed("usual"))
	w.d.Change("own", func(s *docker.State) { s.StopLimit = 2 * time.Minute })
	w.file(dockerConfig, "DOCKER_ENABLED=\"yes\"\nDOCKER_TIMEOUT=\"45\"\n")
	for _, id := range []string{"container:own", "container:usual"} {
		err, start := w.hold(id, How{Mode: Stop}, nil)
		none(t, err, start)
	}
	if !reflect.DeepEqual(l.got, []time.Duration{2 * time.Minute, 45 * time.Second}) {
		t.Errorf("limits: %v", l.got)
	}
}

type limits struct {
	*docker.Fake
	got []time.Duration
}

func (l *limits) Stop(ctx context.Context, name string, limit time.Duration) error {
	l.got = append(l.got, limit)
	return l.Fake.Stop(ctx, name, limit)
}

// TestArrives: an app that Unraid is about to start after a boot is waited
// for, and then stopped as usual.
func TestArrives(t *testing.T) {
	w := newWorld(t)
	app := managed("app")
	app.Running = false
	w.has(app)
	w.file(autostart, "app\n")
	w.file("/proc/812/cmdline", "/bin/bash\x00/etc/rc.d/rc.docker\x00start\x00")
	time.AfterFunc(30*time.Millisecond, func() { _ = w.d.Start(context.Background(), "app") })
	err, start := w.hold("container:app", How{Mode: Stop}, func() { w.running() })
	none(t, err, start)
	w.running("app")
}

// TestBrokenFile: what can't be read doesn't stop the daemon.
func TestBrokenFile(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	w.file("/var/run/held.json", "{\"container:app\":")
	w.again()
	err, start := w.hold("container:app", How{Mode: Stop}, nil)
	none(t, err, start)
	w.running("app")
}

func TestWhileStopped(t *testing.T) {
	w := newWorld(t)
	paused := managed("paused")
	paused.Running, paused.Paused = false, true
	w.has(managed("app"), managed("db"), paused)
	read := func(context.Context) error { return nil }
	err, start := w.WhileStopped(t.Context(), "container:app", func(ctx context.Context) error {
		err, start := w.WhileStopped(ctx, "container:db", func(context.Context) error { w.running(); return nil })
		return errors.Join(err, start)
	})
	none(t, err, start)
	w.running("app", "db")
	w.d.Fail = fails("stop app")
	err, start = w.WhileStopped(t.Context(), "container:app", func(context.Context) error { t.Error("it still runs"); return nil })
	says(t, err, "app couldn't be stopped")
	none(t, start)
	w.running("app", "db")
	err, start = w.WhileStopped(t.Context(), "container:paused", func(context.Context) error {
		if st, _ := w.d.Look(context.Background(), "paused"); st.Paused {
			t.Error("a paused app wasn't stopped")
		}
		return nil
	})
	none(t, err, start)
	err, start = w.WhileStopped(t.Context(), "container:gone", read)
	none(t, err, start)
	w.free()
}

// busy is a Docker that runs, and doesn't answer in time the next times it is
// asked what it has.
type busy struct {
	*docker.Fake
	times int
}

func (b *busy) Containers(ctx context.Context) ([]docker.Container, error) {
	if b.times > 0 {
		b.times--
		return nil, context.DeadlineExceeded
	}
	return b.Fake.Containers(ctx)
}

// TestBusyDocker: that Docker doesn't answer doesn't mean that an app is
// stopped.
func TestBusyDocker(t *testing.T) {
	w := newWorld(t)
	b := &busy{Fake: w.d}
	w.Apps = w.open(w.Host, b)
	w.has(managed("db"))
	w.file(templatePath("db"), templateOf("db", ""))
	w.holders["container:db"] = []string{"nightly"}
	if _, err := w.Source("container:db", nil); err != nil {
		t.Fatal(err)
	}
	read := func(context.Context) error { w.running(); return nil }
	b.times = 2
	err, start := w.Hold(t.Context(), "container:db", How{Mode: Stop}, w, read)
	none(t, err, start)
	w.running("db")

	never := func(context.Context) error { t.Error("it was read, or put back, while it may run"); return nil }
	b.times = 100
	for _, mode := range []string{Stop, Keep} {
		if err, start := w.Hold(t.Context(), "container:db", How{Mode: mode}, w, never); !errors.Is(err, ErrNoAnswer) || start != nil {
			t.Errorf("%s: %v, %v", mode, err, start)
		}
	}
	if err, _ := w.WhileStopped(t.Context(), "container:db", never); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("%v", err)
	}
	if err, _ := w.Restore(t.Context(), "container:db", definition("db", nil), w, never); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("%v", err)
	}
	b.times = 0
	w.running("db")

	// It answers, and then not whether it has stopped it.
	w.d.Fail = func(c string) error {
		if c == "stop db" {
			return context.DeadlineExceeded
		}
		return nil
	}
	if err, start := w.Hold(t.Context(), "container:db", How{Mode: Stop}, w, never); !errors.Is(err, ErrNoAnswer) || start != nil {
		t.Errorf("%v, %v", err, start)
	}
	w.d.Fail = nil
	w.running("db")
	w.free()
}

// TestCrashedDocker: a Docker that is off has nothing running, and one that
// crashed may.
func TestCrashedDocker(t *testing.T) {
	w := newWorld(t)
	w.has(managed("db"))
	w.take("")
	w.d.Down(true)
	read := 0
	back := func(context.Context) error { read++; return nil }
	err, start := w.Hold(t.Context(), "container:db", How{Mode: Stop}, w, back)
	none(t, err, start)
	w.file("/proc/77/cmdline", "/usr/bin/containerd-shim-runc-v2\x00-namespace\x00moby\x00")
	if err, _ := w.Hold(t.Context(), "container:db", How{Mode: Stop}, w, back); !errors.Is(err, ErrNoAnswer) || read != 1 {
		t.Errorf("%v, read %d times", err, read)
	}
}

// TestSharedFolder: another container that goes on writing in the app's folder
// is named.
func TestSharedFolder(t *testing.T) {
	w := newWorld(t)
	off := managed("off", bind("/mnt/user/appdata/app", "/data"))
	off.Running = false
	w.has(managed("app"), managed("worker", bind("/mnt/cache/appdata/app/data", "/data")), managed("reader", ro(bind("/mnt/user/appdata/app", "/data"))),
		managed("files", bind("/mnt/user/appdata", "/all")), off)
	err, start := w.hold("container:app", How{Mode: Stop}, nil)
	none(t, start)
	if err == nil || err.Error() != "worker uses the same folder as app, appdata/app, and wasn't stopped, so its files may not fit together" {
		t.Errorf("told %v", err)
	}
	// One that has all of appdata, or a folder above, would be named each night.
	err, _ = w.hold("container:worker", How{Mode: Stop}, nil)
	none(t, err)
}
