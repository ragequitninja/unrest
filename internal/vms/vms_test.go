package vms

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/refuse"
)

const (
	winID   = "vm:Windows 11"
	winUUID = "c1d2f7a8-3b64-4c19-8a0e-92e5d4b7f603"
	disk1   = "/mnt/user/domains/Windows 11/vdisk1.img"
	disk2   = "/mnt/user/domains/Windows 11/data, old.img"
	nvram   = NVRAM + "/" + winUUID + "_VARS-pure-efi-tpm.fd"
)

const windows = `<domain type='kvm' xmlns:qemu='http://libvirt.org/schemas/domain/qemu/1.0'>
  <name>Windows 11</name>
  <uuid>` + winUUID + `</uuid>
  <metadata>
    <vmtemplate xmlns="http://unraid" name="Windows 11" icon="/icons/windows11.png"/>
  </metadata>
  <os>
    <type arch='x86_64' machine='pc-q35-9.2'>hvm</type>
    <loader readonly='yes' type='pflash' format='raw'>/usr/share/qemu/ovmf-x64/OVMF_CODE-pure-efi-tpm.fd</loader>
    <nvram format='raw'>` + nvram + `</nvram>
  </os>
  <devices>
    <emulator>/usr/local/sbin/qemu</emulator>
    <disk type='file' device='disk'>
      <driver name='qemu' type='raw' cache='writeback'/>
      <source file='` + disk1 + `' index='2'/>
      <target dev='hdc' bus='virtio'/>
      <boot order='1'/>
    </disk>
    <disk type='file' device='disk'>
      <driver name='qemu' type='raw' cache='writeback'/>
      <source file='` + disk2 + `'/>
      <target dev='hdd' bus='virtio'/>
    </disk>
    <disk type='file' device='cdrom'>
      <driver name='qemu' type='raw'/>
      <source file='/mnt/user/isos/virtio-win.iso'/>
      <target dev='hdb' bus='sata'/>
      <readonly/>
    </disk>
    <disk type='block' device='disk'>
      <driver name='qemu' type='raw'/>
      <source dev='/dev/disk/by-id/ata-SSD'/>
      <target dev='hde' bus='virtio'/>
    </disk>
    <interface type='bridge'>
      <source bridge='br0'/>
    </interface>
    <channel type='unix'>
      <target type='virtio' name='org.qemu.guest_agent.0'/>
    </channel>
    <tpm model='tpm-tis'>
      <backend type='emulator' version='2.0' persistent_state='yes'/>
    </tpm>
  </devices>
</domain>`

type world struct {
	*VMs
	t    *testing.T
	virt *Fake
	host *folders.Fake
	free int64
	said strings.Builder
}

type arrayFake struct{}

func (arrayFake) Status() array.Status { return array.Status{State: array.Started} }
func (arrayFake) Server() array.Server { return array.Server{OSVersion: "7.4.1"} }

type holdersFake struct{}

func (holdersFake) AppBackups() map[string][]string { return map[string][]string{winID: {"nightly"}} }

type foldersFake struct{}

func (foldersFake) Label(p string) string { return strings.TrimPrefix(p, "/mnt/user/") }
func (foldersFake) Resolve(p string) (string, bool) {
	return strings.Replace(p, "/mnt/cache/", "/mnt/user/", 1), false
}
func (foldersFake) Size(string) (int64, int64, time.Time, bool) { return 10, 1, time.Unix(1, 0), true }
func (foldersFake) Want(...string)                              {}

// newWorld has Windows 11 running, with an agent or not.
func newWorld(t *testing.T) *world {
	t.Helper()
	short := func(v *time.Duration, d time.Duration) {
		was := *v
		*v = d
		t.Cleanup(func() { *v = was })
	}
	short(&poll, time.Millisecond)
	short(&downLimit, 50*time.Millisecond)
	was := startAgain
	startAgain = []time.Duration{time.Millisecond}
	t.Cleanup(func() { startAgain = was })

	w := &world{t: t, free: 100 << 30}
	w.host = &folders.Fake{Root: t.TempDir(), Statfs: func(string) (int64, int64, error) { return 1 << 40, w.free, nil }}
	w.virt = &Fake{Host: w.host}
	w.virt.Add(FakeMachine{Name: "Windows 11", UUID: winUUID, State: "running", XML: windows})
	for _, p := range []string{disk1, disk2, nvram, TPM + "/" + winUUID + "/tpm2-00.permall", pid} {
		w.write(p, "as it was")
	}
	w.open()
	return w
}

// open starts the daemon's part again.
func (w *world) open() {
	w.VMs = New(Options{Run: w.virt, Array: arrayFake{}, Holders: holdersFake{}, Folders: foldersFake{}, Host: w.host, Held: w.host.Path("/var/run/unrest/held-vms.json")})
}

func (w *world) write(p, text string) {
	w.t.Helper()
	p = w.host.Path(p)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o600)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read(p string) string {
	b, err := os.ReadFile(w.host.Path(p))
	if err != nil {
		return ""
	}
	return string(b)
}

func (w *world) settleNow() {
	w.letting.Lock()
	defer w.letting.Unlock()
	w.settle(true)
}

func (w *world) hold(mode string, back func(context.Context) error) (err, start error) {
	return w.Hold(w.t.Context(), winID, apps.How{Mode: mode}, &w.said, back)
}

// whole fails the test unless the machine runs on its own disks, with nothing
// left beside them.
func (w *world) whole() {
	w.t.Helper()
	m := w.virt.Get("Windows 11")
	if m.State != "running" || strings.Contains(m.XML+m.Live, overlay) || m.XML != windows {
		w.t.Errorf("machine is %s, defined as\n%s", m.State, m.XML)
	}
	if left, _ := filepath.Glob(w.host.Path("/mnt/user/domains/*/*" + overlay)); len(left) > 0 {
		w.t.Errorf("left %v", left)
	}
	if len(w.held) > 0 || len(w.mine) > 0 {
		w.t.Errorf("held %v, mine %v", w.held, w.mine)
	}
}

func TestSource(t *testing.T) {
	w := newWorld(t)
	s, err := w.Source(winID, []string{disk2})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{Folder(winID), disk1, nvram, TPM + "/" + winUUID}; !slices.Equal(s.Paths, want) {
		t.Errorf("paths %q, want %q", s.Paths, want)
	}
	if len(s.Unreadable) != 1 || s.Unreadable[0].Label != "/dev/disk/by-id/ata-SSD" || s.Title != "Windows 11" || !s.Live {
		t.Errorf("source %+v", s)
	}
	if got := w.read(Folder(winID) + "/domain.xml"); got != windows+"\n" {
		t.Errorf("domain.xml is\n%s", got)
	}
	if got := w.read(Folder(winID) + "/vm.json"); !strings.Contains(got, `"running": true`) ||
		!strings.Contains(strings.Join(strings.Fields(got), ""), `"path":"`+strings.ReplaceAll(disk2, " ", "")+`","included":false`) {
		t.Errorf("vm.json is\n%s", got)
	}
	if _, err := w.Source("vm:Gone", nil); refuse.Problem(err).Status != 404 {
		t.Errorf("a machine that isn't here: %v", err)
	}
	if err := os.Remove(w.host.Path(pid)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Source(winID, nil); refuse.Problem(err).Status != 409 {
		t.Errorf("without libvirt: %v", err)
	}
}

func TestList(t *testing.T) {
	w := newWorld(t)
	l := w.List()
	if len(l) != 1 || l[0].ID != winID || !l[0].Running || l[0].Size == nil || *l[0].Size != 40 || !slices.Equal(l[0].BackupIDs, []string{"nightly"}) {
		t.Errorf("list %+v", l)
	}
	for path, want := range map[string]int{"/mnt/user/domains": 1, "/mnt/cache/domains/Windows 11": 1, disk1: 1, "/mnt/user/media": 0} {
		if got := w.Keepers(path); len(got) != want {
			t.Errorf("keepers of %s: %v", path, got)
		}
	}
}

func TestHold(t *testing.T) {
	for mode, c := range map[string]struct{ during, did, said string }{
		Stop:  {"shut off", "shutdown Windows 11|start Windows 11", "shut down for its backup|started again|"},
		Pause: {"paused", "suspend Windows 11|resume Windows 11", "paused for its backup|resumed|"},
	} {
		t.Run(mode, func(t *testing.T) {
			w := newWorld(t)
			ctx, stop := context.WithCancel(t.Context())
			err, start := w.Hold(ctx, winID, apps.How{Mode: mode}, &w.said, func(context.Context) error {
				if got := w.virt.Get("Windows 11").State; got != c.during {
					t.Errorf("it is %s while it is read", got)
				}
				// It goes on whatever becomes of the run.
				stop()
				return nil
			})
			if err != nil || start != nil {
				t.Errorf("err %v, start %v", err, start)
			}
			if got := strings.Join(w.virt.Did(), "|"); got != c.did {
				t.Errorf("did %s", got)
			}
			if got := strings.ReplaceAll(w.said.String(), "\n", "|"); got != c.said {
				t.Errorf("said %s", got)
			}
			w.whole()
		})
	}
}

func TestSnapshot(t *testing.T) {
	w := newWorld(t)
	err, start := w.hold(Snapshot, func(context.Context) error {
		m := w.virt.Get("Windows 11")
		if m.State != "running" || strings.Count(m.Live, overlay+"'") != 2 || strings.Contains(m.Live, "virtio-win.iso"+overlay) {
			t.Errorf("it is %s, as\n%s", m.State, m.Live)
		}
		w.write(disk2+overlay, " and more")
		if got := w.read(disk2); got != "as it was" {
			t.Errorf("the disk changed to %q while it is read", got)
		}
		return nil
	})
	if err != nil || start != nil {
		t.Fatalf("err %v, start %v", err, start)
	}
	if got := w.read(disk2); got != "as it was and more" {
		t.Errorf("what was written meanwhile isn't in the disk: %q", got)
	}
	did := strings.Join(w.virt.Did(), "\n")
	for _, want := range []string{"--diskspec hdb,snapshot=no", "--diskspec hde,snapshot=no", "file=/mnt/user/domains/Windows 11/data,, old.img" + overlay, "blockcommit Windows 11 hdc --active --shallow --pivot"} {
		if !strings.Contains(did, want) {
			t.Errorf("no %q in\n%s", want, did)
		}
	}
	if strings.Contains(did, "--quiesce") {
		t.Error("asked an agent that isn't there")
	}
	w.whole()
}

func TestSnapshotAgent(t *testing.T) {
	w := newWorld(t)
	w.virt.Change("Windows 11", func(m *FakeMachine) {
		m.Live = strings.Replace(m.Live, "name='org.qemu.guest_agent.0'", "name='org.qemu.guest_agent.0' state='connected'", 1)
	})
	if err, start := w.hold(Snapshot, func(context.Context) error { return nil }); err != nil || start != nil {
		t.Fatalf("err %v, start %v", err, start)
	}
	if did := w.virt.Did(); !strings.HasSuffix(did[0], "--quiesce") {
		t.Errorf("did %q", did)
	}
}

// A machine isn't read when its disks can't be kept still.
func TestNotRead(t *testing.T) {
	for name, c := range map[string]struct {
		mode  string
		first func(w *world)
		why   string
	}{
		"deaf":    {Stop, func(w *world) { w.virt.Change("Windows 11", func(m *FakeMachine) { m.Deaf = true }) }, "didn't shut down within 10 minutes"},
		"no room": {Snapshot, func(w *world) { w.free = 1 << 30 }, "less than 8 GB free"},
		"refused": {Snapshot, func(w *world) { w.virt.Fail("virsh snapshot-create-as", errors.New("virsh: error: unsupported")) }, "error: unsupported"},
		"suspend": {Pause, func(w *world) { w.virt.Fail("virsh suspend", errors.New("virsh: error: busy")) }, "error: busy"},
		"silent":  {Stop, func(w *world) { w.virt.Fail("virsh list", errors.New("virsh: error: timeout")) }, "libvirt didn't answer"},
		"newer file": {Snapshot, func(w *world) {
			w.write(disk1+overlay, "x")
			if err := os.Chtimes(w.host.Path(disk1), time.Unix(9, 0), time.Unix(9, 0)); err != nil {
				w.t.Fatal(err)
			}
		}, "from an earlier snapshot"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c.first(w)
			err, start := w.hold(c.mode, func(context.Context) error { t.Error("it was read"); return nil })
			var not *apps.NotRead
			if !errors.As(err, &not) || !strings.Contains(err.Error(), c.why) || start != nil {
				t.Errorf("err %v, start %v", err, start)
			}
			if got := w.virt.Get("Windows 11").State; got != "running" {
				t.Errorf("it is %s", got)
			}
		})
	}
}

// One that shuts down after it was given up on is started again.
func TestLate(t *testing.T) {
	w := newWorld(t)
	w.virt.Change("Windows 11", func(m *FakeMachine) { m.Deaf = true })
	if err, _ := w.hold(Stop, func(context.Context) error { return nil }); err == nil {
		t.Fatal("it shut down")
	}
	w.settleNow()
	w.virt.Change("Windows 11", func(m *FakeMachine) { m.State, m.Live = "shut off", "" })
	w.settleNow()
	w.whole()
}

func TestNotRunning(t *testing.T) {
	for _, state := range []string{"shut off", "paused", "pmsuspended"} {
		for _, mode := range []string{Stop, Pause, Snapshot} {
			w := newWorld(t)
			w.virt.Change("Windows 11", func(m *FakeMachine) { m.State = state })
			read := false
			err, start := w.hold(mode, func(context.Context) error { read = true; return nil })
			if err != nil || start != nil || !read || len(w.virt.Did()) > 0 || w.virt.Get("Windows 11").State != state {
				t.Errorf("%s while %s: err %v, start %v, read %v, did %q", mode, state, err, start, read, w.virt.Did())
			}
		}
	}
}

// What a daemon that died left is put right by the next one, and what a server
// that went down left too.
func TestDied(t *testing.T) {
	for _, mode := range []string{Stop, Pause, Snapshot} {
		t.Run(mode, func(t *testing.T) {
			w := newWorld(t)
			func() {
				defer func() { _ = recover() }()
				_, _ = w.hold(mode, func(context.Context) error {
					if mode == Snapshot {
						w.write(disk1+overlay, " and more")
					}
					panic("killed")
				})
			}()
			w.open()
			w.settleNow()
			w.whole()
			if want := map[bool]string{true: "as it was and more", false: "as it was"}[mode == Snapshot]; w.read(disk1) != want {
				t.Errorf("the disk has %q", w.read(disk1))
			}
		})
	}
	t.Run("server", func(t *testing.T) {
		w := newWorld(t)
		func() {
			defer func() { _ = recover() }()
			_, _ = w.hold(Snapshot, func(context.Context) error {
				w.write(disk1+overlay, " and more")
				panic("killed")
			})
		}()
		w.virt.Down()
		if err := os.RemoveAll(w.host.Path("/var/run/unrest")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(w.host.Path("/var/run/unrest"), 0o700); err != nil {
			t.Fatal(err)
		}
		w.open()
		w.settleNow()
		if w.read(disk1) != "as it was and more" || w.virt.Get("Windows 11").XML != windows {
			t.Errorf("the disk has %q, and the machine is\n%s", w.read(disk1), w.virt.Get("Windows 11").XML)
		}
		if err := w.act("start", winUUID); err != nil {
			t.Fatal(err)
		}
		w.whole()
	})
}

func TestStuck(t *testing.T) {
	w := newWorld(t)
	w.virt.Fail("virsh blockcommit", errors.New("virsh: error: no space"))
	err, start := w.hold(Snapshot, func(context.Context) error { return nil })
	if err != nil || start == nil || !strings.Contains(apps.Told(start), "Merging is tried again") {
		t.Errorf("err %v, start %v", err, start)
	}
	if !strings.Contains(w.Stuck()[winID], "no space") {
		t.Errorf("stuck %v", w.Stuck())
	}
	var not *apps.NotRead
	if err, _ := w.hold(Snapshot, func(context.Context) error { t.Error("it was read"); return nil }); !errors.As(err, &not) {
		t.Errorf("on a snapshot still: %v", err)
	}
	w.virt.Fail("virsh blockcommit", nil)
	w.settleNow()
	if len(w.Stuck()) > 0 {
		t.Errorf("stuck %v", w.Stuck())
	}
	w.whole()
}

func TestStays(t *testing.T) {
	for _, mode := range []string{Stop, Snapshot} {
		w := newWorld(t)
		stopping := false
		w.Stays = func() bool { return stopping }
		_, start := w.hold(mode, func(context.Context) error { stopping = true; return nil })
		if !errors.Is(start, apps.ErrStays) {
			t.Errorf("%s: start %v", mode, start)
		}
		stopping = false
		w.settleNow()
		w.whole()
	}
}

func TestCouldNotStart(t *testing.T) {
	w := newWorld(t)
	w.virt.Fail("virsh start", errors.New("virsh: error: device is in use"))
	_, start := w.hold(Stop, func(context.Context) error { return nil })
	if start == nil || !strings.HasSuffix(apps.Told(start), "Start it on the VMs page.") {
		t.Errorf("start %v", start)
	}
	if got := w.Left(); !slices.Equal(got, []string{winID}) || !strings.Contains(w.Why(winID), "device is in use") {
		t.Errorf("left %v: %s", got, w.Why(winID))
	}
	w.virt.Fail("virsh start", nil)
	if err := w.act("start", winUUID); err != nil {
		t.Fatal(err)
	}
	w.settleNow()
	w.whole()
}

func backupOf(xml string, running bool) apps.Definition {
	return apps.Definition{Inspect: []byte(xml), App: fmt.Appendf(nil,
		`{"version":1,"kind":"vm","name":"Windows 11","uuid":%q,"autostart":true,"running":%v,"parts":[{"kind":"disk","path":%q,"included":true},{"kind":"disk","path":%q,"included":true}]}`,
		winUUID, running, disk1, disk2)}
}

func TestAsks(t *testing.T) {
	w := newWorld(t)
	more := strings.Replace(windows, "</devices>", `
    <hostdev mode='subsystem' type='pci' managed='yes'><source><address domain='0x0000' bus='0x01' slot='0x00' function='0x0'/></source></hostdev>
    <hostdev mode='subsystem' type='usb'><source><vendor id='0x046d'/><product id='0xc52b'/></source></hostdev>
    <filesystem type='mount'><source dir='/'/><target dir='all'/></filesystem>
    </devices>
    <qemu:commandline><qemu:arg value='-chardev'/><qemu:arg value='socket'/></qemu:commandline>`, 1)
	more = strings.Replace(more, "/usr/local/sbin/qemu<", "/mnt/user/x/qemu<", 1)
	got, err := w.Asks(winID, backupOf(more, true))
	want := []string{"The program /mnt/user/x/qemu", "The PCI device 0000:01:00.0", "The USB device 046d:c52b", "The folder /", "QEMU started with -chardev socket"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("asks %q, %v", got, err)
	}
	if got, err := w.Asks(winID, backupOf(windows, true)); err != nil || len(got) > 0 {
		t.Errorf("the one that is here asks %q, %v", got, err)
	}
	w.virt.Change("Windows 11", func(m *FakeMachine) { m.UUID = "other" })
	if _, err := w.Asks(winID, backupOf(windows, true)); refuse.Problem(err).Status != 409 {
		t.Errorf("another of that name: %v", err)
	}
	w.virt.Change("Windows 11", func(m *FakeMachine) { m.Name = "Old" })
	if got, err := w.Asks(winID, backupOf(windows, true)); err != nil || !slices.Equal(got, []string{"The file /mnt/user/isos/virtio-win.iso", "The device /dev/disk/by-id/ata-SSD"}) {
		t.Errorf("with none here it asks %q, %v", got, err)
	}
	for name, x := range map[string]string{
		"another's": strings.Replace(windows, "<name>Windows 11", "<name>Other", 1),
		"a type":    "<!DOCTYPE domain [<!ENTITY x 'y'>]>" + windows,
		"no XML":    "x",
	} {
		if _, err := w.Asks(winID, backupOf(x, true)); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}

func TestOwn(t *testing.T) {
	for p, want := range map[string]bool{
		nvram: true, TPM + "/" + winUUID: true, TPM: false, NVRAM + "/other_VARS.fd": false,
		NVRAM + "/" + winUUID + "/../../x": false, "/etc/libvirt/qemu.conf": false, "/etc/cron.d/x": false,
	} {
		if Own(p, winUUID) != want {
			t.Errorf("%s: %v", p, !want)
		}
	}
	if Own(NVRAM+"/x", "") {
		t.Error("a machine without a UUID owns NVRAM")
	}
}

func TestRestore(t *testing.T) {
	old := strings.Replace(windows, "pc-q35-9.2", "pc-q35-8.1", 1)
	t.Run("over the one here", func(t *testing.T) {
		w := newWorld(t)
		err, start := w.Restore(t.Context(), winID, backupOf(old, false), &w.said, func(context.Context) error {
			if got := w.virt.Get("Windows 11").State; got != "shut off" {
				t.Errorf("it is %s", got)
			}
			return nil
		})
		m := w.virt.Get("Windows 11")
		if err != nil || start != nil || m.State != "running" || m.XML != old {
			t.Errorf("err %v, start %v, it is %s as\n%s", err, start, m.State, m.XML)
		}
	})
	t.Run("failed", func(t *testing.T) {
		w := newWorld(t)
		err, start := w.Restore(t.Context(), winID, backupOf(old, true), &w.said, func(context.Context) error { return errors.New("no") })
		if err == nil || start != nil {
			t.Errorf("err %v, start %v", err, start)
		}
		w.whole()
	})
	t.Run("on another server", func(t *testing.T) {
		w := newWorld(t)
		w.virt.Change("Windows 11", func(m *FakeMachine) { m.Name, m.UUID, m.State = "Other", "other", "shut off" })
		def := backupOf(windows, true)
		if err, _ := w.Restore(t.Context(), winID, def, &w.said, func(context.Context) error { t.Error("called back"); return nil }); err == nil {
			t.Error("it went ahead without being accepted")
		}
		def.Accepted = true
		err, start := w.Restore(t.Context(), winID, def, &w.said, func(context.Context) error { return nil })
		if m := w.virt.Get("Windows 11"); err != nil || start != nil || m.State != "running" || !m.Autostart {
			t.Errorf("err %v, start %v, machine %+v", err, start, m)
		}
	})
	t.Run("not taken", func(t *testing.T) {
		w := newWorld(t)
		w.virt.Fail("virsh define", errors.New("virsh: error: unsupported machine type"))
		_, start := w.Restore(t.Context(), winID, backupOf(old, true), &w.said, func(context.Context) error { return nil })
		if !errors.Is(start, apps.ErrNotRemade) || !strings.Contains(start.Error(), "unsupported machine type") {
			t.Errorf("start %v", start)
		}
		w.whole()
	})
}
