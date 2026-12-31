package array

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// varINI is emhttp's state with the array started and nothing going on, less
// the lines nothing here reads.
const varINI = `version="7.4.1"
MAX_ARRAYSZ="30"
NAME="Tower"
timeZone="Europe/London"
COMMENT="Media \"and\" files = all"
SECURITY="user"
mdNumDisks="4"
mdResync="0"
mdResyncAction="check P"
mdResyncSize="13672382412"
mdResyncCorr="1"
mdResyncPos="0"
mdResyncDb="0"
mdResyncDt="0"
mdState="STARTED"
startMode="Normal"
fsState="Started"
fsNumUnmountable="0"
fsProgress=""
shareCount="9"
shareMoverActive="no"
csrf_token="0123456789ABCDEF"
`

func server(t *testing.T) *Array {
	a := New(t.TempDir())
	put(t, a, "/var/local/emhttp/var.ini", varINI)
	return a
}

func put(t *testing.T, a *Array, name, text string) {
	t.Helper()
	p := a.path(name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// with is varINI with some values changed.
func with(kv ...string) string {
	out := varINI
	for i := 0; i < len(kv); i += 2 {
		start := strings.Index(out, "\n"+kv[i]+`="`) + 1
		end := start + strings.Index(out[start:], "\n")
		out = out[:start] + kv[i] + `="` + kv[i+1] + `"` + out[end:]
	}
	return out
}

func TestState(t *testing.T) {
	a := server(t)
	for _, c := range []struct {
		fs, mode string
		want     State
	}{
		{"Started", "Normal", Started},
		{"Started", "Maintenance", Stopped},
		{"Formatting", "Normal", Started},
		{"Clearing", "Normal", Started},
		{"Copying", "Normal", Starting},
		{"Starting", "Normal", Starting},
		{"Stopping", "Normal", Stopping},
		{"Stopped", "Normal", Stopped},
		{"Something new", "Normal", Stopped},
	} {
		put(t, a, "/var/local/emhttp/var.ini", with("fsState", c.fs, "startMode", c.mode))
		if got := a.Status().State; got != c.want {
			t.Errorf("%s in %s: %s, want %s", c.fs, c.mode, got, c.want)
		}
	}
}

func TestSync(t *testing.T) {
	a := server(t)
	for _, c := range []struct {
		action, resync, pos string
		sync                Sync
		runs, paused        bool
	}{
		{"check P", "0", "0", NoSync, false, false},
		{"check P", "13672382412", "2048", ParityCheck, true, false},
		{"check P Q", "13672382412", "0", ParityCheck, true, false},
		{"check P", "0", "2048", ParityCheck, false, true},
		{"check", "13672382412", "2048", ReadCheck, true, false},
		{"recon P", "13672382412", "2048", ParitySync, true, false},
		{"recon D3", "13672382412", "2048", Rebuild, true, false},
		{"recon D3", "0", "2048", Rebuild, false, true},
		{"recon D3", "0", "0", NoSync, false, false},
		{"clear", "13672382412", "2048", Clear, true, false},
	} {
		put(t, a, "/var/local/emhttp/var.ini", with("mdResyncAction", c.action, "mdResync", c.resync, "mdResyncPos", c.pos))
		s := a.Status()
		if s.Sync != c.sync || s.ParityCheck != c.runs || s.Paused != c.paused {
			t.Errorf("%s, %s at %s: %+v", c.action, c.resync, c.pos, s)
		}
	}
}

func TestMover(t *testing.T) {
	a := server(t)
	put(t, a, "/proc/4711/cmdline", "/bin/bash\x00/usr/local/sbin/mover\x00start\x00")
	put(t, a, "/proc/4712/cmdline", "/usr/sbin/smbd\x00-D\x00")
	for pid, want := range map[string]bool{"": false, "4711\n": true, "4711": true, "4712\n": false, "4713\n": false, "0": false, "-1": false, "x": false} {
		if pid != "" {
			put(t, a, "/var/run/mover.pid", pid)
		}
		if got := a.Status().Mover; got != want {
			t.Errorf("pid %q: %v", pid, got)
		}
	}
}

func TestServer(t *testing.T) {
	a := server(t)
	if got := a.Server(); got != (Server{"Tower", "7.4.1", "Europe/London"}) {
		t.Errorf("%+v", got)
	}
	put(t, a, "/etc/unraid-version", "version=\"7.4.2\"\n")
	put(t, a, "/var/local/emhttp/var.ini", with("timeZone", "custom"))
	if got := a.Server(); got != (Server{"Tower", "7.4.2", ""}) {
		t.Errorf("%+v", got)
	}
	if got := New(t.TempDir()).Server(); got != (Server{}) {
		t.Errorf("without files: %+v", got)
	}
	if got := New(t.TempDir()).Status(); got != (Status{State: Stopped}) {
		t.Errorf("without files: %+v", got)
	}
}

// A reader that comes while emhttp writes its state never sees the array
// stopped. The bubble's clock stands still during the write, which a busy disk
// can hold up for longer than the reader waits.
func TestHalfWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := server(t)
		name := a.path("/var/local/emhttp/var.ini")
		for _, cut := range []int{0, 5, strings.Index(varINI, "fsState") + 12, len(varINI) - 4} {
			if err := os.WriteFile(name, []byte(varINI[:cut]), 0o644); err != nil {
				t.Fatal(err)
			}
			done := make(chan error)
			go func() {
				time.Sleep(50 * time.Millisecond)
				done <- os.WriteFile(name, []byte(varINI), 0o644)
			}()
			if got := a.Status(); got.State != Started {
				t.Errorf("cut at %d: %+v", cut, got)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		put(t, a, "/var/local/emhttp/var.ini", varINI[:40])
		if got := a.Status(); got.State != Stopped {
			t.Errorf("never whole: %+v", got)
		}
	})
}

func TestINI(t *testing.T) {
	got := parseINI("# made by hand\r\nSERVICE=\"enable\"\r\nN=10\nC=\"a \\\"b\\\" = c\"\n[\"my share\"]\nuseCache=\"yes\"\n[plain]\nx=''\n")
	want := INI{"": {"SERVICE": "enable", "N": "10", "C": `a "b" = c`}, "my share": {"useCache": "yes"}, "plain": {"x": ""}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestZone(t *testing.T) {
	a := server(t)
	summer := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	at := func() string { return summer.In(a.Zone()).Format("15:04") }
	if got := at(); got != "13:00" {
		t.Errorf("London %s", got)
	}
	put(t, a, "/var/local/emhttp/var.ini", with("timeZone", "America/New_York"))
	a.zone.at = time.Time{}
	if got := at(); got != "08:00" {
		t.Errorf("changed to New York %s", got)
	}
	a.zone.at = time.Time{}
	if err := os.Remove(a.path("/var/local/emhttp/var.ini")); err != nil {
		t.Fatal(err)
	}
	if got := at(); got != "08:00" {
		t.Errorf("not read again %s", got)
	}
}

func TestUnmountable(t *testing.T) {
	a := server(t)
	const disks = `["parity"]
name="parity"
type="Parity"
fsStatus="-"
["disk1"]
name="disk1"
type="Data"
fsStatus="Mounted"
["disk12"]
name="disk12"
type="Data"
fsStatus="Unmountable: Unsupported or no file system"
["tank"]
name="tank"
type="Cache"
fsStatus="Unmountable: Missing or wrong devices"
["tank2"]
name="tank2"
type="Cache"
fsStatus="Unmountable: Missing or wrong devices"
`
	put(t, a, "/var/local/emhttp/disks.ini", disks)
	if got := a.Unmountable(); got != nil {
		t.Errorf("none counted: %q", got)
	}
	put(t, a, "/var/local/emhttp/var.ini", with("fsNumUnmountable", "2"))
	if got := a.Unmountable(); !slices.Equal(got, []string{"disk12", "tank"}) {
		t.Errorf("%q", got)
	}
}
