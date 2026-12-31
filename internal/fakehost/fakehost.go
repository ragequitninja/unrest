// Package fakehost is an Unraid server for running the daemon where there is
// none, or none to spare: its shares, disks, apps, S3 storage and SSH servers
// are files and memory in one folder, and nothing outside it is changed or
// reached. Backups run, and restores write their files below the folder.
package fakehost

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/boot"
	"github.com/ragequitninja/unrest/internal/config"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/engine"
	"github.com/ragequitninja/unrest/internal/product"
	"github.com/ragequitninja/unrest/internal/vms"
)

// The mount table: four array disks, a cache pool and two USB disks, which stay
// when the array is stopped.
const (
	always = `40 1 8:1 / /boot rw - vfat /dev/sda1 rw
41 1 8:33 / /mnt/disks/Elements rw - ext4 /dev/sdc1 rw
42 1 8:49 / /mnt/disks/Seagate_8TB rw - xfs /dev/sdd1 rw
`
	started = `50 1 9:1 / /mnt/disk1 rw - xfs /dev/md1p1 rw
51 1 9:2 / /mnt/disk2 rw - xfs /dev/md2p1 rw
52 1 9:3 / /mnt/disk3 rw - xfs /dev/md3p1 rw
53 1 9:4 / /mnt/disk4 rw - xfs /dev/md4p1 rw
54 1 0:41 / /mnt/cache rw - btrfs /dev/nvme0n1p1 rw
55 1 0:43 / /mnt/user0 rw - fuse.shfs shfs rw
56 1 0:44 / /mnt/user rw - fuse.shfs shfs rw
`
)

const (
	usbDisk = "/mnt/disks/Elements"
	tb      = 1_000_000_000_000
	gb      = 1_000_000_000
	mb      = 1_000_000
)

// share is one of the server's. An exclusive one is only on the cache pool,
// and its folder in /mnt/user a link to it. Another's files are on disk, and
// on the cache pool until the mover takes them if cached.
type share struct {
	name, disk        string
	exclusive, cached bool
}

var shares = []share{
	{name: "appdata", exclusive: true},
	{name: "documents", disk: "disk1", cached: true},
	{name: "domains", exclusive: true},
	{name: "downloads", disk: "disk2"},
	{name: "isos", disk: "disk1"},
	{name: "media", disk: "disk4"},
	{name: "nextcloud", disk: "disk2"},
	{name: "photos", disk: "disk3"},
	{name: "system", exclusive: true},
}

// office is the SSH server that is never reached.
const office = "office.example.net"

// Host is the server. It implements folders.Host.
type Host struct {
	Restic *Restic
	Docker *Docker
	VMs    *vms.Fake
	Array  *array.Array
	Remote *dest.Remote
	// Pace is how long a step of a run takes, long enough to see it.
	Pace time.Duration

	dir   string
	empty bool
	files map[string]file

	mu     sync.Mutex
	array  array.State
	sync   array.Sync
	paused bool
}

// Open returns the server kept in dir, with its array started. It has a few
// weeks of backups, unless it is empty: then it has files and disks, and
// nothing else.
func Open(dir string, empty bool) (*Host, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	h := &Host{dir: dir, empty: empty, Pace: 250 * time.Millisecond, files: map[string]file{}, Array: array.New(dir)}
	for _, f := range tree(empty) {
		h.files[f.path] = f
	}
	if h.Remote, err = remote(); err != nil {
		return nil, err
	}
	if h.Docker, err = newDocker(h); err != nil {
		return nil, err
	}
	h.VMs = newMachines(h)
	if h.Restic, err = openRestic(h); err != nil {
		return nil, err
	}
	if _, err = os.Stat(h.Path("/mnt")); errors.Is(err, fs.ErrNotExist) {
		err = h.build()
	}
	return h, errors.Join(err, h.SetArray(array.Started))
}

// Env is the daemon's surroundings on the server.
func (h *Host) Env() engine.Env {
	return engine.Env{
		Config: h.Path(boot.Own), Run: h.Path("/var/run/" + product.Name), Restic: h.Restic, Files: h, Array: h.Array,
		Docker: h.Docker, Virsh: h.VMs, Boot: boot.New(h), Remote: h.Remote, Version: "2026.12.29", Seed: h.seed,
	}
}

// SetArray starts or stops the array, without telling the daemon.
func (h *Host) SetArray(s array.State) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.array = s
	h.Docker.Down(s != array.Started)
	const (
		running = "/var/run/libvirt/qemu/Home Assistant.xml"
		pid     = "/var/run/libvirt/libvirtd.pid"
	)
	if s != array.Started {
		h.sync, h.paused = "", false
		_, _ = os.Remove(h.Path(running)), os.Remove(h.Path(pid))
	} else if err := errors.Join(h.put(running, runningMachine), h.put(pid, "5100\n")); err != nil {
		return err
	}
	return h.vars()
}

// SetSync starts a parity check, a rebuild or another array.Sync, pauses it, or
// with "" ends it.
func (h *Host) SetSync(s array.Sync, paused bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sync, h.paused = s, paused
	return h.vars()
}

// SetMover starts the mover or ends it. It moves nothing.
func (h *Host) SetMover(on bool) error {
	const pid = "/var/run/mover.pid"
	if !on {
		err := os.Remove(h.Path(pid))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return errors.Join(h.put("/proc/4242/cmdline", "/bin/bash\x00/usr/local/sbin/mover\x00start\x00"), h.put(pid, "4242\n"))
}

var actions = map[array.Sync]string{
	array.ParityCheck: "check P", array.ParitySync: "recon P", array.Rebuild: "recon D3", array.ReadCheck: "check", array.Clear: "clear",
}

// vars writes emhttp's state of the server. It is renamed into place, as the
// daemon may be reading it.
func (h *Host) vars() error {
	const total = 13_672_382_412
	resync, pos := 0, 0
	if h.sync != "" {
		pos = total / 3
		if !h.paused {
			resync = total
		}
	}
	state := string(h.array)
	const name = "/var/local/emhttp/var.ini"
	text := fmt.Sprintf(`version="7.4.0"
NAME="Tower"
timeZone="Europe/London"
startMode="Normal"
fsState="%s"
mdState="%s"
mdResync="%d"
mdResyncPos="%d"
mdResyncAction="%s"
mdResyncSize="%d"
shareMoverActive="no"
`, strings.ToUpper(state[:1])+state[1:], strings.ToUpper(state), resync, pos, actions[h.sync], total)
	if err := h.put(name+".new", text); err != nil {
		return err
	}
	return os.Rename(h.Path(name+".new"), h.Path(name))
}

func (h *Host) put(p, text string) error {
	return h.write(h.Path(p), file{text: text, size: int64(len(text)), mod: time.Now()})
}

// build writes the server's files, each as large as it says and holding
// nothing but the few with text.
func (h *Host) build() error {
	for _, d := range []string{
		"/mnt/disk1", "/mnt/disk2", "/mnt/disk3/media", "/mnt/disk4", "/mnt/cache/system/" + product.Name, "/mnt/cache/transcode",
		"/mnt/user0", "/mnt/user/downloads/incomplete", volume, usbDisk + "/old_laptop", "/mnt/disks/Seagate_8TB",
	} {
		if err := os.MkdirAll(h.Path(d), 0o755); err != nil {
			return err
		}
	}
	if !h.empty {
		if err := os.MkdirAll(h.Path(usbDisk+"/backups"), 0o755); err != nil {
			return err
		}
	}
	var ini strings.Builder
	for _, s := range shares {
		use, exclusive := "no", "no"
		switch {
		case s.exclusive:
			use, exclusive = "only", "yes"
			if err := os.MkdirAll(h.Path("/mnt/cache/"+s.name), 0o755); err != nil {
				return err
			}
			if err := os.Symlink("../cache/"+s.name, h.Path("/mnt/user/"+s.name)); err != nil {
				return err
			}
		case s.cached:
			use = "yes"
		}
		pool := "cache"
		if use == "no" {
			pool = ""
		}
		fmt.Fprintf(&ini, "[%q]\nname=%q\nuseCache=%q\ncachePool=%q\ncachePool2=\"\"\nexclusive=%q\n", s.name, s.name, use, pool, exclusive)
	}
	for _, f := range h.files {
		if f.gone {
			continue
		}
		if f.changed {
			f.mod = f.mod.AddDate(0, 0, 40)
			f.size += 1300
		}
		if err := h.write(h.Path(f.path), f); err != nil {
			return err
		}
		if err := h.place(f); err != nil {
			return err
		}
	}
	for p, text := range map[string]string{
		"/var/local/emhttp/shares.ini": ini.String(),
		"/run/udev/data/b8:33":         "E:ID_BUS=usb\nE:ID_VENDOR=WD\nE:ID_MODEL=Elements\nE:ID_PART_ENTRY_DISK=8:32\n",
		"/sys/dev/block/8:32/size":     fmt.Sprintln(14 * tb / 512),
		"/run/udev/data/b8:49":         "E:ID_BUS=usb\nE:ID_VENDOR=Seagate\nE:ID_MODEL=Expansion\nE:ID_PART_ENTRY_DISK=8:48\n",
		"/sys/dev/block/8:48/size":     fmt.Sprintln(8 * tb / 512),
	} {
		if err := h.put(p, text); err != nil {
			return err
		}
	}
	own := h.Path(boot.Own)
	if err := os.MkdirAll(own, 0o700); err != nil {
		return err
	}
	conf, err := config.Open(own)
	if err != nil {
		return err
	}
	return conf.Write(map[string]any{config.Server: serverID})
}

// place gives a share's file its other name, on the disk or the pool it is on.
func (h *Host) place(f file) error {
	rel, ok := strings.CutPrefix(f.path, "/mnt/user/")
	if !ok {
		return nil
	}
	name, _, _ := strings.Cut(rel, "/")
	i := slices.IndexFunc(shares, func(s share) bool { return s.name == name })
	if i < 0 || shares[i].exclusive {
		return nil
	}
	on := shares[i].disk
	switch {
	case shares[i].cached && f.changed:
		on = "cache"
	case strings.HasPrefix(rel, "media/films/"):
		on = "disk3"
	}
	to := h.Path(path.Join("/mnt", on, rel))
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.Link(h.Path(f.path), to)
}

func (h *Host) write(name string, f file) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(name, []byte(f.text), 0o644); err != nil {
		return err
	}
	if err := os.Truncate(name, f.size); err != nil {
		return err
	}
	return os.Chtimes(name, f.mod, f.mod)
}

// Path implements folders.Host.
func (h *Host) Path(p string) string { return filepath.Join(h.dir, filepath.FromSlash(p)) }

// Mounts implements folders.Host.
func (h *Host) Mounts() (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.array != array.Started {
		return always, nil
	}
	return always + started, nil
}

// Room implements folders.Host.
func (h *Host) Room(p string) (size, free int64, err error) {
	for _, s := range shares {
		if s.exclusive && under(p, []string{"/mnt/user/" + s.name}) {
			p = "/mnt/cache"
		}
	}
	for _, d := range []struct {
		dir        string
		size, free int64
	}{
		{usbDisk, 14 * tb, 3_660 * gb}, {"/mnt/disks/Seagate_8TB", 8 * tb, 7_940 * gb}, {"/mnt/cache", 1 * tb, 412 * gb},
		{"/mnt/disk1", 14 * tb, 9_120 * gb}, {"/mnt/disk2", 14 * tb, 10_800 * gb}, {"/mnt/disk3", 14 * tb, 6_310 * gb}, {"/mnt/disk4", 14 * tb, 2_810 * gb},
		{"/boot", 32 * gb, 29 * gb},
	} {
		if under(p, []string{d.dir}) {
			return d.size, d.free, nil
		}
	}
	return 57 * tb, 29_452 * gb, nil
}

// remote is every S3 storage and SSH server there is, all but office
// answering.
func remote() (*dest.Remote, error) {
	seed := sha256.Sum256([]byte("the fake host's servers"))
	key := ed25519.NewKeyFromSeed(seed[:])
	pub, err := ssh.NewPublicKey(key.Public())
	if err != nil {
		return nil, err
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1)},
		&x509.Certificate{SerialNumber: big.NewInt(1)}, key.Public(), key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return &dest.Remote{Key: pub, Cert: cert, Fail: func(addr string) error {
		if addr == office {
			return syscall.EHOSTUNREACH
		}
		return nil
	}}, err
}

// wait takes n steps' time.
func (h *Host) wait(ctx context.Context, n int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(n) * h.Pace):
		return nil
	}
}

func under(p string, roots []string) bool {
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, strings.TrimSuffix(path.Clean(r), "/")+"/") {
			return true
		}
	}
	return false
}
