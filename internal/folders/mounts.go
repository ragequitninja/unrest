package folders

import (
	"bufio"
	"cmp"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Where things are on a server.
const (
	Mnt  = "/mnt"
	User = "/mnt/user"
)

type mount struct {
	dir, fstype, source, dev string
	// readOnly is so for this mount or for its whole file system.
	readOnly bool
}

// memory are the file systems whose files are gone with the power. Unassigned
// Devices puts one on /mnt/disks, so that a folder left there without its
// disk can't fill the server's memory.
var memory = []string{"tmpfs", "ramfs", "rootfs", "devtmpfs", "overlay"}

// far are those another server or a program answers for, where a database can
// be damaged. An NTFS disk is fuseblk, and local.
func (m mount) far() bool {
	return strings.HasPrefix(m.fstype, "fuse.") || strings.HasPrefix(m.fstype, "nfs") || slices.Contains([]string{"cifs", "smb3", "9p", "ceph"}, m.fstype)
}

// remote is so for storage that isn't this server's, or is but by another way,
// as rclone's and mergerfs's mounts.
func (m mount) remote() bool { return m.far() && m.fstype != "fuse.shfs" }

func hasOption(list, name string) bool { return slices.Contains(strings.Split(list, ","), name) }

type table []mount

func parseMounts(text string) table {
	var out table
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		sep := slices.Index(fields, "-")
		if sep < 5 || len(fields) < sep+3 {
			continue
		}
		m := mount{dir: unescape(fields[4]), fstype: fields[sep+1], source: unescape(fields[sep+2]), dev: fields[2]}
		m.readOnly = hasOption(fields[5], "ro") || len(fields) > sep+3 && hasOption(fields[sep+3], "ro")
		out = append(out, m)
	}
	return out
}

// unescape undoes mountinfo's octal escapes (\040 for a space).
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// at returns the last mount at dir, which is the one in use, unless it is of
// memory: nothing is kept there.
func (t table) at(dir string) (mount, bool) {
	for _, m := range slices.Backward(t) {
		if m.dir == dir {
			return m, !slices.Contains(memory, m.fstype)
		}
	}
	return mount{}, false
}

// MountedAt reports whether dir of h is a mount point of a file system that keeps
// its files, and whether that can be written to.
func MountedAt(h interface{ Mounts() (string, error) }, dir string) (ok, writable bool) {
	text, _ := h.Mounts()
	m, ok := parseMounts(text).at(dir)
	return ok, ok && !m.readOnly
}

// holding returns the mount p is on.
func (t table) holding(p string) mount {
	var best mount
	for _, m := range t {
		if within(p, m.dir) && len(m.dir) >= len(best.dir) {
			best = m
		}
	}
	return best
}

var arrayDisk = regexp.MustCompile(`^disk[0-9]+$`)

// Kinds of place a path can be in.
const (
	kindShare  = "share"
	kindPool   = "pool"
	kindArray  = "array"
	kindDevice = "device"
	kindRemote = "remote"
)

// where is the place a path is in: its kind, its name, its root and the
// path below the root.
type where struct{ kind, name, root, rest string }

// locate places p, an absolute clean path, by its text alone.
func locate(p string) where {
	rel, ok := strings.CutPrefix(p, Mnt+"/")
	if !ok {
		return where{}
	}
	parts := strings.Split(rel, "/")
	at := func(kind string, n int) where {
		if len(parts) < n {
			return where{}
		}
		return where{kind: kind, name: parts[n-1], root: path.Join(Mnt, path.Join(parts[:n]...)), rest: path.Join(parts[n:]...)}
	}
	switch parts[0] {
	case "user":
		return at(kindShare, 2)
	case "disks":
		return at(kindDevice, 2)
	case "remotes":
		return at(kindRemote, 2)
	case "user0", "addons", "rootshare", "RecycleBin":
		return where{}
	}
	if arrayDisk.MatchString(parts[0]) {
		return at(kindArray, 1)
	}
	return at(kindPool, 1)
}

// within reports whether p is dir or inside it.
func within(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/")
}

// Label writes out a folder as the owner knows it: "documents/Taxes",
// "Cache pool › appdata", "Array disk 3 › films".
func (f *Folders) Label(p string) string {
	w := locate(path.Clean(p))
	if w.kind == kindShare {
		return path.Join(w.name, w.rest)
	}
	head := f.placeLabel(w)
	switch {
	case head == "":
		return p
	case w.rest != "":
		return head + " › " + w.rest
	}
	return head
}

// placeLabel is the pool or disk w is in, by name.
func (f *Folders) placeLabel(w where) string {
	switch w.kind {
	case kindPool:
		return strings.ToUpper(w.name[:1]) + w.name[1:] + " pool"
	case kindArray:
		return "Array disk " + strings.TrimPrefix(w.name, "disk")
	case kindDevice:
		if m, ok := f.mounts().at(w.root); ok {
			if d := f.device(m.dev); d.model != "" && d.size > 0 {
				return d.model + " " + diskSize(d.size)
			} else if d.model != "" {
				return d.model
			}
		}
	}
	return w.name
}

// natural orders names as people do: disk2 before disk10.
func natural(a, b string) int {
	split := func(s string) (string, int) {
		i := len(s)
		for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
			i--
		}
		n, _ := strconv.Atoi(s[i:])
		return strings.ToLower(s[:i]), n
	}
	x, n := split(a)
	y, m := split(b)
	return cmp.Or(strings.Compare(x, y), n-m, strings.Compare(a, b))
}

// device is what udev knows of a block device, by major:minor.
type device struct {
	model string
	usb   bool
	// size is the whole disk's, in bytes.
	size int64
}

func (f *Folders) device(majmin string) device {
	props := f.udev(majmin)
	d := device{usb: props["ID_BUS"] == "usb"}
	d.model = strings.Join(strings.Fields(cmp.Or(udevText(props["ID_VENDOR_ENC"]), props["ID_VENDOR"])+" "+
		cmp.Or(udevText(props["ID_MODEL_ENC"]), strings.ReplaceAll(props["ID_MODEL"], "_", " "))), " ")
	disk := cmp.Or(props["ID_PART_ENTRY_DISK"], majmin)
	if b, err := os.ReadFile(f.host.Path("/sys/dev/block/" + disk + "/size")); err == nil {
		sectors, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		d.size = sectors * 512
	}
	return d
}

// udev reads udev's record of a block device: its E: lines.
func (f *Folders) udev(majmin string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(f.host.Path("/run/udev/data/b" + majmin))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		if kv, ok := strings.CutPrefix(line, "E:"); ok {
			if k, v, ok := strings.Cut(kv, "="); ok {
				out[k] = v
			}
		}
	}
	return out
}

// udevText undoes udev's \xNN escapes.
func udevText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && s[i+1] == 'x' {
			if n, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// diskSize writes a disk's size as its maker does, in decimal: "22 TB".
func diskSize(n int64) string {
	v, unit := float64(n)/1e12, "TB"
	if v < 1 {
		v, unit = float64(n)/1e9, "GB"
	}
	prec := 1
	if v >= 10 {
		prec = 0
	}
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', prec, 64), ".0") + " " + unit
}
