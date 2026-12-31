package apps

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/repository"
	"github.com/ragequitninja/unrest/internal/repository/db"
)

const (
	// askLimit bounds what is asked of Docker.
	askLimit = 30 * time.Second

	dockerConfig = "/boot/config/docker.cfg"
	autostart    = "/var/lib/docker/unraid-autostart"
	appdata      = "appdata"
)

// Labels a container carries.
const (
	labelManaged = "net.unraid.docker.managed"
	labelIcon    = "net.unraid.docker.icon"
	labelWebUI   = "net.unraid.docker.webui"

	labelProject = "com.docker.compose.project"
	labelFolder  = "com.docker.compose.project.working_dir"
	labelService = "com.docker.compose.service"
	labelDepends = "com.docker.compose.depends_on"
	labelOneOff  = "com.docker.compose.oneoff"
)

// Why a part isn't backed up, in the owner's words.
const (
	elsewhere = "Its files aren't kept on this server."
	remote    = "It is on another server."
	inDocker  = "It is inside Docker's own data, which can't be read while Docker isn't running."
	nameless  = "It is a volume without a name, which is thrown away each time the container is updated."
	inMemory  = "It isn't in a share, on a pool or on a disk."
	linked    = "It is a link to a folder that isn't in a share, on a pool or on a disk."
)

// view is what Docker had when it was asked.
type view struct {
	up bool
	// err is why it isn't known, when Docker isn't just off.
	err        error
	apps       map[string]*found
	containers []docker.Container
}

// found is an app with what the owner isn't shown.
type found struct {
	App
	def defined
	// containers are in the order they start.
	containers []docker.Container
	// inspect is what docker inspect last said, for one that is only kept.
	inspect []byte
}

// kept is an app a backup holds, as the history keeps it.
type kept struct {
	App     App             `json:"app"`
	Def     defined         `json:"def"`
	Inspect json.RawMessage `json:"inspect,omitempty"`
}

// look is what Docker has. It is asked only when it isn't followed.
func (a *Apps) look() *view {
	a.mu.Lock()
	v := a.cur
	a.mu.Unlock()
	if v != nil {
		return v
	}
	return a.fresh()
}

// fresh is look, but always asked now.
func (a *Apps) fresh() *view {
	a.asking.Lock()
	defer a.asking.Unlock()
	v := a.gather()
	if v.up {
		a.keep(v)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cur = nil; a.followed && v.up {
		a.cur = v
	}
	return v
}

func (a *Apps) gather() *view {
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	v := &view{apps: map[string]*found{}}
	cs, err := a.Engine.Containers(ctx)
	var vols []docker.Volume
	if err == nil {
		vols, err = a.Engine.Volumes(ctx)
	}
	if err != nil {
		// Its containers outlive a Docker that crashed.
		shim := func(args []string) bool { return strings.HasPrefix(path.Base(args[0]), "containerd-shim") }
		if !errors.Is(err, docker.ErrOff) || a.process(shim) {
			slog.Warn("asking Docker what it has", "err", err)
			v.err = err
		}
		return v
	}
	v.up, v.containers = true, cs
	m := &mounts{a: a, volumes: map[string]docker.Volume{}, appdata: []string{appdata}}
	for _, vol := range vols {
		m.volumes[vol.Name] = vol
	}
	if rel, ok := strings.CutPrefix(path.Clean(a.settings()["DOCKER_APP_CONFIG_PATH"]), folders.User+"/"); ok {
		share, _, _ := strings.Cut(rel, "/")
		m.appdata = append(m.appdata, share)
	}
	tmpls, starts, version := a.templates(), a.autostarts(), a.server.Server().OSVersion
	for _, c := range cs {
		prj := c.Labels[labelProject]
		if prj != "" {
			if c.Labels[labelOneOff] == "True" {
				continue
			}
			f := v.apps[prj]
			if f == nil {
				f = &found{App: App{ID: prj, Name: prj, Kind: "stack"}, def: defined{Kind: kindStack}}
				v.apps[prj] = f
			}
			f.containers = append(f.containers, c)
			continue
		}
		f := &found{App: App{ID: "container:" + c.Name, Name: c.Name, Kind: "container"}, def: defined{Kind: kindByHand}, containers: []docker.Container{c}}
		if t, ok := tmpls[c.Name]; ok && c.Labels[labelManaged] == kindTemplate {
			f.def.Kind, f.def.Template, f.def.Icon, f.def.WebUI = kindTemplate, t.path, t.Icon, t.WebUI
			f.Parts = append(f.Parts, Part{Kind: PartTemplate, Label: path.Base(t.path), Path: t.path})
		}
		f.def.AutostartWait, f.def.Autostart = starts[c.Name]
		v.apps[f.ID] = f
	}
	for _, f := range v.apps {
		f.containers = order(f.containers)
		f.Installed, f.Images = true, map[string]string{}
		for _, c := range f.containers {
			f.Containers = append(f.Containers, c.Name)
			f.Images[c.Name] = c.Image
			f.Running = f.Running || c.Running
			f.Icon = f.Icon || a.icon(c.Name) != ""
			f.def.Icon = cmp.Or(f.def.Icon, c.Labels[labelIcon])
			f.def.WebUI = cmp.Or(f.def.WebUI, c.Labels[labelWebUI])
		}
		d := &f.def
		d.Version, d.OS, d.OSVersion, d.Name, d.Image, d.Running = 1, "unraid", version, f.Name, f.containers[0].Image, f.Running
		prj := ""
		if f.Kind == "stack" {
			prj = f.Name
			f.Parts = append(f.Parts, m.project(f)...)
		}
		parts, defs := m.parts(prj, f.containers, f.Parts)
		f.Parts, d.Parts = parts, defs
	}
	return v
}

// order puts a stack's containers in the order compose starts them: each
// after those it depends on.
func order(cs []docker.Container) []docker.Container {
	cs = slices.Clone(cs)
	slices.SortFunc(cs, func(x, y docker.Container) int { return cmp.Compare(x.Name, y.Name) })
	return after(cs, func(c, o docker.Container) bool {
		_, on := depends(c)[o.Labels[labelService]]
		return on || uses(c, o)
	})
}

// after is cs with each after those it needs, and otherwise as they were.
func after(cs []docker.Container, needs func(c, o docker.Container) bool) []docker.Container {
	var out []docker.Container
	seen := map[string]bool{}
	var add func(c docker.Container)
	add = func(c docker.Container) {
		if seen[c.Name] {
			return
		}
		seen[c.Name] = true
		for _, o := range cs {
			if needs(c, o) {
				add(o)
			}
		}
		out = append(out, c)
	}
	for _, c := range cs {
		add(c)
	}
	return out
}

// depends are the services c depends on, each with what it waits for.
func depends(c docker.Container) map[string]string {
	out := map[string]string{}
	for _, d := range strings.Split(c.Labels[labelDepends], ",") {
		if p := strings.Split(d, ":"); p[0] != "" {
			out[p[0]] = strings.Join(p[1:min(len(p), 2)], "")
		}
	}
	return out
}

// uses reports whether c has no network of its own but o's.
func uses(c, o docker.Container) bool {
	n, ok := strings.CutPrefix(c.Network, "container:")
	return ok && (n == o.ID || n == o.Name)
}

// mounts works out what containers keep from what is mounted in them.
type mounts struct {
	a       *Apps
	volumes map[string]docker.Volume
	// appdata are the shares apps keep their state in.
	appdata []string
}

// project is the folder of a stack's compose files.
func (m *mounts) project(f *found) []Part {
	dir := f.containers[0].Labels[labelFolder]
	if dir == "" || !path.IsAbs(dir) {
		return nil
	}
	dir = path.Clean(dir)
	p := Part{Kind: PartProject, Label: m.a.Folders.Label(dir), Path: dir}
	if name, _ := m.a.Folders.Resolve(dir); !OnBoot(dir) && (!within(name, folders.Mnt) || len(strings.Split(name, "/")) < 5) {
		// A share or a pool as a whole can't be set aside for a restore.
		p.Kind, p.Reason = PartUnsupported, inMemory
		if within(dir, folders.Mnt) {
			p.Reason = "Its compose files are in all of a share. Give them a folder of their own."
		}
		return []Part{p}
	}
	f.def.ProjectDir = dir
	return []Part{p}
}

// parts are have and what is mounted in cs, as the owner is shown them, and the
// latter as app.json has it.
func (m *mounts) parts(prj string, cs []docker.Container, have []Part) ([]Part, []definedPart) {
	out, defs := slices.Clone(have), []definedPart{}
	type mount struct {
		docker.Mount
		in string
	}
	var ms []mount
	for _, c := range cs {
		// Docker lists them in any order.
		for _, mt := range slices.SortedFunc(slices.Values(c.Mounts), func(x, y docker.Mount) int { return cmp.Compare(x.Target, y.Target) }) {
			ms = append(ms, mount{mt, c.Name})
		}
	}
	// A folder mounted both ways is the app's, and one inside another comes
	// with it.
	slices.SortStableFunc(ms, func(x, y mount) int {
		switch {
		case x.ReadOnly == y.ReadOnly:
			return cmp.Compare(x.Source, y.Source)
		case y.ReadOnly:
			return -1
		}
		return 1
	})
	seen := map[string]int{}
	for _, mt := range ms {
		p, ok := m.part(prj, mt.Mount)
		key := cmp.Or(p.Path, "volume:"+mt.Name)
		if !ok {
			continue
		}
		at := slices.IndexFunc(out, func(o Part) bool { return brings(o.Kind) && p.Path != "" && within(p.Path, o.Path) })
		if p.Path != "" {
			kind := p.Kind
			if kind == PartReads {
				kind = PartFiles
			}
			if kind != PartUnsupported {
				defs = append(defs, definedPart{Kind: kind, Path: p.Path, Target: mt.Target, Included: brings(p.Kind) || at >= 0})
			}
		}
		if i, ok := seen[key]; ok && at < 0 {
			at = i
		}
		use := Mount{Container: mt.in, Target: mt.Target, ReadOnly: mt.ReadOnly}
		if at >= 0 {
			if p.Path != out[at].Path {
				use.Path = p.Path
			}
			out[at].Mounts = append(out[at].Mounts, use)
			continue
		}
		p.Mounts = []Mount{use}
		seen[key] = len(out)
		out = append(out, p)
	}
	rank := []string{PartTemplate, PartProject, PartFolder, PartVolume, PartFiles, PartReads, PartUnsupported}
	slices.SortStableFunc(out, func(x, y Part) int {
		return cmp.Or(cmp.Compare(slices.Index(rank, x.Kind), slices.Index(rank, y.Kind)), cmp.Compare(x.Label, y.Label))
	})
	return out, defs
}

var anonymous = regexp.MustCompile(`^[0-9a-f]{64}$`)

// part is a mount as something an app keeps; false for what isn't its own to
// keep, such as /etc/localtime, Docker's socket, or every share at once.
func (m *mounts) part(prj string, mt docker.Mount) (Part, bool) {
	switch mt.Type {
	case "volume":
		return m.volume(prj, mt)
	case "bind":
	default:
		return Part{}, false
	}
	dir := path.Clean(mt.Source)
	if !strings.HasPrefix(dir, folders.Mnt+"/") || slices.Contains([]string{folders.User, "/mnt/user0", "/mnt/disks", "/mnt/remotes", "/mnt/rootshare", "/mnt/addons"}, dir) {
		return Part{}, false
	}
	name, _ := m.a.Folders.Resolve(dir)
	p := Part{Kind: PartFolder, Label: m.a.Folders.Label(name), Path: dir}
	rel, ok := strings.CutPrefix(name, folders.User+"/")
	if ok {
		p.Share, _, _ = strings.Cut(rel, "/")
	}
	if !within(name, folders.Mnt) {
		return Part{Kind: PartUnsupported, Label: m.a.Folders.Label(dir), Path: dir, Reason: linked}, !mt.ReadOnly
	}
	whole := p.Share == rel && ok || !ok && (path.Dir(dir) == folders.Mnt || path.Dir(dir) == "/mnt/disks")
	switch {
	case mt.ReadOnly:
		p.Kind = PartReads
		return p, true
	case within(dir, "/mnt/remotes") || within(dir, "/mnt/rootshare"):
		return Part{Kind: PartUnsupported, Label: p.Label, Path: dir, Reason: remote}, true
	case within(dir, "/mnt/user0"):
		return Part{Kind: PartUnsupported, Label: p.Label, Path: dir, Reason: "It is reached through /mnt/user0, which isn't read. Give the container the folder in /mnt/user."}, true
	case whole || ok && !slices.Contains(m.appdata, p.Share):
		p.Kind = PartFiles
		return p, true
	}
	p.Share = ""
	if to, err := os.Readlink(m.a.Host.Path(dir)); err == nil {
		// Only the link would be stored.
		if !path.IsAbs(to) {
			to = path.Join(path.Dir(dir), to)
		}
		if to = path.Clean(to); len(strings.Split(to, "/")) < 4 || !within(to, folders.Mnt) {
			return Part{Kind: PartUnsupported, Label: p.Label, Path: dir, Reason: linked}, true
		}
		p.Path = to
	}
	return p, true
}

func (m *mounts) volume(prj string, mt docker.Mount) (Part, bool) {
	v := m.volumes[mt.Name]
	label := mt.Name
	if l, ok := strings.CutPrefix(label, prj+"_"); ok && prj != "" && l != "" {
		label = l
	}
	switch kind := v.Options["type"]; {
	case kind == "tmpfs":
		return Part{}, false
	case v.Driver != "" && v.Driver != "local", v.Options["device"] != "" && !strings.Contains(v.Options["o"], "bind"):
		return Part{Kind: PartUnsupported, Label: label, Reason: elsewhere}, !mt.ReadOnly
	case v.Options["device"] != "":
		return m.part(prj, docker.Mount{Type: "bind", Source: v.Options["device"], ReadOnly: mt.ReadOnly})
	case anonymous.MatchString(mt.Name):
		return Part{Kind: PartUnsupported, Label: cmp.Or(mt.Target, label[:12]), Reason: nameless}, !mt.ReadOnly
	case mt.ReadOnly:
		return Part{Kind: PartReads, Label: label}, true
	}
	return Part{Kind: PartVolume, Label: label, Path: path.Join(Volumes, mt.Name, "_data")}, true
}

// templateFile is one of the Docker manager's templates, as far as listing
// needs it.
type templateFile struct {
	path                          string
	Name, Repository, Icon, WebUI string
}

// templates are the owner's, by the name in each. Of two for one container it
// is the one that Unraid takes: the first by its file's name.
func (a *Apps) templates() map[string]templateFile {
	out := map[string]templateFile{}
	for _, t := range a.templateFiles() {
		if _, ok := out[t.Name]; !ok && t.Name != "" {
			out[t.Name] = t
		}
	}
	return out
}

func (a *Apps) templateFiles() []templateFile {
	var files []templateFile
	root := a.Host.Path(templates)
	_ = filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(name, ".xml") || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		b, err := os.ReadFile(name)
		if err != nil {
			return nil
		}
		t := templateFile{path: path.Join(templates, filepath.ToSlash(strings.TrimPrefix(name, root)))}
		dec := xml.NewDecoder(bytes.NewReader(b))
		dec.Strict = false
		if err := dec.Decode(&t); err != nil {
			slog.Debug("reading a template", "file", t.path, "err", err)
			return nil
		}
		files = append(files, t)
		return nil
	})
	slices.SortStableFunc(files, func(x, y templateFile) int { return natural(path.Base(x.path), path.Base(y.path)) })
	return files
}

// natural compares as people do, and PHP's SORT_NATURAL: app2 before app10.
func natural(x, y string) int {
	x, y = strings.ToLower(x), strings.ToLower(y)
	number := func(s string) int { return len(s) - len(strings.TrimLeft(s, "0123456789")) }
	for x != "" && y != "" {
		i, j := number(x), number(y)
		if i > 0 && j > 0 {
			n, _ := strconv.Atoi(x[:i])
			m, _ := strconv.Atoi(y[:j])
			if n != m {
				return cmp.Compare(n, m)
			}
			x, y = x[i:], y[j:]
			continue
		}
		if x[0] != y[0] {
			return cmp.Compare(x[0], y[0])
		}
		x, y = x[1:], y[1:]
	}
	return cmp.Compare(len(x), len(y))
}

// settings are Docker's, as Unraid's settings page writes them.
func (a *Apps) settings() map[string]string {
	out := map[string]string{}
	b, _ := os.ReadFile(a.Host.Path(dockerConfig))
	for sc := bufio.NewScanner(bytes.NewReader(b)); sc.Scan(); {
		if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok {
			out[k] = strings.Trim(v, `"`)
		}
	}
	return out
}

// autostarts are the containers Unraid starts with Docker, each with the
// seconds it waits after.
func (a *Apps) autostarts() map[string]int {
	out := map[string]int{}
	b, _ := os.ReadFile(a.Host.Path(autostart))
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 0 {
			wait := 0
			if len(f) > 1 {
				wait, _ = strconv.Atoi(f[1])
			}
			out[f[0]] = wait
		}
	}
	return out
}

// dockerStarting reports whether Unraid is starting Docker, or its containers
// one after the other: its script goes on until the last.
func (a *Apps) dockerStarting() bool {
	return a.process(func(args []string) bool {
		i := len(args) - 1
		return i > 0 && path.Base(args[i-1]) == "rc.docker" && (args[i] == "start" || args[i] == "restart")
	})
}

// process reports whether a process runs whose arguments is picks.
func (a *Apps) process(is func(args []string) bool) bool {
	names, _ := filepath.Glob(a.Host.Path("/proc/[0-9]*/cmdline"))
	return slices.ContainsFunc(names, func(n string) bool {
		b, _ := os.ReadFile(n)
		return len(b) > 0 && is(strings.Split(strings.TrimRight(string(b), "\x00"), "\x00"))
	})
}

// keptApps are the apps kept, read once. The map is replaced, never changed.
func (a *Apps) keptApps() map[string]kept {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.kept != nil {
		return a.kept
	}
	a.kept = map[string]kept{}
	rows, err := a.Repo.Q().ListKeptApps(context.Background())
	if err != nil {
		slog.Warn("reading what apps brought", "err", err)
	}
	for _, r := range rows {
		var k kept
		if err := json.Unmarshal([]byte(r.App), &k); err == nil && k.App.ID == r.ID {
			a.kept[r.ID] = k
		}
	}
	return a.kept
}

// keep writes down what each app that a backup holds brings, for when Docker
// doesn't run or no longer has it.
func (a *Apps) keep(v *view) {
	was := a.keptApps()
	for id := range a.Holders.AppBackups() {
		f := v.apps[id]
		if f == nil {
			continue
		}
		old, had := was[id]
		k := kept{App: f.App, Def: f.def, Inspect: old.Inspect}
		if !had || repository.JSON(old) != repository.JSON(k) {
			a.setKept(id, k)
		}
	}
}

func (a *Apps) keepInspect(id string, inspect []byte) {
	if k, ok := a.keptApps()[id]; ok && !bytes.Equal(k.Inspect, inspect) {
		k.Inspect = inspect
		a.setKept(id, k)
	}
}

func (a *Apps) setKept(id string, k kept) {
	err := a.Repo.Q().SetKeptApp(context.Background(), db.SetKeptAppParams{ID: id, App: repository.JSON(k), Seen: repository.Time(time.Now())})
	if err != nil {
		slog.Warn("keeping what an app brings", "app", id, "err", err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	next := map[string]kept{id: k}
	for i, o := range a.kept {
		if i != id {
			next[i] = o
		}
	}
	a.kept = next
}

// offline is a kept app that isn't in v. Volumes are inside Docker's own data,
// which is there only while Docker runs.
func (a *Apps) offline(v *view, k kept) found {
	f := found{App: k.App, def: k.Def, inspect: k.Inspect}
	f.Installed, f.Running = !v.up, false
	f.Icon = slices.ContainsFunc(f.Containers, func(c string) bool { return a.icon(c) != "" })
	f.Parts = slices.Clone(f.Parts)
	for i, p := range f.Parts {
		if p.Kind == PartVolume && !v.up {
			f.Parts[i] = Part{Kind: PartUnsupported, Label: p.Label, Path: p.Path, Reason: inDocker}
		}
	}
	return f
}
