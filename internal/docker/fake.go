package docker

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Fake is Docker as a test sets it, and records what it was asked.
type Fake struct {
	// Fail, when set, is asked before each call that Calls has: "stop plex".
	Fail func(call string) error
	// Execed is what a command does.
	Execed func(ctx context.Context, name, command string, out io.Writer) error
	// Makes, when set, is what the Docker manager's scripts do, in place of
	// Remake.
	Makes func(ctx context.Context, name string, out io.Writer) error
	// Inspects, when set, is what Inspect answers.
	Inspects func(names []string) []byte

	mu       sync.Mutex
	down     bool
	list     []Container
	states   map[string]State
	volumes  []Volume
	networks []string
	noImages bool
	calls    []string
	changes  int
	// changed is closed when something changes.
	changed chan struct{}
}

func (f *Fake) tell() {
	if f.changed != nil {
		close(f.changed)
		f.changed = nil
	}
}

func (f *Fake) next() string {
	f.changes++
	return strconv.Itoa(f.changes)
}

// Set is what Containers answers from now on. One without an ID gets one, the
// same for the same name.
func (f *Fake) Set(l []Container) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set(l)
}

func (f *Fake) set(l []Container) {
	was := f.states
	f.list, f.states = slices.Clone(l), map[string]State{}
	for i := range f.list {
		c := &f.list[i]
		if c.ID == "" {
			c.ID = "id-" + c.Name
		}
		s := was[c.Name]
		if s.ID != c.ID {
			s = State{ID: c.ID}
		}
		if (c.Running || c.Paused) && s.Started == "" {
			s.Started = f.next()
		}
		s.Running, s.Paused = c.Running, c.Paused
		f.states[c.Name] = s
	}
	f.tell()
}

// Change changes what Look says of a container.
func (f *Fake) Change(name string, change func(*State)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.states[name]
	change(&s)
	f.states[name] = s
}

// SetVolumes is what Volumes answers.
func (f *Fake) SetVolumes(l ...Volume) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.volumes = l
}

// SetNetworks is what Networks answers, with Docker's own.
func (f *Fake) SetNetworks(l ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.networks = l
}

// NoImages has Docker say that it has none.
func (f *Fake) NoImages() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noImages = true
}

// Down turns Docker off or on.
func (f *Fake) Down(off bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = off
	f.tell()
}

// Calls are the calls so far that change something.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *Fake) asked(call string) error {
	f.mu.Lock()
	down := f.down
	if call != "" {
		f.calls = append(f.calls, call)
	}
	f.mu.Unlock()
	if down {
		return ErrOff
	}
	if call != "" && f.Fail != nil {
		return f.Fail(call)
	}
	return nil
}

// Containers implements Engine.
func (f *Fake) Containers(context.Context) ([]Container, error) {
	if err := f.asked(""); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.list), nil
}

// Volumes implements Engine.
func (f *Fake) Volumes(context.Context) ([]Volume, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.volumes, nil
}

// Networks implements Engine.
func (f *Fake) Networks(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{"bridge", "host", "none"}, f.networks...), nil
}

// Inspect implements Engine.
func (f *Fake) Inspect(_ context.Context, names []string) ([]byte, error) {
	if f.Inspects != nil {
		return f.Inspects(names), f.asked("")
	}
	f.mu.Lock()
	out := []map[string]any{}
	for _, c := range f.list {
		if !slices.Contains(names, c.Name) {
			continue
		}
		ms := []map[string]string{}
		for _, m := range c.Mounts {
			ms = append(ms, map[string]string{"Type": m.Type, "Name": m.Name, "Source": m.Source, "Destination": m.Target})
		}
		out = append(out, map[string]any{"Name": "/" + c.Name, "Config": map[string]string{"Image": c.Image}, "HostConfig": map[string]string{"NetworkMode": c.Network}, "Mounts": ms})
	}
	f.mu.Unlock()
	b, _ := json.Marshal(out)
	return b, f.asked("")
}

// Look implements Engine.
func (f *Fake) Look(_ context.Context, name string) (State, error) {
	if err := f.asked(""); err != nil {
		return State{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.states[name]
	if !ok {
		return State{}, ErrMissing
	}
	return s, nil
}

// HasImage implements Engine.
func (f *Fake) HasImage(context.Context, string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.noImages, nil
}

// Follow implements Engine.
func (f *Fake) Follow(ctx context.Context, changed func()) error {
	for {
		f.mu.Lock()
		if f.changed == nil {
			f.changed = make(chan struct{})
		}
		next, down := f.changed, f.down
		f.mu.Unlock()
		if down {
			return ErrOff
		}
		changed()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-next:
		}
	}
}

func (f *Fake) running(name string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.list, func(c Container) bool { return c.Name == name })
	if i < 0 {
		return ErrMissing
	}
	s := f.states[name]
	if on && !s.Running {
		s.Started = f.next()
	}
	s.Running, s.Paused = on, false
	f.states[name] = s
	f.list[i].Running, f.list[i].Paused = on, false
	f.tell()
	return nil
}

// Stop implements Engine.
func (f *Fake) Stop(_ context.Context, name string, _ time.Duration) error {
	if err := f.asked("stop " + name); err != nil {
		return err
	}
	return f.running(name, false)
}

// Start implements Engine.
func (f *Fake) Start(_ context.Context, name string) error {
	if err := f.asked("start " + name); err != nil {
		return err
	}
	return f.running(name, true)
}

// Exec implements Engine.
func (f *Fake) Exec(ctx context.Context, name, command string, out io.Writer) error {
	if err := f.asked("exec " + name + " " + command); err != nil || f.Execed == nil {
		return err
	}
	return f.Execed(ctx, name, command, out)
}

// Make implements Engine.
func (f *Fake) Make(ctx context.Context, name string, out io.Writer) error {
	return f.make(ctx, "make ", name, out)
}

// Rebuild implements Engine.
func (f *Fake) Rebuild(ctx context.Context, name string, out io.Writer) error {
	return f.make(ctx, "rebuild ", name, out)
}

func (f *Fake) make(ctx context.Context, how, name string, out io.Writer) error {
	if err := f.asked(how + name); err != nil {
		return err
	}
	if f.Makes != nil {
		return f.Makes(ctx, name, out)
	}
	f.Remake(name)
	return nil
}

// Remake puts a new container called name, never started, in place of the one
// there is.
func (f *Fake) Remake(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	named := func(o Container) bool { return o.Name == name }
	c := Container{Name: name, Image: "example/" + name, Labels: map[string]string{"net.unraid.docker.managed": "dockerman"}}
	if i := slices.IndexFunc(f.list, named); i >= 0 {
		c = f.list[i]
	}
	c.ID, c.Running, c.Paused = "id-"+name+"-"+f.next(), false, false
	f.set(append(slices.DeleteFunc(slices.Clone(f.list), named), c))
}

// Remove implements Engine.
func (f *Fake) Remove(_ context.Context, name string) error {
	if err := f.asked("remove " + name); err != nil {
		return err
	}
	f.Lose(name)
	return nil
}

// Lose takes a container away, as its owner does.
func (f *Fake) Lose(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set(slices.DeleteFunc(slices.Clone(f.list), func(o Container) bool { return o.Name == name }))
}

var _ Engine = (*Fake)(nil)
