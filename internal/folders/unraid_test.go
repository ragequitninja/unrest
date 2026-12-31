package folders

import (
	"slices"
	"testing"
	"time"
)

// running is what libvirt 11.3 keeps of a paused machine with a snapshot, less
// what isn't read.
const running = `<!--
WARNING: THIS IS AN AUTO-GENERATED FILE. CHANGES TO IT ARE LIKELY TO BE
OVERWRITTEN AND LOST. Changes to this xml configuration should be made using:
  virsh edit 72b5739f-9656-4c5a-86db-e8c8d494bffe
or other application using the libvirt API.
-->

<domstatus state='paused' reason='user' pid='7012'>
  <monitor path='/var/lib/libvirt/qemu/domain-2-Windows 11/monitor.sock' type='unix'/>
  <devices>
    <device alias='virtio-disk0'/>
  </devices>
  <domain type='qemu' id='2'>
    <name>Windows 11</name>
    <devices>
      <emulator>/usr/bin/qemu-system-x86_64</emulator>
      <disk type='file' device='disk'>
        <driver name='qemu' type='qcow2'/>
        <source file='/mnt/user/domains/Windows 11/vdisk1.s1' index='3'>
          <privateData>
            <nodenames>
              <nodename type='storage' name='libvirt-3-storage'/>
            </nodenames>
          </privateData>
        </source>
        <backingStore type='file' index='2'>
          <format type='raw'/>
          <source file='/mnt/user/Photos/base.img'/>
          <backingStore/>
        </backingStore>
        <target dev='vda' bus='virtio'/>
      </disk>
      <disk type='block' device='disk'>
        <source dev='/dev/disk/by-id/ata-x'/>
      </disk>
      <disk type='file' device='cdrom'>
        <source file='/mnt/user/isos/x &amp; y.iso' index='1'/>
        <readonly/>
      </disk>
    </devices>
  </domain>
</domstatus>
`

func TestMachines(t *testing.T) {
	h := newHost(t)
	for _, d := range []string{"mnt/user/domains/Windows 11", "mnt/cache/domains/Windows 11", "mnt/user/domains/other", "mnt/user/isos"} {
		h.mkdir(d)
	}
	got := func(p string) []string { return h.f.Describe(p).Machines }
	if m := got("/mnt/user/domains"); m != nil {
		t.Errorf("without libvirt: %q", m)
	}
	h.file("var/run/libvirt/qemu/Windows 11.xml", running)
	h.file("var/run/libvirt/qemu/cut.xml", running[:900])
	h.file("var/run/libvirt/qemu/driver.pid", "123")
	for p, want := range map[string][]string{
		"/mnt/user/domains":             {"Windows 11"},
		"/mnt/user/domains/Windows 11":  {"Windows 11"},
		"/mnt/cache/domains/Windows 11": {"Windows 11"},
		"/mnt/user/domains/other":       nil,
		"/mnt/user/isos":                nil,
		"/mnt/user/Photos":              nil,
	} {
		if m := got(p); !slices.Equal(m, want) {
			t.Errorf("%s: %q, want %q", p, m, want)
		}
	}
}

func TestLibvirt(t *testing.T) {
	for cfg, want := range map[string]string{
		"": "/mnt/user/system/libvirt/libvirt.img",
		"SERVICE=\"enable\"\r\nIMAGE_FILE=\"/mnt/tank/vm/libvirt.img\"\r\n": "/mnt/tank/vm/libvirt.img",
		"IMAGE_FILE=\"/mnt/cache/libvirt/\"\n":                              "/mnt/cache/libvirt",
		"IMAGE_FILE=\"/mnt/user/\"\n":                                       "",
	} {
		h := newHost(t)
		if cfg != "" {
			h.file("boot/config/domain.cfg", cfg)
		}
		if got := h.f.libvirt(); got != want {
			t.Errorf("%q: %q, want %q", cfg, got, want)
		}
		if want != "" && !slices.Contains(h.f.Never(), want) {
			t.Errorf("%s would be read", want)
		}
	}
}

func TestSuggest(t *testing.T) {
	h := newHost(t)
	if got := h.f.Suggest(); got != "" {
		t.Errorf("without a system share: %s", got)
	}
	h.mkdir("mnt/disk1/system")
	h.mkdir("mnt/user/system")
	if got := h.f.Suggest(); got != "/mnt/disk1" {
		t.Errorf("on the array: %q", got)
	}
	h.mkdir("mnt/cache/system")
	for _, c := range []struct{ use, pool, want string }{
		{"only", "cache", "/mnt/cache"},
		{"prefer", "cache", "/mnt/cache"},
		{"yes", "cache", "/mnt/disk1"},
	} {
		h.file("var/local/emhttp/shares.ini", "[\"system\"]\nname=\"system\"\nuseCache=\""+c.use+"\"\ncachePool=\""+c.pool+"\"\ncachePool2=\"\"\n")
		if got := h.f.Suggest(); got != c.want {
			t.Errorf("useCache %s: %q, want %q", c.use, got, c.want)
		}
		if err := h.f.DataFolder("/mnt/cache/system/history"); (err == nil) != (c.want == "/mnt/cache") {
			t.Errorf("useCache %s: %v", c.use, err)
		}
	}
	h.link("/mnt/tank/system", "/mnt/user/exclusive")
	h.mkdir("mnt/disks/stick/system")
	h.fake.SetMounts(mountinfo(stopped))
	if got := h.f.Suggest(); got != "" {
		t.Errorf("the array stopped: %q", got)
	}
}

func TestMountinfo(t *testing.T) {
	const text = `22 1 0:21 / / rw,relatime shared:1 - rootfs rootfs rw,size=8056808k
36 22 8:1 / /boot rw,noatime,nodiratime shared:15 - vfat /dev/sda1 rw,fmask=0177,dmask=0077,shortname=mixed,flush
50 22 9:1 / /mnt/disk1 rw,noatime - xfs /dev/md1p1 rw,attr2
51 22 0:41 / /mnt/my\040pool rw,noatime shared:20 master:3 propagate_from:2 - btrfs /dev/mapper/sdb1 rw,space_cache=v2
52 22 0:42 /sub/vol /mnt/tab\011and\134slash rw - zfs tank/a\040b rw,xattr
53 22 7:3 / /mnt/disks/iso ro,relatime shared:9 - iso9660 /dev/loop3 rw
54 22 8:33 / /mnt/disks/ro rw,relatime shared:9 - ntfs3 /dev/sdc1 ro,uid=99
broken line
55 22 0:50 / /mnt/user rw,nosuid,nodev,noatime - fuse.shfs shfs rw,user_id=0
`
	got := parseMounts(text)
	want := table{
		{"/", "rootfs", "rootfs", "0:21", false},
		{"/boot", "vfat", "/dev/sda1", "8:1", false},
		{"/mnt/disk1", "xfs", "/dev/md1p1", "9:1", false},
		{"/mnt/my pool", "btrfs", "/dev/mapper/sdb1", "0:41", false},
		{"/mnt/tab\tand\\slash", "zfs", "tank/a b", "0:42", false},
		{"/mnt/disks/iso", "iso9660", "/dev/loop3", "7:3", true},
		{"/mnt/disks/ro", "ntfs3", "/dev/sdc1", "8:33", true},
		{"/mnt/user", "fuse.shfs", "shfs", "0:50", false},
	}
	if !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	if m := got.holding("/mnt/disks/roof/x"); m.dir != "/" {
		t.Errorf("held by %s", m.dir)
	}
	if _, ok := append(got, mount{"/mnt/disk1", "tmpfs", "tmpfs", "0:9", false}).at("/mnt/disk1"); ok {
		t.Error("a disk with memory mounted over it")
	}
}

// A folder whose disk goes while it is measured keeps the size it had, and
// isn't walked again for every page that asks.
func TestGoneWhileMeasured(t *testing.T) {
	h := newHost(t)
	h.f.Record("/mnt/disks/wd", 1234, 5, time.Now().Add(-2*Stale))
	h.write("mnt/disks/wd/old-laptop/a", 1)
	first := true
	h.f.host = &flicker{Fake: h.fake, mounts: func() string {
		if first {
			first = false
			return mountinfo(started)
		}
		return mountinfo(started[:10])
	}}
	h.f.Want("/mnt/disks/wd")
	h.idle()
	if b, n, _, _ := h.f.Size("/mnt/disks/wd"); b != 1234 || n != 5 {
		t.Errorf("%d bytes, %d files", b, n)
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if h.f.failed["/mnt/disks/wd"].IsZero() {
		t.Error("not remembered to have failed")
	}
}

type flicker struct {
	*Fake
	mounts func() string
}

func (f *flicker) Mounts() (string, error) { return f.mounts(), nil }
