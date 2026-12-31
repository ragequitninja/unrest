// Package array says what the array, the mover and a parity check are doing,
// and what the server is called, as emhttp and the kernel tell it.
package array

import (
	"bytes"
	"cmp"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// State is the array's.
type State string

const (
	// Started is the only state in which /mnt/user, the array's disks and the
	// pools can be used. Maintenance mode is Stopped, as nothing is mounted.
	Started  State = "started"
	Starting State = "starting"
	Stopping State = "stopping"
	Stopped  State = "stopped"
)

// Sync is what the array's driver goes over every disk for.
type Sync string

const (
	NoSync      Sync = ""
	ParityCheck Sync = "parity_check"
	// ParitySync makes parity that isn't valid yet.
	ParitySync Sync = "parity_sync"
	// Rebuild writes a data disk again from the others.
	Rebuild Sync = "rebuild"
	// ReadCheck reads the disks of an array without parity.
	ReadCheck Sync = "read_check"
	Clear     Sync = "clear"
)

// Status is the contract's Array.
type Status struct {
	State State `json:"state"`
	Mover bool  `json:"mover"`
	// ParityCheck is any Sync that is running, not one paused.
	ParityCheck bool `json:"parity_check"`

	// Sync is the one begun and not over, running or paused.
	Sync   Sync `json:"-"`
	Paused bool `json:"-"`
}

// Server is what the server says of itself. Each is "" when it can't be
// read. TimeZone is as in Europe/London, and "" for one of the owner's making.
type Server struct {
	Name, OSVersion, TimeZone string
}

// Array reads files, all in memory, on every call, so its answers can be asked
// for as often as wanted and are never stale. It is used with the array
// started or not, and from any goroutine.
type Array struct {
	root string

	mu   sync.Mutex
	zone zone
}

// zone is the server's time zone as last read.
type zone struct {
	name string
	loc  *time.Location
	at   time.Time
}

// New reads the server whose files are below root, "/" but for tests.
func New(root string) *Array { return &Array{root: root} }

func (a *Array) path(p string) string { return filepath.Join(a.root, p) }

// Status is how things are now. When emhttp's state can't be read the array
// is Stopped.
func (a *Array) Status() Status {
	v := a.vars()
	s := Status{State: Stopped, Mover: a.moving()}
	switch v["fsState"] {
	// Disks are formatted and cleared in an array that is started.
	case "Started", "Formatting", "Clearing":
		if v["startMode"] != "Maintenance" {
			s.State = Started
		}
	case "Starting", "Copying":
		s.State = Starting
	case "Stopping":
		s.State = Stopping
	}
	// The position stays while a check is paused; mdResync is what is being
	// gone over now.
	if positive(v["mdResyncPos"]) || positive(v["mdResync"]) {
		s.Sync = syncOf(v["mdResyncAction"])
		s.ParityCheck = positive(v["mdResync"])
		s.Paused = !s.ParityCheck
	}
	return s
}

func positive(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0
}

// syncOf reads the driver's action, such as "check P", "recon D3" or "clear".
func syncOf(action string) Sync {
	f := strings.Fields(action)
	switch {
	case len(f) == 0:
		return ParityCheck
	case f[0] == "clear":
		return Clear
	case f[0] == "recon" && len(f) > 1 && (f[1] == "P" || f[1] == "Q"):
		return ParitySync
	case f[0] == "recon":
		return Rebuild
	case len(f) == 1:
		return ReadCheck
	}
	return ParityCheck
}

// Server is the server's name, version and time zone.
func (a *Array) Server() Server {
	v := a.vars()
	s := Server{Name: v["NAME"], OSVersion: v["version"], TimeZone: v["timeZone"]}
	if f, err := ReadINI(a.path("/etc/unraid-version")); err == nil && f[""]["version"] != "" {
		s.OSVersion = f[""]["version"]
	}
	if s.TimeZone == "custom" {
		s.TimeZone = ""
	}
	return s
}

// zoneFor is how long a time zone read is used for.
const zoneFor = 5 * time.Second

// Zone is the server's time zone as it is set now: one changed in the settings
// isn't seen by a program that is running.
func (a *Array) Zone() *time.Location {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.zone.loc != nil && time.Since(a.zone.at) < zoneFor {
		return a.zone.loc
	}
	name := a.vars()["timeZone"]
	if a.zone.loc == nil || name != a.zone.name && name != "" || name == "custom" {
		a.zone.loc, a.zone.name = a.load(name), name
	}
	a.zone.at = time.Now()
	return a.zone.loc
}

func (a *Array) load(name string) *time.Location {
	if name != "" && name != "custom" {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	if b, err := os.ReadFile(a.path("/etc/localtime")); err == nil {
		if loc, err := time.LoadLocationFromTZData("Local", b); err == nil {
			return loc
		}
	}
	return time.Local
}

// Unmountable are the array's disks and the pools that Unraid couldn't mount,
// by the names they have in /mnt. The array starts without them, and what the
// shares keep there is missing from /mnt/user.
func (a *Array) Unmountable() []string {
	if !positive(a.vars()["fsNumUnmountable"]) {
		return nil
	}
	ini, _ := ReadINI(a.path("/var/local/emhttp/disks.ini"))
	var out []string
	for name, d := range ini {
		if !strings.HasPrefix(d["fsStatus"], "Unmountable") {
			continue
		}
		if name = cmp.Or(d["name"], name); d["type"] != "Data" && !arrayDisk.MatchString(name) {
			// A pool's disks are its name with a number.
			name, _, _ = strings.Cut(name, "~")
			name = strings.TrimRight(name, "0123456789")
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

var arrayDisk = regexp.MustCompile(`^disk[0-9]+$`)

// moving reports whether the mover runs. Its pid file outlives a mover that
// was killed, and the number may be another program's by then.
func (a *Array) moving() bool {
	b, err := os.ReadFile(a.path("/var/run/mover.pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return false
	}
	cmd, err := os.ReadFile(a.path("/proc/" + strconv.Itoa(pid) + "/cmdline"))
	return err == nil && bytes.Contains(cmd, []byte("mover"))
}

const (
	varTries = 10
	varWait  = 20 * time.Millisecond
)

// vars reads emhttp's state. emhttp writes the file again every few seconds,
// and a read in the middle would make a started array look stopped, so one
// that isn't whole is read again.
func (a *Array) vars() map[string]string {
	for try := range varTries {
		if try > 0 {
			time.Sleep(varWait)
		}
		b, _ := os.ReadFile(a.path("/var/local/emhttp/var.ini"))
		if v := parseINI(string(b))[""]; bytes.HasSuffix(b, []byte("\n")) && v["fsState"] != "" {
			return v
		}
	}
	return map[string]string{}
}
