package apps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

func TestMain(m *testing.M) {
	startAgain, poll, staysUp = []time.Duration{time.Millisecond, time.Millisecond}, time.Millisecond, time.Millisecond
	askAgain = startAgain
	os.Exit(m.Run())
}

const mounted = `40 1 8:1 / /boot rw - vfat /dev/sda1 rw
50 1 9:1 / /mnt/disk1 rw - xfs /dev/md1p1 rw
52 1 0:41 / /mnt/cache rw - btrfs /dev/nvme0n1p1 rw
55 1 0:44 / /mnt/user rw - fuse.shfs shfs rw
`

// holders are the backups, by the apps they hold.
type holders map[string][]string

func (h holders) AppBackups() map[string][]string { return h }

// world is a server with its Docker, and the apps on it.
type world struct {
	*Apps
	t       *testing.T
	d       *docker.Fake
	store   *repotest.Store
	holders holders
	// stays has nothing started, and settled is what Settled was told.
	stays   bool
	settled []string
	mu      sync.Mutex
	log     strings.Builder
}

func (w *world) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.log.Write(p)
}

func newWorld(t *testing.T) *world {
	dir := t.TempDir()
	w := &world{t: t, d: &docker.Fake{}, store: repotest.Open(t, filepath.Join(dir, "state")), holders: holders{}}
	host := &folders.Fake{Root: filepath.Join(dir, "root")}
	host.SetMounts(mounted)
	w.Apps = w.open(host, w.d)
	for _, d := range []string{"/boot", "/mnt/disk1", "/mnt/cache", "/mnt/user/appdata", "/mnt/user/media", "/mnt/user/photos"} {
		w.dir(d)
	}
	w.array("Started")
	w.file(dockerConfig, "DOCKER_ENABLED=\"yes\"\nDOCKER_IMAGE_FILE=\"/mnt/user/system/docker/docker.img\"\nDOCKER_APP_CONFIG_PATH=\"/mnt/user/appdata/\"\n")
	w.file("/etc/unraid-version", "version=\"7.4.1\"\n")
	return w
}

// open is a daemon on the server, as after another that died.
func (w *world) open(host folders.Host, d docker.Engine) *Apps {
	fs, err := folders.New(w.store.Repo, host, array.New(host.Path("/")))
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(fs.Close)
	a := New(Options{Engine: d, Repo: w.store.Repo, Feed: w.store.Feed, Holders: w.holders, Folders: fs, Host: host, Held: host.Path("/var/run/held.json")})
	a.Stays = func() bool { return w.stays }
	a.Settled = func(id string, start error) { w.settled = append(w.settled, fmt.Sprint(id, " ", start == nil)) }
	return a
}

// again is a new daemon in place of one that died.
func (w *world) again() { w.Apps = w.open(w.Host, w.d) }

func (w *world) array(state string) {
	w.file("/var/local/emhttp/var.ini", "fsState=\""+state+"\"\n")
}

func (w *world) dir(p string) {
	w.t.Helper()
	if err := os.MkdirAll(w.Host.Path(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) file(p, text string) {
	w.t.Helper()
	w.dir(path.Dir(p))
	if err := os.WriteFile(w.Host.Path(p), []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read(p string) string {
	b, err := os.ReadFile(w.Host.Path(p))
	if errors.Is(err, os.ErrNotExist) {
		return "(gone)"
	}
	return string(b)
}

// has gives Docker cs, and makes the folders they have in /mnt.
func (w *world) has(cs ...docker.Container) {
	for _, c := range cs {
		for _, m := range c.Mounts {
			if m.Type == "bind" && within(m.Source, "/mnt") {
				if _, err := os.Lstat(w.Host.Path(m.Source)); err != nil {
					w.dir(m.Source)
				}
			}
		}
	}
	w.d.Set(cs)
}

func (w *world) running(names ...string) {
	w.t.Helper()
	cs, _ := w.d.Containers(context.Background())
	got := []string{}
	for _, c := range cs {
		if c.Running {
			got = append(got, c.Name)
		}
	}
	if fmt.Sprint(sorted(got)) != fmt.Sprint(sorted(names)) {
		w.t.Errorf("%v run, want %v", got, names)
	}
}

func (w *world) calls(want ...string) {
	w.t.Helper()
	if got := w.d.Calls(); !reflect.DeepEqual(got, want) {
		w.t.Errorf("Docker was asked %q\nwant %q", got, want)
	}
}

func (w *world) free() {
	w.t.Helper()
	if got := strings.TrimSpace(w.read("/var/run/held.json")); got != "{}" && got != "(gone)" {
		w.t.Errorf("held: %s", got)
	}
}

func bind(source, target string) docker.Mount {
	return docker.Mount{Type: "bind", Source: source, Target: target}
}

func ro(m docker.Mount) docker.Mount {
	m.ReadOnly = true
	return m
}

// managed is a running container made from a template.
func managed(name string, ms ...docker.Mount) docker.Container {
	if ms == nil {
		ms = []docker.Mount{bind("/mnt/user/appdata/"+name, "/config")}
	}
	return docker.Container{Name: name, Image: "example/" + name, Running: true, Network: "bridge", Mounts: ms, Labels: map[string]string{labelManaged: kindTemplate}}
}

func service(prj, name, depends string, ms ...docker.Mount) docker.Container {
	return docker.Container{Name: prj + "-" + name + "-1", Image: "example/" + name, Running: true, Network: prj + "_default", Mounts: ms, Labels: map[string]string{
		labelProject: prj, labelService: name, labelDepends: depends, labelFolder: projects + "/" + prj, labelOneOff: "False",
	}}
}

func templateOf(name, more string) string {
	return "<?xml version=\"1.0\"?>\n<Container version=\"2\">\n<Name>" + name + "</Name>\n<Repository>example/" + name + "</Repository>\n<Network>bridge</Network>\n" + more + "\n</Container>\n"
}

func templatePath(name string) string { return templates + "/my-" + name + ".xml" }
