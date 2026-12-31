package apps

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
)

func (w *world) parts(id string) []string {
	w.t.Helper()
	p, ok := w.app(w.look(), id)
	if !ok {
		w.t.Fatalf("there is no %s", id)
	}
	var out []string
	for _, q := range p.Parts {
		s := q.Kind + " " + q.Label + " " + q.Path
		if q.Share != "" {
			s += " (" + q.Share + ")"
		}
		if q.Reason != "" {
			s += ": " + q.Reason
		}
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

func TestParts(t *testing.T) {
	w := newWorld(t)
	w.dir("/mnt/cache/appdata/moved")
	w.dir("/mnt/user/appdata/links")
	if err := os.Symlink("/mnt/cache/appdata/moved", w.Host.Path("/mnt/user/appdata/links/there")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/tmp/x", w.Host.Path("/mnt/user/appdata/links/nowhere")); err != nil {
		t.Fatal(err)
	}
	w.d.SetVolumes(docker.Volume{Name: "db", Driver: "local"}, docker.Volume{Name: "nas", Driver: "local", Options: map[string]string{"type": "nfs", "device": ":/films", "o": "addr=nas"}},
		docker.Volume{Name: "bound", Driver: "local", Options: map[string]string{"type": "none", "device": "/mnt/user/appdata/bound", "o": "bind"}},
		docker.Volume{Name: "far", Driver: "rclone"}, docker.Volume{Name: "ram", Driver: "local", Options: map[string]string{"type": "tmpfs", "device": "tmpfs"}})
	vol := func(name string) docker.Mount {
		return docker.Mount{Type: "volume", Name: name, Source: "/var/lib/docker/volumes/" + name + "/_data", Target: "/" + name[:2]}
	}
	c := managed("app",
		bind("/mnt/user/appdata/app", "/config"), bind("/mnt/user/appdata/app/sub", "/sub"), ro(bind("/mnt/user/appdata/app", "/again")),
		bind("/mnt/cache/appdata/other", "/other"), bind("/mnt/disks/usb/state", "/usb"), bind("/mnt/user/appdata", "/all"),
		bind("/mnt/user/photos/2026", "/photos"), ro(bind("/mnt/user/media", "/media")), bind("/mnt/cache/photos", "/part"),
		bind("/mnt/remotes/nas/x", "/nas"), bind("/mnt/user", "/mnt/user"), bind("/etc/localtime", "/etc/localtime"), bind("/mnt/cache", "/pool"),
		bind("/mnt/user/appdata/links/there", "/there"), bind("/mnt/user/appdata/links/nowhere", "/nowhere"),
		vol("db"), vol("nas"), vol("bound"), vol("far"), vol("ram"), vol(strings.Repeat("a", 64)))
	w.has(c)
	w.file(templatePath("app"), templateOf("app", ""))
	want := []string{
		"template my-app.xml " + templatePath("app"),
		"folder appdata/app /mnt/user/appdata/app",
		"folder appdata/bound /mnt/user/appdata/bound",
		"folder appdata/moved /mnt/cache/appdata/moved",
		"folder appdata/other /mnt/cache/appdata/other",
		"folder usb › state /mnt/disks/usb/state",
		"volume db /var/lib/docker/volumes/db/_data",
		"files Cache pool /mnt/cache",
		"files appdata /mnt/user/appdata (appdata)",
		"files photos /mnt/cache/photos (photos)",
		"files photos/2026 /mnt/user/photos/2026 (photos)",
		"reads media /mnt/user/media (media)",
		"unsupported /aa : " + nameless,
		"unsupported appdata/links/nowhere /mnt/user/appdata/links/nowhere: " + linked,
		"unsupported far : " + elsewhere,
		"unsupported nas : " + elsewhere,
		"unsupported nas › x /mnt/remotes/nas/x: " + remote,
	}
	if got := w.parts("container:app"); !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestTemplates: a template is found by the name in it, as Unraid does.
func TestTemplates(t *testing.T) {
	w := newWorld(t)
	w.file(templates+"/my-Old Name.xml", templateOf("Plex", ""))
	w.file(templates+"/my-zz10.xml", templateOf("twice", "<Icon>ten</Icon>"))
	w.file(templates+"/my-zz9.xml", templateOf("twice", "<Icon>nine</Icon>"))
	w.file(templates+"/my-broken.xml", "<Container><Name>x")
	w.file(templates+"/my-byhand.xml", templateOf("byhand", ""))
	hand := managed("byhand")
	hand.Labels = nil
	w.has(managed("Plex"), managed("twice"), managed("none"), hand)
	v := w.look()
	for id, want := range map[string]defined{
		"container:Plex": {Kind: kindTemplate, Template: templates + "/my-Old Name.xml"}, "container:twice": {Kind: kindTemplate, Template: templates + "/my-zz9.xml", Icon: "nine"},
		"container:none": {Kind: kindByHand}, "container:byhand": {Kind: kindByHand},
	} {
		if d := v.apps[id].def; d.Kind != want.Kind || d.Template != want.Template || d.Icon != want.Icon {
			t.Errorf("%s: %+v", id, d)
		}
	}
}

func TestStack(t *testing.T) {
	w := newWorld(t)
	w.file(projects+"/media/docker-compose.yml", "services: {}")
	job := service("media", "job", "")
	job.Labels[labelOneOff] = "True"
	w.has(service("media", "web", "db:service_healthy:false,cache:service_started:true", bind("/mnt/user/appdata/media/web", "/web")),
		service("media", "db", "", docker.Mount{Type: "volume", Name: "media_db", Source: "x", Target: "/var/lib/mysql"}), service("media", "cache", "db:service_started:false"), job, managed("media"))
	p := w.look().apps["media"]
	if fmt.Sprint(p.Containers) != "[media-db-1 media-cache-1 media-web-1]" || p.Kind != "stack" || p.def.Kind != kindStack || p.def.ProjectDir != projects+"/media" {
		t.Errorf("%+v %+v", p.App, p.def)
	}
	want := []string{"project " + projects + "/media " + projects + "/media", "folder appdata/media/web /mnt/user/appdata/media/web", "volume db /var/lib/docker/volumes/media_db/_data"}
	if got := w.parts("media"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	if w.look().apps["container:media"] == nil {
		t.Error("the container of the stack's name is lost")
	}
}

// TestMounts: a part says which containers have it, and where. A folder two of
// them have is one part, and one inside it is no part of its own.
func TestMounts(t *testing.T) {
	w := newWorld(t)
	files, model := bind("/mnt/user/appdata/media/files", "/files"), docker.Mount{Type: "volume", Name: "media_model", Source: "x", Target: "/cache"}
	w.d.SetVolumes(docker.Volume{Name: "media_model", Driver: "local"})
	w.file(projects+"/media/docker-compose.yml", "services: {}")
	w.has(service("media", "web", "db:service_started:false", files, ro(bind("/mnt/user/photos", "/photos"))),
		service("media", "db", "", ro(files), bind("/mnt/user/appdata/media/db", "/db")),
		service("media", "thumbs", "web:service_started:false", bind("/mnt/user/appdata/media/files/thumbs", "/thumbs"), bind("/mnt/user/photos", "/in"), model),
		service("media", "redis", ""))
	p := w.look().apps["media"]
	got := []string{}
	for _, q := range p.Parts {
		s := q.Kind + " " + q.Label + ":"
		for _, m := range q.Mounts {
			s += fmt.Sprintf(" %s %s%s", m.Container, m.Path, m.Target)
			if m.ReadOnly {
				s += " ro"
			}
		}
		got = append(got, s)
	}
	want := []string{
		"project " + projects + "/media:",
		"folder appdata/media/db: media-db-1 /db",
		"folder appdata/media/files: media-web-1 /files media-thumbs-1 /mnt/user/appdata/media/files/thumbs/thumbs media-db-1 /files ro",
		"volume model: media-thumbs-1 /cache",
		"files photos: media-thumbs-1 /in media-web-1 /photos ro",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if p.Images["media-redis-1"] != "example/redis" || len(p.Images) != 4 {
		t.Errorf("images %v", p.Images)
	}
}

// TestKeptBefore: what an earlier release kept of an app reads as it was.
func TestKeptBefore(t *testing.T) {
	w := newWorld(t)
	w.holders["media"] = []string{"b1"}
	const old = `{"app":{"id":"media","name":"media","kind":"stack","icon":false,"installed":true,"running":true,"containers":["media-db-1","media-web-1"],` +
		`"parts":[{"kind":"folder","label":"appdata/media/db","path":"/mnt/user/appdata/media/db"}],"backup_ids":null},"def":{"version":1,"os":"unraid","kind":"compose","name":"media"}}`
	if err := w.store.Repo.Q().SetKeptApp(t.Context(), db.SetKeptAppParams{ID: "media", App: old, Seen: repository.Time(time.Now())}); err != nil {
		t.Fatal(err)
	}
	w.d.Down(true)
	l := w.List()
	if len(l.Apps) != 1 || fmt.Sprint(l.Apps[0].Containers) != "[media-db-1 media-web-1]" || len(l.Apps[0].Parts) != 1 || w.First("media") != "media-db-1" {
		t.Errorf("%+v", l.Apps)
	}
}

func TestSource(t *testing.T) {
	w := newWorld(t)
	w.file(templatePath("app"), templateOf("app", "<WebUI>http://[IP]/</WebUI>"))
	w.file(autostart, "other\napp 30\n")
	w.d.SetVolumes(docker.Volume{Name: "db", Driver: "local"})
	w.has(managed("app", bind("/mnt/user/appdata/app", "/config"), bind("/mnt/user/appdata/skipped", "/skipped"), bind("/mnt/user/photos", "/photos"), docker.Mount{Type: "volume", Name: "db", Target: "/db"}))
	w.holders["container:app"] = []string{"b1"}
	s, err := w.Source("container:app", []string{"/mnt/user/appdata/skipped"})
	volume, dir := "/var/lib/docker/volumes/db/_data", Definitions+"/app"
	if want := []string{templatePath("app"), "/mnt/user/appdata/app", volume, dir}; err != nil || !s.Live || !reflect.DeepEqual(s.Paths, want) {
		t.Errorf("%+v %v", s, err)
	}
	var d defined
	if err := json.Unmarshal([]byte(w.read(dir+"/app.json")), &d); err != nil {
		t.Fatal(err)
	}
	if want := (defined{Version: 1, OS: "unraid", OSVersion: "7.4.1", Kind: kindTemplate, Name: "app", Image: "example/app", WebUI: "http://[IP]/", Autostart: true, AutostartWait: 30, Running: true,
		Template: templatePath("app"), Parts: []definedPart{{PartVolume, volume, "/db", true}, {PartFolder, "/mnt/user/appdata/app", "/config", true}, {PartFolder, "/mnt/user/appdata/skipped", "/skipped", false},
			{PartFiles, "/mnt/user/photos", "/photos", false}}}); fmt.Sprint(d) != fmt.Sprint(want) {
		t.Errorf("app.json\n got %+v\nwant %+v", d, want)
	}

	// Docker is down: the folders are read all the same, the volume can't be.
	if err := os.RemoveAll(w.Host.Path(Definitions)); err != nil {
		t.Fatal(err)
	}
	w.d.Down(true)
	w.again()
	s, err = w.Source("container:app", nil)
	if err != nil || s.Live || !s.Partial || len(s.Unreadable) != 1 || len(s.Paths) != 4 {
		t.Errorf("down: %+v %v", s, err)
	}
	if got := w.read(dir + "/inspect.json"); !strings.Contains(got, `"Name":"/app"`) {
		t.Errorf("inspect.json: %s", got)
	}
	if l := w.List(); len(l.Apps) != 1 || !l.Apps[0].Installed || l.Apps[0].Running {
		t.Errorf("down: %+v", l)
	}
	// Removed for good, it is still listed as long as a backup holds it.
	w.d.Down(false)
	w.d.Set(nil)
	if l := w.List(); len(l.Apps) != 1 || l.Apps[0].Installed {
		t.Errorf("removed: %+v", l)
	}
	delete(w.holders, "container:app")
	if _, err := w.Source("container:app", nil); err == nil || len(w.List().Apps) != 0 {
		t.Error("an app no backup holds is still there")
	}
}

func TestDockerState(t *testing.T) {
	w := newWorld(t)
	check := func(what string, want Docker) {
		t.Helper()
		if got := w.Docker(); got != want {
			t.Errorf("%s: %+v", what, got)
		}
	}
	check("up", Docker{State: On})
	w.d.Down(true)
	check("just started", Docker{State: Down, Reason: "stopped", Starting: true})
	w.opened = time.Now().Add(-time.Hour)
	check("stopped", Docker{State: Down, Reason: "stopped"})
	w.file("/proc/812/cmdline", "/bin/bash\x00/etc/rc.d/rc.docker\x00start\x00")
	check("its script runs", Docker{State: Down, Reason: "stopped", Starting: true})
	w.array("Stopped")
	check("no array", Docker{State: Down, Reason: "array"})
	w.array("Started")
	w.file(dockerConfig, "DOCKER_ENABLED=\"no\"\n")
	check("off", Docker{State: Off})
}

func TestIcon(t *testing.T) {
	w := newWorld(t)
	w.has(managed("png"), managed("svg"), managed("page"), managed("none"))
	png := "\x89PNG\r\n\x1a\n..."
	w.file(icons[1]+"/png-icon.png", png)
	w.file(icons[0]+"/svg-icon.png", "<?xml version=\"1.0\"?><!-- x --><svg xmlns=\"http://www.w3.org/2000/svg\"/>")
	w.file(icons[0]+"/page-icon.png", "<!DOCTYPE html><html><svg/></html>")
	w.file("/usr/local/emhttp/state/secret-icon.png", png)
	for id, want := range map[string]string{"container:png": "image/png", "container:svg": "image/svg+xml", "container:page": "", "container:none": "", "container:../../../secret": "", "container:gone": ""} {
		_, typ, err := w.Icon(id)
		if typ != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v", id, typ, err)
		}
		if p := w.look().apps[id]; p != nil && p.Icon != (want != "") {
			t.Errorf("%s: icon is %v", id, p.Icon)
		}
	}
}

func TestNever(t *testing.T) {
	w := newWorld(t)
	if got := w.Never(); !reflect.DeepEqual(got, []string{"/mnt/user/system/docker/docker.img"}) {
		t.Error(got)
	}
}

// TestWatch: it follows Docker, tells of changes, and comes back when Docker
// does.
func TestWatch(t *testing.T) {
	w := newWorld(t)
	w.has(managed("app"))
	done := make(chan struct{})
	go func() { defer close(done); w.Watch(t.Context()) }()
	t.Cleanup(func() { <-done })
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	cached := func() bool { w.Apps.mu.Lock(); defer w.Apps.mu.Unlock(); return w.cur != nil }
	until("it isn't followed", cached)
	w.has(managed("app"), managed("second"))
	until("the second isn't seen", func() bool { return w.Live("container:second") })
	w.d.Down(true)
	until("Docker is still there", func() bool { return !cached() && w.Docker().State == Down })
	w.d.Down(false)
	until("Docker isn't back", func() bool { return cached() && w.Docker().State == On })
	until("no event", func() bool { return len(w.store.Events()) > 0 })
}
