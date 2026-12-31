package vms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/folders"
)

// Fake is libvirt in memory, for tests and for a server that has none. Its
// machines' disks are files of Host's: a snapshot makes one, and merging it
// writes what is in it into the file below. It implements run.Runner.
type Fake struct {
	Host folders.Host

	mu       sync.Mutex
	machines []*FakeMachine
	lines    []string
	// fails are errors by how a command begins.
	fails map[string]error
	// below is the file each snapshot was taken of.
	below map[string]string
}

// FakeMachine is one of its machines.
type FakeMachine struct {
	Name, UUID, State string
	Autostart         bool
	// Deaf has it not hear that it is to shut down.
	Deaf bool
	// XML is its definition as it next starts, and Live as it runs.
	XML, Live string
}

// Add gives it a machine, off or "running".
func (f *Fake) Add(m FakeMachine) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m.State == "running" {
		m.Live = m.XML
	}
	f.machines = append(f.machines, &m)
}

// Change changes a machine, by its name.
func (f *Fake) Change(name string, change func(*FakeMachine)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.machines {
		if m.Name == name {
			change(m)
		}
	}
}

// Get is a machine as it is now.
func (f *Fake) Get(name string) FakeMachine {
	var out FakeMachine
	f.Change(name, func(m *FakeMachine) { out = *m })
	return out
}

// Fail has the commands that begin with line fail, or with nil work again.
func (f *Fake) Fail(line string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fails == nil {
		f.fails = map[string]error{}
	}
	f.fails[line] = err
}

// Did are the commands run so far that changed something, without the UUIDs.
func (f *Fake) Did() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.lines)
}

// Down stops every machine and forgets how it ran, as a server that goes down
// does.
func (f *Fake) Down() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.machines {
		m.State, m.Live = "shut off", ""
	}
}

var (
	fakeName = regexp.MustCompile(`<name>([^<]*)</name>`)
	fakeUUID = regexp.MustCompile(`<uuid>([^<]*)</uuid>`)
)

// Run implements run.Runner.
func (f *Fake) Run(_ context.Context, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(append([]string{name}, args...), " ")
	for begin, err := range f.fails {
		if err != nil && strings.HasPrefix(line, begin) {
			return "", err
		}
	}
	if name == "qemu-img" {
		return f.image(args)
	}
	flag := func(s string) bool { return slices.Contains(args, s) }
	if args[0] == "list" {
		var out strings.Builder
		for _, m := range f.machines {
			switch {
			case flag("--autostart") && !m.Autostart:
			case flag("--name"):
				fmt.Fprintf(&out, "%s %s\n", m.UUID, m.Name)
			default:
				fmt.Fprintln(&out, m.UUID)
			}
		}
		return out.String() + "\n", nil
	}
	if args[0] == "define" {
		return "", f.define(args[1])
	}
	i := slices.IndexFunc(f.machines, func(m *FakeMachine) bool { return m.UUID == args[1] })
	if i < 0 {
		return "", errors.New("virsh: error: failed to get domain '" + args[1] + "'")
	}
	m := f.machines[i]
	switch args[0] {
	case "domstate":
		if m.State == "paused" && flag("--reason") {
			return "paused (user)\n\n", nil
		}
		return m.State + "\n\n", nil
	case "dumpxml":
		if flag("--inactive") || m.Live == "" {
			return m.XML, nil
		}
		return m.Live, nil
	}
	f.lines = append(f.lines, strings.Join(append([]string{args[0], m.Name}, args[2:]...), " "))
	is := func(states ...string) error {
		if !slices.Contains(states, m.State) {
			return fmt.Errorf("virsh: error: Requested operation is not valid: domain is %s", m.State)
		}
		return nil
	}
	switch args[0] {
	case "shutdown":
		if err := is("running"); err != nil {
			return "", err
		}
		if !m.Deaf {
			m.State, m.Live = "shut off", ""
		}
	case "start":
		if err := is("shut off"); err != nil {
			return "", err
		}
		m.State, m.Live = "running", m.XML
	case "suspend":
		if err := is("running"); err != nil {
			return "", err
		}
		m.State = "paused"
	case "resume":
		if err := is("paused"); err != nil {
			return "", err
		}
		m.State = "running"
	case "autostart":
		m.Autostart = true
	case "blockjob":
		return "", errors.New("virsh: error: no block job")
	case "snapshot-create-as":
		return "", errors.Join(is("running"), f.snapshot(m, args))
	case "blockcommit":
		return "", errors.Join(is("running", "paused"), f.commit(m, args[2]))
	}
	return "", nil
}

func (f *Fake) define(file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	name, uuid := fakeName.FindSubmatch(b), fakeUUID.FindSubmatch(b)
	if name == nil || uuid == nil {
		return errors.New("virsh: error: XML error: name")
	}
	f.lines = append(f.lines, "define "+string(name[1]))
	for _, m := range f.machines {
		if m.UUID == string(uuid[1]) {
			m.XML = string(b)
			return nil
		}
	}
	f.machines = append(f.machines, &FakeMachine{Name: string(name[1]), UUID: string(uuid[1]), State: "shut off", XML: string(b)})
	return nil
}

func (f *Fake) snapshot(m *FakeMachine, args []string) error {
	for _, a := range args {
		_, to, ok := strings.Cut(a, ",snapshot=external,driver=qcow2,file=")
		if !ok {
			continue
		}
		to = strings.ReplaceAll(to, ",,", ",")
		disk := strings.TrimSuffix(to, overlay)
		if err := os.WriteFile(f.Host.Path(to), nil, 0o600); err != nil {
			return err
		}
		if f.below == nil {
			f.below = map[string]string{}
		}
		f.below[to] = disk
		swap := func(x string) string {
			return strings.Replace(strings.Replace(x, "'"+disk+"'", "'"+to+"'", 1), "type='raw'", "type='qcow2'", 1)
		}
		m.XML, m.Live = swap(m.XML), swap(m.Live)
	}
	return nil
}

func (f *Fake) commit(m *FakeMachine, dev string) error {
	for to, disk := range f.below {
		if !strings.Contains(m.Live, "'"+to+"'") {
			continue
		}
		if err := f.merge(to); err != nil {
			return err
		}
		swap := func(x string) string {
			return strings.Replace(strings.Replace(x, "'"+to+"'", "'"+disk+"'", 1), "type='qcow2'", "type='raw'", 1)
		}
		m.XML, m.Live = swap(m.XML), swap(m.Live)
		return nil
	}
	return errors.New("virsh: error: invalid argument: disk '" + dev + "' has no backing")
}

// merge writes what is in a snapshot after what its disk has.
func (f *Fake) merge(to string) error {
	b, err := os.ReadFile(f.Host.Path(to))
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	disk := f.Host.Path(f.below[to])
	old, err := os.ReadFile(disk)
	if err != nil {
		return err
	}
	return errors.Join(os.WriteFile(disk, append(bytes.TrimSuffix(old, b), b...), 0o600), os.Chtimes(disk, time.Now(), time.Now()))
}

func (f *Fake) image(args []string) (string, error) {
	at := args[len(args)-1]
	for to, disk := range f.below {
		if f.Host.Path(to) != at {
			continue
		}
		if args[0] == "commit" {
			f.lines = append(f.lines, "commit")
			return "", f.merge(to)
		}
		b, err := json.Marshal([]image{{File: to, Backing: disk, Format: "raw"}, {File: disk}})
		return string(b), err
	}
	b, err := json.Marshal([]image{{File: at}})
	return string(b), err
}
