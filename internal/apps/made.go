package apps

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/ragequitninja/unrest/internal/docker"
)

// madeOf is what docker inspect says of a container that has to do with what it
// is given of the server.
type madeOf struct {
	Config     struct{ Image string }
	HostConfig struct {
		Privileged                                                                                                             bool
		NetworkMode, PidMode, IpcMode, UTSMode, UsernsMode, CgroupnsMode, CgroupParent, Runtime, VolumeDriver, ContainerIDFile string
		SecurityOpt, CapAdd, DeviceCgroupRules, VolumesFrom, Links, GroupAdd                                                   []string
		Devices                                                                                                                []struct{ PathOnHost string }
		DeviceRequests                                                                                                         []struct {
			Driver    string
			DeviceIDs []string
		}
		Sysctls, Annotations map[string]string
		OomScoreAdj          int
		MaskedPaths          *[]string
		Mounts               []struct {
			VolumeOptions *struct {
				DriverConfig *struct{ Options map[string]string }
			}
		}
	}
	Mounts          []struct{ Type, Name, Source string }
	NetworkSettings struct{ Networks map[string]struct{} }
}

// grants is all that the container was given.
func (m *madeOf) grants(cgroup2 bool) []grant {
	h := &m.HostConfig
	out := []grant{{"image " + m.Config.Image, "The image " + shown(m.Config.Image)}}
	option := func(name string, on bool) {
		if on {
			out = append(out, grant{"option " + name, "The docker option --" + name})
		}
	}
	if h.Privileged {
		out = append(out, grant{"privileged", "Full access to this server (privileged)"})
	}
	out = append(out, networkGrant(h.NetworkMode))
	for n := range m.NetworkSettings.Networks {
		out = append(out, networkGrant(n))
	}
	for _, c := range h.CapAdd {
		out = append(out, capGrant(c))
	}
	for _, d := range h.Devices {
		out = append(out, deviceGrant(d.PathOnHost))
	}
	for _, d := range h.DeviceRequests {
		option("gpus", d.Driver != "cdi")
		for _, id := range d.DeviceIDs {
			if d.Driver == "cdi" {
				out = append(out, deviceGrant(id))
			}
		}
	}
	for _, v := range m.Mounts {
		switch {
		case v.Type == "bind":
			gs, err := folderGrant(v.Source)
			if err != nil {
				gs = []grant{{"folder " + v.Source, "The folder " + shown(v.Source)}}
			}
			out = append(out, gs...)
		case v.Type == "volume" && len(v.Name) != 64:
			out = append(out, grant{"volume " + v.Name, "The volume " + shown(v.Name)})
		}
	}
	for _, v := range h.Mounts {
		option("mount", v.VolumeOptions != nil && v.VolumeOptions.DriverConfig != nil && len(v.VolumeOptions.DriverConfig.Options) > 0)
	}
	option("pid", h.PidMode != "" && h.PidMode != "private")
	option("ipc", !slices.Contains([]string{"", "none", "private", "shareable"}, h.IpcMode))
	option("uts", h.UTSMode != "")
	option("userns", h.UsernsMode != "")
	// Without cgroup 2 a container has the server's unless it is told not to.
	option("cgroupns", cgroup2 && h.CgroupnsMode == "host")
	option("cgroup-parent", h.CgroupParent != "")
	option("runtime", h.Runtime != "" && h.Runtime != "runc" && h.Runtime != "io.containerd.runc.v2")
	option("security-opt", !h.Privileged && h.MaskedPaths != nil && len(*h.MaskedPaths) == 0)
	for _, o := range h.SecurityOpt {
		// Docker adds this one itself to a container that has such a right.
		option("security-opt", o != "label=disable" || !h.Privileged && h.PidMode != "host" && h.IpcMode != "host")
	}
	option("device-cgroup-rule", len(h.DeviceCgroupRules) > 0)
	option("volume-driver", h.VolumeDriver != "" && h.VolumeDriver != "local")
	option("cidfile", h.ContainerIDFile != "")
	option("volumes-from", len(h.VolumesFrom) > 0)
	option("link", len(h.Links) > 0)
	option("group-add", len(h.GroupAdd) > 0)
	option("sysctl", len(h.Sysctls) > 0)
	option("annotation", len(h.Annotations) > 0)
	option("oom-score-adj", h.OomScoreAdj != 0)
	return out
}

// beyond is what a container has, by what docker inspect says of it, that
// isn't among keys.
func (a *Apps) beyond(inspect []byte, keys []string) ([]string, error) {
	var ms []madeOf
	if err := json.Unmarshal(inspect, &ms); err != nil {
		return nil, err
	}
	keys = append(slices.Clone(keys), "network ", "network default", "network bridge", "network none")
	for _, k := range keys {
		// Docker names a container by its number.
		if n, ok := strings.CutPrefix(k, "network container:"); ok {
			if st, err := a.state(n); err == nil {
				keys = append(keys, "network container:"+st.ID)
			}
		}
	}
	_, err := os.Stat(a.Host.Path("/sys/fs/cgroup/cgroup.controllers"))
	var out []string
	for _, m := range ms {
		for _, g := range m.grants(err == nil) {
			lent := slices.Contains(keys, "option volumes-from") && (strings.HasPrefix(g.key, "folder ") || strings.HasPrefix(g.key, "volume "))
			if lent || slices.Contains(keys, g.key) {
				continue
			}
			if g.text == "" {
				g.text = "The " + shown(g.key)
			}
			if !slices.Contains(out, g.text) {
				out = append(out, g.text)
			}
		}
	}
	return out, nil
}

// excess is a container that came out with more than its owner was told of.
type excess struct{ what []string }

func (e *excess) Error() string {
	return "its container came out with more than was agreed to, so it was removed: " + strings.Join(e.what, ", ")
}

// fits looks at the container just made as h says, before it is started. One
// that has more than h.Only is removed, and the template it was made from set
// aside.
func (a *Apps) fits(container string, h *hold) error {
	if len(h.Only) == 0 || slices.Contains(h.Only, anything) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	var what []string
	b, err := a.Engine.Inspect(ctx, []string{container})
	if err == nil {
		what, err = a.beyond(b, h.Only)
	}
	if errors.Is(err, docker.ErrDown) || err == nil && len(what) == 0 {
		return err
	}
	if err != nil {
		what = []string{"what it has can't be told (" + err.Error() + ")"}
	}
	if err := a.Engine.Remove(ctx, container); err != nil && !errors.Is(err, docker.ErrMissing) {
		// It is looked at again before anything is started.
		return errors.Join(docker.ErrDown, err)
	}
	if t := a.templates()[container].path; t != "" {
		if err := os.Rename(a.Host.Path(t), a.Host.Path(t+refused)); err != nil {
			slog.Error("setting aside a template that isn't what it says", "file", t, "err", err)
		}
	}
	return &excess{what}
}

// refused is put after the name of a file or a link that isn't to be used.
const refused = ".refused"

// leads is where each folder and volume that a container has, or is to have,
// leads now.
func (r *remaking) leads() map[string]string {
	out := map[string]string{}
	add := func(p string) { out[p], _ = r.a.Folders.Resolve(p) }
	for _, c := range r.v.containers {
		for _, m := range c.Mounts {
			if m.Source != "" {
				add(path.Clean(m.Source))
			}
		}
	}
	t, err := parseTemplate(r.def.Boot[r.path])
	if err != nil {
		return out
	}
	// Its owner's own can have what grants refuses, so this only looks for
	// what may be a folder.
	may := strings.FieldsFunc(t.get("ExtraParams"), func(c rune) bool { return strings.ContainsRune(" \t\n'\",=", c) })
	for _, e := range t.elements {
		if e.name == "Config" && strings.EqualFold(e.attrs["Type"], "Path") {
			may = append(may, strings.TrimSpace(e.value()))
		}
	}
	for _, p := range may {
		if p, _, _ = strings.Cut(p, ":"); strings.HasPrefix(p, "/") {
			add(path.Clean(p))
		} else if volumeName.MatchString(p) {
			add("/var/lib/docker/volumes/" + p + "/_data")
		}
	}
	return out
}

// links puts out of the way what came back as a link that would give a
// container another of the server's folders than its own: docker follows it.
// before is where they led.
func (r *remaking) links(before map[string]string) error {
	var err error
	for p := range before {
		for range 10 {
			to, _ := r.a.Folders.Resolve(p)
			if to == p || to == before[p] || folderAsked(to) == "" {
				break
			}
			at := r.link(p)
			if at == "" {
				break
			}
			lead, _ := r.a.Folders.Resolve(at)
			next := "It was renamed to " + path.Base(at) + refused + ". Look at what else is in that backup before you use it."
			if e := os.Rename(r.a.Host.Path(at), r.a.Host.Path(at+refused)); e != nil {
				next = "It couldn't be renamed (" + e.Error() + "). Remove it before you start " + r.name + "."
			}
			err = &NotRemade{Why: r.name + "'s files are back, but " + shown(at) + " among them is a link to " + shown(lead) + " on this server, which a container would have been given.", Next: next}
		}
	}
	return err
}

// link is the first link on the way to p that leads out of the shares.
func (r *remaking) link(p string) string {
	at := ""
	for n := range strings.SplitSeq(strings.Trim(p, "/"), "/") {
		at += "/" + n
		fi, err := os.Lstat(r.a.Host.Path(at))
		if err != nil {
			return ""
		}
		if to, _ := r.a.Folders.Resolve(at); fi.Mode().Type() == os.ModeSymlink && folderAsked(to) != "" {
			return at
		}
	}
	return ""
}
