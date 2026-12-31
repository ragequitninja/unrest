// Package vms is libvirt's virtual machines as things to back up and put
// back: their disks, NVRAM, TPM state and definitions, and keeping a machine's
// disks still while they are read.
package vms

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/feed"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/run"
)

// Prefix begins a machine's id, which is also its source's tag.
const Prefix = jobs.VMPrefix

// Definitions is where a machine's vm.json and domain.xml are in every backup,
// in a folder of its name. It is part of the format the backups are in.
const Definitions = "/var/lib/unrest/vms"

// NVRAM and TPM are where Unraid keeps the machines' UEFI variables and the
// state of their TPMs, each named by the machine's UUID.
const (
	NVRAM = "/etc/libvirt/qemu/nvram"
	TPM   = "/etc/libvirt/qemu/swtpm/tpm-states"
)

const (
	config = "/boot/config/domain.cfg"
	pid    = "/var/run/libvirt/libvirtd.pid"
)

// Part kinds.
const (
	partDisk        = "disk"
	partNVRAM       = "nvram"
	partTPM         = "tpm"
	partUnsupported = apps.PartUnsupported
)

// Is reports whether id is a machine's rather than an app's.
func Is(id string) bool { return strings.HasPrefix(id, Prefix) }

// Name is the name of the machine with id.
func Name(id string) string { return strings.TrimPrefix(id, Prefix) }

// Folder is where a backup says how to make the machine with id again.
func Folder(id string) string { return path.Join(Definitions, Name(id)) }

// Folders is what machines ask of this server's folders; folders.Folders is
// one.
type Folders interface {
	Label(path string) string
	Resolve(path string) (name string, part bool)
	Size(path string) (bytes, files int64, measured time.Time, ok bool)
	Want(paths ...string)
}

// Array is what package array's Array gives.
type Array interface {
	Status() array.Status
	Server() array.Server
}

// Options are what VMs works with.
type Options struct {
	Run     run.Runner
	Array   Array
	Feed    *feed.Feed
	Holders apps.Holders
	Folders Folders
	// Host is where the server's paths are.
	Host folders.Host
	// Held is the file, in memory, of what a run has shut down or paused. It
	// outlives the daemon and not the server.
	Held string
}

// VMs is libvirt's machines for backups. Its methods can be called from any
// goroutine, with libvirt up or down. The hooks are set before Watch.
type VMs struct {
	Options
	// Stays, Mend and Settled are as apps.Apps has them.
	Stays   func() bool
	Mend    func(held func(id string) bool) bool
	Settled func(id string, start error)

	opened time.Time

	// letting is held while machines are looked over, let go or held.
	letting sync.Mutex
	mended  bool
	// again is when merging what is in stuck is next tried.
	again time.Time

	holding sync.Mutex
	held    map[string]hold
	// mine are the machines the run of now holds.
	mine map[string]bool
	// stuck is why a machine's snapshot couldn't be merged, by its id.
	stuck map[string]string

	asking sync.Mutex
	cur    []machine
	asked  time.Time
}

// New returns the machines of o's server.
func New(o Options) *VMs {
	v := &VMs{Options: o, opened: time.Now(), held: map[string]hold{}, mine: map[string]bool{}, stuck: map[string]string{}}
	v.readHeld()
	return v
}

// machine is one of libvirt's.
type machine struct {
	id, uuid, state string
	autostart       bool
	// text is its definition as it next starts, and domain what that says.
	text []byte
	domain
}

// domain is what is used of a definition.
type domain struct {
	Name     string    `xml:"name"`
	UUID     string    `xml:"uuid"`
	NVRAM    string    `xml:"os>nvram"`
	TPM      []backend `xml:"devices>tpm>backend"`
	Disks    []disk    `xml:"devices>disk"`
	Channels []struct {
		Target struct {
			Name  string `xml:"name,attr"`
			State string `xml:"state,attr"`
		} `xml:"target"`
	} `xml:"devices>channel"`
}

type backend struct {
	Type string `xml:"type,attr"`
}

type disk struct {
	Type   string `xml:"type,attr"`
	Device string `xml:"device,attr"`
	Source struct {
		File string `xml:"file,attr"`
		Dev  string `xml:"dev,attr"`
		Name string `xml:"name,attr"`
	} `xml:"source"`
	Target struct {
		Dev string `xml:"dev,attr"`
	} `xml:"target"`
	Driver struct {
		Type string `xml:"type,attr"`
	} `xml:"driver"`
	ReadOnly *struct{} `xml:"readonly"`
}

// removable is a drive, whose disc or floppy isn't the machine's own.
func (d disk) removable() bool { return d.Device == "cdrom" || d.Device == "floppy" }

// off reports whether nothing of a machine runs, so its disks are still.
func off(state string) bool { return state == "shut off" || state == "crashed" }

// still reports whether it isn't off, but writes nothing either.
func still(state string) bool { return state == "paused" || state == "pmsuspended" }

func (v *VMs) virsh(ctx context.Context, args ...string) (string, error) {
	out, err := v.Run.Run(ctx, "virsh", args...)
	return strings.TrimSpace(out), err
}

// askLimit bounds a question to libvirt.
const askLimit = 30 * time.Second

func (v *VMs) state(uuid string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	return v.virsh(ctx, "domstate", uuid)
}

// define is a machine's definition: as it runs, or with inactive as it next
// starts.
func (v *VMs) definition(uuid string, inactive bool) ([]byte, domain, error) {
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	args := []string{"dumpxml", uuid, "--security-info"}
	if inactive {
		args = append(args, "--inactive")
	}
	out, err := v.virsh(ctx, args...)
	var d domain
	if err == nil {
		err = xml.Unmarshal([]byte(out), &d)
	}
	return []byte(out), d, err
}

// up reports whether libvirt runs.
func (v *VMs) up() bool {
	_, err := os.Stat(v.Host.Path(pid))
	return err == nil
}

// startsWithin is how long after the array has started libvirt may still be on
// its way: Unraid starts it once Docker's containers are.
const startsWithin = 5 * time.Minute

// Manager is the state of Unraid's VM manager, as apps.Docker has it.
func (v *VMs) Manager() apps.Docker {
	if v.up() {
		return apps.Docker{State: apps.On}
	}
	switch st := v.Array.Status().State; {
	case st != array.Started:
		return apps.Docker{State: apps.Down, Reason: "array", Starting: st == array.Starting}
	case !v.enabled():
		return apps.Docker{State: apps.Off}
	}
	return apps.Docker{State: apps.Down, Reason: "stopped", Starting: time.Since(v.opened) < startsWithin}
}

func (v *VMs) enabled() bool {
	b, _ := os.ReadFile(v.Host.Path(config))
	for line := range strings.Lines(string(b)) {
		if s, ok := strings.CutPrefix(strings.TrimSpace(line), "SERVICE="); ok {
			return strings.Trim(s, `"`) == "enable"
		}
	}
	return false
}

// kept is how long an answer of libvirt's is taken to hold for showing.
const kept = 5 * time.Second

// look is the machines there are, asked again when that was a while ago.
func (v *VMs) look() []machine {
	v.asking.Lock()
	defer v.asking.Unlock()
	if time.Since(v.asked) < kept {
		return v.cur
	}
	ms, err := v.ask()
	if err != nil {
		slog.Warn("asking libvirt for its virtual machines", "err", err)
	}
	v.cur, v.asked = ms, time.Now()
	return ms
}

// fresh has the next look ask again.
func (v *VMs) fresh() {
	v.asking.Lock()
	v.asked = time.Time{}
	v.asking.Unlock()
}

func (v *VMs) ask() ([]machine, error) {
	if !v.up() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	list, err := v.virsh(ctx, "list", "--all", "--uuid", "--name")
	if err != nil {
		return nil, err
	}
	auto, err := v.virsh(ctx, "list", "--all", "--uuid", "--autostart")
	if err != nil {
		return nil, err
	}
	var out []machine
	for line := range strings.Lines(list) {
		uuid, name, ok := strings.Cut(strings.TrimSpace(line), " ")
		name = strings.TrimSpace(name)
		if !ok || name == "." || name == ".." || strings.Contains(name, "/") {
			continue
		}
		m := machine{id: Prefix + name, uuid: uuid, autostart: strings.Contains(auto, uuid)}
		var gone error
		if m.state, gone = v.state(uuid); gone == nil {
			m.text, m.domain, gone = v.definition(uuid, true)
		}
		if gone != nil {
			slog.Warn("asking libvirt for a virtual machine", "name", name, "err", gone)
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// find is the machine with id as it is now, nil when there is none.
func (v *VMs) find(id string) (*machine, error) {
	ms, err := v.ask()
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(ms, func(m machine) bool { return m.id == id }); i >= 0 {
		return &ms[i], nil
	}
	return nil, nil
}

// known is find among what was last looked at.
func (v *VMs) known(id string) *machine {
	ms := v.look()
	if i := slices.IndexFunc(ms, func(m machine) bool { return m.id == id }); i >= 0 {
		return &ms[i]
	}
	return nil
}

// image is what qemu-img says of one file of a disk.
type image struct {
	File    string `json:"filename"`
	Backing string `json:"full-backing-filename"`
	Format  string `json:"backing-filename-format"`
}

// chain is a disk's file, and those below it when snapshots are kept of it. A
// raw one has none: what a guest writes at its start could pass for them.
func (v *VMs) chain(d disk) ([]image, error) {
	if d.Driver.Type == "" || d.Driver.Type == "raw" {
		return []image{{File: d.Source.File}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	out, err := v.Run.Run(ctx, "qemu-img", "info", "--force-share", "--backing-chain", "--output=json", "-f", d.Driver.Type, v.Host.Path(d.Source.File))
	var is []image
	if err == nil {
		err = json.Unmarshal([]byte(out), &is)
	}
	if err != nil || len(is) == 0 {
		return []image{{File: d.Source.File}}, cmp.Or(err, errors.New("qemu-img said nothing of "+d.Source.File))
	}
	is[0].File = d.Source.File
	for i := range is[1:] {
		is[i+1].File = is[i].Backing
	}
	return is, nil
}

// parts are what a machine brings to a backup, and what it can't.
func (v *VMs) parts(m machine) []apps.Part {
	var out []apps.Part
	add := func(kind, p, label string) {
		if !slices.ContainsFunc(out, func(q apps.Part) bool { return q.Path == p }) {
			out = append(out, apps.Part{Kind: kind, Label: label, Path: p})
		}
	}
	for _, d := range m.Disks {
		switch {
		case d.removable():
		case d.Source.File != "":
			is, err := v.chain(d)
			if err != nil {
				slog.Warn("looking for what a virtual machine's disk is made of", "name", m.Name, "err", err)
			}
			for _, i := range is {
				add(partDisk, i.File, v.Folders.Label(i.File))
			}
		default:
			out = append(out, apps.Part{Kind: partUnsupported, Label: cmp.Or(d.Source.Dev, d.Source.Name, d.Target.Dev), Reason: "It isn't a file on this server, but a whole disk or somewhere else."})
		}
	}
	if p := strings.TrimSpace(m.NVRAM); p != "" {
		add(partNVRAM, p, "UEFI settings")
	}
	if slices.ContainsFunc(m.TPM, func(b backend) bool { return b.Type == "emulator" }) {
		p := path.Join(TPM, m.uuid)
		if _, err := os.Stat(v.Host.Path(p)); err == nil {
			add(partTPM, p, "TPM state")
		} else if !off(m.state) {
			out = append(out, apps.Part{Kind: partUnsupported, Label: "TPM state", Reason: "It isn't where Unraid keeps it."})
		}
	}
	return out
}

func brings(kind string) bool { return kind != partUnsupported }

// List is the machines a backup can hold, by name, and those it holds that
// aren't here; it asks for their disks to be measured.
func (v *VMs) List() []apps.App {
	held := v.Holders.AppBackups()
	out := []apps.App{}
	for _, m := range v.look() {
		a := apps.App{
			ID: m.id, Name: m.Name, Kind: "vm", Installed: true, Running: !off(m.state), Containers: []string{},
			Parts: v.parts(m), BackupIDs: append([]string{}, held[m.id]...),
		}
		var size, files int64
		var oldest time.Time
		sized := true
		for i := range a.Parts {
			q := &a.Parts[i]
			if !brings(q.Kind) {
				continue
			}
			v.Folders.Want(q.Path)
			b, n, at, ok := v.Folders.Size(q.Path)
			if sized = sized && ok; ok {
				q.Size, q.Files = &b, &n
				size, files = size+b, files+n
				if oldest.IsZero() || at.Before(oldest) {
					oldest = at
				}
			}
		}
		if sized && !oldest.IsZero() {
			a.Size, a.Files, a.Measured = &size, &files, &oldest
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b apps.App) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// Size is what a machine's parts but those in skip came to when last measured,
// ok only when all of them were.
func (v *VMs) Size(id string, skip []string) (bytes, files int64, ok bool) {
	m := v.known(id)
	if m == nil {
		return 0, 0, false
	}
	ok = true
	for _, q := range v.parts(*m) {
		if brings(q.Kind) && !slices.Contains(skip, q.Path) {
			v.Folders.Want(q.Path)
			b, n, _, measured := v.Folders.Size(q.Path)
			bytes, files, ok = bytes+b, files+n, ok && measured
		}
	}
	return bytes, files, ok
}

// defined is vm.json.
type defined struct {
	Version   int           `json:"version"`
	OS        string        `json:"os"`
	OSVersion string        `json:"os_version,omitempty"`
	Kind      string        `json:"kind"`
	Name      string        `json:"name"`
	UUID      string        `json:"uuid"`
	Autostart bool          `json:"autostart"`
	Running   bool          `json:"running"`
	Parts     []definedPart `json:"parts"`
}

type definedPart struct {
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Included bool   `json:"included"`
}

// Source is what a backup of a machine reads, less the parts whose paths are
// in skip. A snapshot a run left is merged first. The machine's folder in
// Definitions, which comes first, is written afresh.
func (v *VMs) Source(id string, skip []string) (apps.Source, error) {
	if !v.up() {
		return apps.Source{}, refuse.Conflict("Unraid's VM manager isn't running. Its older backups are kept.")
	}
	v.letting.Lock()
	v.settle(true)
	v.letting.Unlock()
	m, err := v.find(id)
	switch {
	case err != nil:
		return apps.Source{}, refuse.Unavailable("libvirt didn't answer. Its older backups are kept.")
	case m == nil:
		return apps.Source{}, refuse.Missing("There is no virtual machine called " + Name(id) + ".")
	}
	dir := Folder(id)
	s := apps.Source{Title: m.Name, Live: true, Paths: []string{dir}}
	def := defined{
		Version: 1, OS: "unraid", OSVersion: v.Array.Server().OSVersion, Kind: "vm", Name: m.Name, UUID: m.uuid,
		Autostart: m.autostart, Running: !off(m.state), Parts: []definedPart{},
	}
	for _, q := range v.parts(*m) {
		if !brings(q.Kind) {
			s.Unreadable = append(s.Unreadable, q)
			continue
		}
		in := !slices.Contains(skip, q.Path)
		if in {
			s.Paths = append(s.Paths, q.Path)
		}
		def.Parts = append(def.Parts, definedPart{Kind: q.Kind, Path: q.Path, Included: in})
	}
	b, err := json.MarshalIndent(def, "", "  ")
	if err != nil {
		return apps.Source{}, err
	}
	at := v.Host.Path(dir)
	return s, errors.Join(os.MkdirAll(at, 0o700),
		os.WriteFile(filepath.Join(at, "vm.json"), append(b, '\n'), 0o600),
		os.WriteFile(filepath.Join(at, "domain.xml"), append(m.text, '\n'), 0o600))
}

// Live reports whether libvirt has a machine now, running or not.
func (v *VMs) Live(id string) bool { return v.known(id) != nil }

// Idle reports whether a machine doesn't run, and libvirt won't start it by
// itself.
func (v *VMs) Idle(id string) bool {
	v.fresh()
	m := v.known(id)
	return m != nil && off(m.state) && !m.autostart
}

// Keepers are the ids of the machines with a disk in the folder at path, or at
// path itself.
func (v *VMs) Keepers(path string) []string {
	path, _ = v.Folders.Resolve(path)
	var out []string
	for _, m := range v.look() {
		if slices.ContainsFunc(v.parts(m), func(q apps.Part) bool {
			n, _ := v.Folders.Resolve(q.Path)
			return brings(q.Kind) && (within(n, path) || within(path, n))
		}) {
			out = append(out, m.id)
		}
	}
	return out
}

func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// Watch lets go, once libvirt is up and Stays allows it, the machines that
// runs now over left held, and publishes apps.changed when what List says has
// changed, until ctx is done.
func (v *VMs) Watch(ctx context.Context) {
	t := time.NewTicker(every)
	defer t.Stop()
	var last string
	for ctx.Err() == nil {
		v.letting.Lock()
		v.settle(false)
		v.letting.Unlock()
		now := repository.JSON(v.List())
		if last != "" && last != now {
			v.Feed.Publish("apps.changed", "", nil)
		}
		last = now
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

var every = 30 * time.Second

func noAnswer(name string, err error) error {
	return &apps.NotRead{Why: fmt.Sprintf("libvirt didn't answer, so %s was left as it is", name), Err: err}
}
