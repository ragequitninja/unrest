package fakehost

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/docker"
)

const (
	appdata   = "/mnt/user/appdata"
	templates = "/boot/config/plugins/dockerMan/templates-user"
	projects  = "/boot/config/plugins/compose.manager/projects"
	icons     = "/usr/local/emhttp/state/plugins/dynamix.docker.manager/images"
	volume    = "/var/lib/docker/volumes/immich_model-cache/_data"
)

// app is one of the server's containers.
type app struct {
	name string
	// from is its image, when that isn't an example's.
	from string
	// dir is its folder in appdata, its name when empty, target where that is in
	// it, and files what it keeps there. One without files has no folder.
	dir, target string
	files       []string
	// needs are the services of its stack it depends on, as compose labels them.
	needs string
	// mounts are what else of the server it has.
	mounts []mounted
	// color is its icon's; one without has none.
	color string
}

// mounted is a folder, and files in it that nothing else puts there.
type mounted struct {
	docker.Mount
	files []string
}

var media = mounted{Mount: docker.Mount{Type: "bind", Source: "/mnt/user/media", Target: "/media", ReadOnly: true}}

func shared(source, target string, files ...string) mounted {
	return mounted{docker.Mount{Type: "bind", Source: source, Target: target}, files}
}

var containers = []app{
	{name: "immich", color: "#7c4dff", files: []string{"immich.json", "machine-learning/config.json", "logs/server.log"}, mounts: []mounted{
		shared("/mnt/user/photos", "/photos"),
		{docker.Mount{Type: "volume", Name: "immich_model-cache", Source: volume, Target: "/cache"}, []string{"clip/model.onnx", "faces/model.onnx"}},
	}},
	{name: "mariadb", color: "#1f6f8b", files: []string{"custom.cnf", "databases/nextcloud/oc_filecache.ibd", "databases/ibdata1"}},
	{name: "nextcloud", color: "#0082c9", files: []string{"www/config.php", "nginx/site-confs/default.conf", "log/nextcloud.log"},
		mounts: []mounted{shared("/mnt/user/nextcloud", "/data", "sam/files/Shopping.md", "kim/files/Reading list.md")}},
	{name: "nginx-proxy-manager", color: "#2f9e57", files: []string{"database.sqlite", "keys.json", "nginx/proxy_host/1.conf"}},
	{name: "paperless-ngx", color: "#17541f", target: "/usr/src/paperless/data", files: []string{"data/index.db", "archive/0000411.pdf", "archive/0000412.pdf"},
		mounts: []mounted{shared("/mnt/user/documents/paperless", "/usr/src/paperless/media", "originals/0000411.pdf", "originals/0000412.pdf")}},
	{name: "plex", color: "#c7850a", files: []string{"Library/Preferences.xml", "Library/Databases/library.db", "Library/Metadata/poster.jpg"},
		mounts: []mounted{media, shared("/mnt/cache/transcode", "/transcode", "session.ts")}},
	{name: "postgresql15", color: "#336791", target: "/var/lib/postgresql/data", files: []string{"PG_VERSION", "base/16384/2619", "global/pg_control"}},
	{name: "qbittorrent", files: []string{"qBittorrent/qBittorrent.conf"}, mounts: []mounted{shared("/mnt/user/downloads", "/downloads", "debian-13.iso")}},
	{name: "radarr", color: "#b08a00", files: []string{"config.xml", "radarr.db"}, mounts: []mounted{media}},
	{name: "redis", color: "#a4262c", target: "/data", files: []string{"dump.rdb"}},
	{name: "sonarr", color: "#2b7fa3", files: []string{"config.xml", "sonarr.db"}, mounts: []mounted{media}},
	{name: "vaultwarden", files: []string{"db.sqlite3", "rsa_key.pem"}, target: "/data"},
}

// stack is one of the server's compose projects.
type stack struct {
	name     string
	services []app
}

var stacks = []stack{{name: "forgejo", services: []app{
	{name: "forgejo", from: "codeberg.org/forgejo/forgejo:13", color: "#d4530f", dir: "forgejo/forgejo", target: "/data", needs: "forgejo-postgres:service_healthy:false,forgejo-valkey:service_started:false",
		files: []string{"gitea/conf/app.ini", "git/repositories/kim/recipes.git/HEAD", "git/repositories/sam/homelab.git/HEAD", "actions/runner.yml"}},
	{name: "forgejo-postgres", from: "postgres:18", dir: "forgejo/postgres/18", target: "/var/lib/postgresql/18", files: []string{"PG_VERSION", "base/16384/2619", "global/pg_control"},
		mounts: []mounted{{Mount: docker.Mount{Type: "volume", Name: strings.Repeat("5e", 32), Source: "/var/lib/docker/volumes/" + strings.Repeat("5e", 32) + "/_data", Target: "/var/lib/postgresql"}}}},
	{name: "forgejo-runner", from: "code.forgejo.org/forgejo/runner:12", needs: "forgejo:service_started:false", mounts: []mounted{shared(appdata+"/forgejo/forgejo/actions", "/data")}},
	{name: "forgejo-valkey", from: "valkey/valkey:8"},
}}}

// held is a container or a stack, as a backup has it.
type held interface {
	id() string
	title() string
	paths() []string
	definition() string
}

// everything is what Docker has, by name.
func everything() []held {
	var out []held
	for _, a := range containers {
		out = append(out, a)
	}
	for _, s := range stacks {
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y held) int { return cmp.Compare(x.title(), y.title()) })
	return out
}

func (s stack) id() string { return s.name }

func (s stack) title() string { return s.name }

func (s stack) project() string { return path.Join(projects, s.name) }

func (s stack) paths() []string {
	out := []string{s.project()}
	for _, a := range s.services {
		if len(a.files) > 0 {
			out = append(out, a.folder())
		}
	}
	return append(out, path.Join(apps.Definitions, s.name))
}

func (s stack) definition() string {
	var ms []docker.Mount
	for _, a := range s.services {
		ms = append(ms, a.all()...)
	}
	return define(ms, map[string]any{"kind": "compose", "name": s.name, "image": s.services[0].image(), "project_dir": s.project()})
}

// composeText is the stack's compose file.
func (s stack) composeText() string {
	var b strings.Builder
	b.WriteString("services:\n")
	for _, a := range s.services {
		fmt.Fprintf(&b, "  %s:\n    image: %s\n    container_name: %[1]s\n", a.name, a.image())
		for i, m := range a.all() {
			if i == 0 {
				b.WriteString("    volumes:\n")
			}
			if own(m) {
				fmt.Fprintf(&b, "      - %s:%s\n", m.Source, m.Target)
			}
		}
	}
	return b.String()
}

// containers are the stack's, as Docker has them.
func (s stack) containers() []docker.Container {
	var out []docker.Container
	for _, a := range s.services {
		c := a.container()
		c.Network = s.name + "_default"
		c.Labels = map[string]string{
			"com.docker.compose.project": s.name, "com.docker.compose.project.working_dir": s.project(),
			"com.docker.compose.service": a.name, "com.docker.compose.depends_on": a.needs, "com.docker.compose.oneoff": "False",
		}
		out = append(out, c)
	}
	return out
}

func (a app) id() string { return "container:" + a.name }

func (a app) title() string { return a.name }

func (a app) folder() string { return path.Join(appdata, cmp.Or(a.dir, a.name)) }

func (a app) template() string { return path.Join(templates, "my-"+a.name+".xml") }

func (a app) image() string { return cmp.Or(a.from, "example/"+a.name+":latest") }

// all is everything mounted in a.
func (a app) all() []docker.Mount {
	var out []docker.Mount
	if len(a.files) > 0 {
		out = append(out, docker.Mount{Type: "bind", Source: a.folder(), Target: cmp.Or(a.target, "/config")})
	}
	for _, m := range a.mounts {
		out = append(out, m.Mount)
	}
	return out
}

// own reports whether an app keeps its state in m, so that it is backed up with
// it. A volume without a name isn't.
func own(m docker.Mount) bool {
	return !m.ReadOnly && len(m.Name) != 64 && (strings.HasPrefix(m.Source, appdata) || !strings.HasPrefix(m.Source, "/mnt/user/"))
}

// paths are what a backup of a reads.
func (a app) paths() []string {
	out := []string{a.template()}
	for _, m := range a.all() {
		if own(m) {
			out = append(out, m.Source)
		}
	}
	return append(out, path.Join(apps.Definitions, a.name))
}

// container is a as Docker has it.
func (a app) container() docker.Container {
	return docker.Container{
		Name: a.name, Image: a.image(), Running: true, Network: "bridge", Mounts: a.all(),
		Labels: map[string]string{"net.unraid.docker.managed": "dockerman"},
	}
}

// definition is a's app.json.
func (a app) definition() string {
	return define(a.all(), map[string]any{"kind": "dockerman", "name": a.name, "image": a.image(), "template": a.template()})
}

// define is an app.json of more, with ms as its parts.
func define(ms []docker.Mount, more map[string]any) string {
	parts := []map[string]any{}
	for _, m := range ms {
		if m.Name != "" && !own(m) {
			continue
		}
		kind := "files"
		if own(m) {
			kind = map[string]string{"bind": "folder", "volume": "volume"}[m.Type]
		}
		parts = append(parts, map[string]any{"kind": kind, "path": m.Source, "target": m.Target, "included": own(m)})
	}
	def := map[string]any{"version": 1, "os": "unraid", "os_version": "7.4.0", "autostart": true, "autostart_wait": 0, "running": true, "parts": parts}
	maps.Copy(def, more)
	b, _ := json.MarshalIndent(def, "", "  ")
	return string(b) + "\n"
}

// templateText is a's template on the boot device.
func (a app) templateText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "<?xml version=\"1.0\"?>\n<Container version=\"2\">\n  <Name>%s</Name>\n  <Repository>%s</Repository>\n  <Network>bridge</Network>\n  <Privileged>false</Privileged>\n", a.name, a.image())
	for _, m := range a.all() {
		mode, source := "rw", m.Source
		if m.ReadOnly {
			mode = "ro"
		}
		if m.Type == "volume" {
			source = m.Name
		}
		fmt.Fprintf(&b, "  <Config Name=\"%[1]s\" Target=\"%[1]s\" Default=\"\" Mode=\"%[2]s\" Type=\"Path\">%[3]s</Config>\n", m.Target, mode, source)
	}
	if a.name == "plex" {
		b.WriteString("  <Config Name=\"Graphics\" Target=\"\" Default=\"\" Mode=\"\" Type=\"Device\">/dev/dri</Config>\n")
	}
	b.WriteString("  <ExtraParams>--restart=unless-stopped</ExtraParams>\n</Container>\n")
	return b.String()
}

func (a app) icon() string {
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 48"><rect width="48" height="48" rx="10" fill="%s"/>`+
		`<text x="24" y="33" font-family="sans-serif" font-size="26" fill="#fff" text-anchor="middle">%s</text></svg>`, a.color, strings.ToUpper(a.name[:1]))
}

// Docker is the server's Docker, taking its time as Docker does.
type Docker struct {
	*docker.Fake
	h *Host
}

func newDocker(h *Host) (*Docker, error) {
	d := &Docker{h: h, Fake: &docker.Fake{Execed: func(_ context.Context, _, _ string, out io.Writer) error {
		_, err := io.WriteString(out, "42 tables written\n")
		return err
	}}}
	d.Makes = func(_ context.Context, name string, _ io.Writer) error {
		d.Remake(name)
		return nil
	}
	if h.empty {
		return d, nil
	}
	var list []docker.Container
	starts := ""
	some := slices.Clone(containers)
	for _, a := range containers {
		list = append(list, a.container())
		starts += a.name + "\n"
	}
	for _, s := range stacks {
		list, some = append(list, s.containers()...), append(some, s.services...)
	}
	for _, a := range some {
		if a.color == "" {
			continue
		}
		if err := h.text(path.Join(icons, a.name+"-icon.png"), a.icon()); err != nil {
			return nil, err
		}
	}
	d.Set(list)
	return d, h.text("/var/lib/docker/unraid-autostart", starts)
}

func (h *Host) text(p, text string) error {
	return h.write(h.Path(p), file{text: text, size: int64(len(text)), mod: time.Now()})
}

// Remake has the Docker manager make a container from its template.
func (d *Docker) Remake(name string) {
	i := slices.IndexFunc(containers, func(a app) bool { return a.name == name })
	d.Fake.Remake(name)
	if i < 0 {
		return
	}
	l, _ := d.Containers(context.Background())
	for k := range l {
		if l[k].Name == name {
			c := containers[i].container()
			c.ID, c.Running = l[k].ID, false
			l[k] = c
		}
	}
	d.Set(l)
}

// Stop implements docker.Engine.
func (d *Docker) Stop(ctx context.Context, name string, limit time.Duration) error {
	if err := d.h.wait(ctx, 2); err != nil {
		return err
	}
	return d.Fake.Stop(ctx, name, limit)
}

// Exec implements docker.Engine.
func (d *Docker) Exec(ctx context.Context, name, command string, out io.Writer) error {
	if err := d.h.wait(ctx, 2); err != nil {
		return err
	}
	return d.Fake.Exec(ctx, name, command, out)
}

// Make implements docker.Engine.
func (d *Docker) Make(ctx context.Context, name string, out io.Writer) error {
	if err := d.h.wait(ctx, 4); err != nil {
		return err
	}
	return d.Fake.Make(ctx, name, out)
}
