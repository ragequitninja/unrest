package apps

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ragequitninja/unrest/internal/refuse"
)

// grant is one thing a template gives its container.
type grant struct {
	// key names it, the same here as in what Docker says of the container.
	key string
	// text is how the owner is asked for it, "" for what most apps have.
	text string
}

// anything is the key of what can't be compared: a command run on the server.
const anything = "anything"

// Asks is what the app of a backup asks for beyond the usual, a phrase each.
// It is an error when that can't be told.
func Asks(d Definition) ([]string, error) {
	_, gs, err := granted(d)
	return texts(gs), err
}

func texts(gs []grant) []string {
	var out []string
	for _, g := range gs {
		if g.text != "" && !slices.Contains(out, g.text) {
			out = append(out, g.text)
		}
	}
	return out
}

func granted(d Definition) (app defined, out []grant, err error) {
	if err := json.Unmarshal(d.App, &app); err != nil {
		return app, nil, refuse.Conflict("The backup doesn't say what this app is, so it can't be made again. Restore its files into a folder instead.")
	}
	files := make([]string, 0, len(d.Boot))
	for p := range d.Boot {
		files = append(files, p)
	}
	slices.Sort(files)
	seen, stack := false, false
	for _, p := range files {
		switch {
		case !OnBoot(p):
			return app, nil, refuse.Conflict("The backup has " + p + ", which isn't an app's to put back. Restore its files into a folder instead.")
		case strings.HasPrefix(p, projects+"/"):
			stack = true
			// FAT doesn't tell capitals apart.
			switch text := strings.TrimSpace(string(d.Boot[p])); strings.ToLower(path.Base(p)) {
			case "name":
				if !projectName.MatchString(text) {
					return app, nil, refuse.Conflict("The stack's name in the backup isn't one that can be used safely. Restore its files into a folder instead.")
				}
			case "autostart":
				if text == "true" {
					out = append(out, grant{"autostart", "To be started by Compose Manager each time the array starts"})
				}
			}
		default:
			t, err := parseTemplate(d.Boot[p])
			if err == nil {
				err = t.sound(app.Name)
			}
			if err == nil && seen {
				err = errors.New("there are two")
			}
			var gs []grant
			if err == nil {
				gs, err = t.grants()
			}
			if err != nil {
				return app, nil, refuse.Conflict("The template in the backup can't be used: " + err.Error() + ". Restore its files into a folder instead.")
			}
			seen = true
			out = append(out, gs...)
		}
	}
	if stack {
		out = append(out, grant{"compose", "Whatever its compose file says, which isn't looked into here: read it before you start the stack"})
	}
	return app, out, nil
}

// Asks is what the app of a backup asks for that the app here doesn't have
// already, whoever made the backup: who did is only what the backup says.
func (a *Apps) Asks(d Definition) ([]string, error) {
	asks, _, err := a.asks(d)
	return asks, err
}

// asks is Asks, with the keys of all that the backup's template gives; none
// when it is the one that is here, which its owner made.
func (a *Apps) asks(d Definition) (asks, keys []string, err error) {
	var app defined
	_ = json.Unmarshal(d.App, &app)
	here := a.templates()[app.Name]
	same := true
	for p, b := range d.Boot {
		now, err := os.ReadFile(a.Host.Path(p))
		same = same && err == nil && string(now) == string(b) && (path.Dir(p) != templates || p == here.path)
	}
	if same {
		return nil, nil, nil
	}
	_, gs, err := granted(d)
	if err != nil {
		return nil, nil, err
	}
	for p := range d.Boot {
		for _, t := range a.templateFiles() {
			if strings.EqualFold(t.path, p) && t.Name != app.Name {
				return nil, nil, refuse.Conflict("Its template would replace that of " + shown(t.Name) + ", which is in a file of the same name. Restore its files into a folder instead.")
			}
		}
	}
	asks = texts(gs)
	if b, err := os.ReadFile(a.Host.Path(here.path)); err == nil && here.path != "" {
		if t, err := parseTemplate(b); err == nil {
			has, _ := t.grants()
			asks = slices.DeleteFunc(asks, func(s string) bool { return slices.Contains(texts(has), s) })
		}
	}
	for _, g := range gs {
		keys = append(keys, g.key)
	}
	return asks, keys, nil
}

var (
	networkName = regexp.MustCompile(`^(container:)?[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	volumeName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)
	addresses   = regexp.MustCompile(`^[0-9a-fA-F.:, ]*$`)
	macAddress  = regexp.MustCompile(`^[0-9a-fA-F:.-]+$`)
	script      = regexp.MustCompile(`(?i)^(javascript|data|vbscript):`)
)

// grants is all that a container made from the template is given, or an error
// when Unraid could make another container of it than it says.
func (t *template) grants() ([]grant, error) {
	var out []grant
	add := func(gs ...grant) { out = append(out, gs...) }
	if t.version != "2" {
		return nil, errors.New("it is an old kind of template")
	}
	for _, name := range line {
		if odd(t.get(name)) {
			return nil, fmt.Errorf("its %s has something Unraid would read as something else", name)
		}
	}
	add(grant{"image " + strings.TrimSpace(t.get("Repository")), ""})
	n := t.network()
	if (n == "" || n == "0") && slices.ContainsFunc(t.elements, func(e element) bool { return e.name == "Networking" }) {
		return nil, errors.New("it is an old kind of template")
	}
	// With an = in it docker takes more than a name.
	if t.get("Network") != "" && !networkName.MatchString(n) || !addresses.MatchString(t.get("MyIP")) || !addresses.MatchString(strings.ReplaceAll(t.get("MyMAC"), "-", ":")) {
		return nil, errors.New("its network can't be made out")
	}
	if !strings.HasPrefix(n, "container:") {
		n = strings.ToLower(n)
	}
	add(networkGrant(n))
	for _, n := range strings.FieldsFunc(t.get("ExtraNetworks"), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		if !networkName.MatchString(n) || strings.Contains(n, ":") {
			return nil, errors.New("its networks can't be made out")
		}
		add(networkGrant(n))
	}
	if t.flag("Privileged") {
		add(grant{"privileged", "Full access to this server (privileged)"})
	}
	if t.flag("TailscaleEnabled") {
		add(grant{"tailscale", "Tailscale, for which Unraid runs a command with text from the container's image"},
			grant{"folder /usr/local/share/docker/tailscale_container_hook", ""})
		if t.flag("TailscaleIsExitNode") || strings.EqualFold(strings.TrimSpace(t.get("TailscaleUserspaceNetworking")), "false") {
			add(capGrant("NET_ADMIN"), deviceGrant("/dev/net/tun"))
		}
		if strings.TrimSpace(t.get("TailscaleServe")) == "funnel" {
			add(grant{"funnel", "To be reached from the internet (Tailscale Funnel)"})
		}
	}
	for _, e := range t.elements {
		if e.name != "Config" {
			if v := strings.Map(printed, e.text); script.MatchString(v) {
				add(grant{"script", "A link that runs a script: " + shown(e.text)})
			}
			continue
		}
		gs, err := e.grants()
		if err != nil {
			return nil, err
		}
		add(gs...)
	}
	params := t.get("ExtraParams")
	gs, err := paramsGrants(params)
	if err != nil {
		return nil, err
	}
	add(gs...)
	if strings.TrimSpace(params) != "" {
		add(grant{"params", "Its extra parameters, word for word: " + shown(params)})
	}
	post := t.get("PostArgs")
	switch _, plain := words(post, "*?[]{}~!^#"); {
	case strings.TrimSpace(post) == "":
	case !plain, t.flag("TailscaleEnabled") && strings.Contains(post, ";"):
		// With Tailscale, Unraid cuts it in two at a semicolon, quoted or not.
		add(grant{anything, "To run commands on this server itself, outside the container: " + shown(post)})
	default:
		add(grant{"post", "Its post arguments, word for word: " + shown(post)})
	}
	return out, nil
}

func (e element) grants() ([]grant, error) {
	// Unraid takes this one for the value too, over what is in the element.
	if _, ok := e.attrs["Value"]; ok || odd(e.attrs["Type"]) || odd(e.attrs["Target"]) {
		return nil, errors.New("one of its settings has something Unraid would read as something else")
	}
	v := strings.TrimSpace(e.value())
	kind := strings.ToLower(e.attrs["Type"])
	if (kind == "path" || kind == "device" || kind == "port") && odd(v) {
		return nil, fmt.Errorf("its %s %s has something Unraid would read as something else", kind, shown(v))
	}
	switch {
	case v == "" || kind == "port" || kind == "variable":
		return nil, nil
	case kind == "label":
		if script.MatchString(strings.Map(printed, v)) {
			return []grant{{"script", "A link that runs a script: " + shown(v)}}, nil
		}
		return nil, nil
	case kind == "device":
		dev, _, _ := strings.Cut(v, ":")
		return []grant{deviceGrant(dev)}, nil
	case kind != "path":
		return []grant{{"setting", "Something that can't be made out: " + shown(e.attrs["Type"]) + " " + shown(v)}}, nil
	case strings.Contains(v, ":"):
		return nil, fmt.Errorf("its folder %s can't be made out", shown(v))
	}
	gs, err := folderGrant(v)
	// PHP leaves out what isn't ASCII when it quotes a word in the C locale.
	if plain := strings.Map(ascii, v); err == nil && plain != v {
		var more []grant
		more, err = folderGrant(plain)
		gs = append(gs, more...)
	}
	return gs, err
}

func ascii(r rune) rune {
	if r > '~' {
		return -1
	}
	return r
}

// printed leaves out what a browser does before it looks at a link.
func printed(r rune) rune {
	if r <= ' ' {
		return -1
	}
	return r
}

func networkGrant(n string) grant {
	key := "network " + strings.ToLower(n)
	switch {
	case strings.EqualFold(n, "host"):
		return grant{key, "This server's own network (host)"}
	case strings.HasPrefix(n, "container:"):
		return grant{"network " + n, "The network of the container " + strings.TrimPrefix(n, "container:")}
	}
	return grant{key, ""}
}

func deviceGrant(dev string) grant {
	if strings.HasPrefix(dev, "/") {
		dev = path.Clean(dev)
	}
	return grant{"device " + dev, "The device " + shown(dev)}
}

func capGrant(v string) grant {
	v = strings.TrimPrefix(strings.ToUpper(v), "CAP_")
	return grant{"cap " + v, "The extra right " + shown(v)}
}

// folderGrant is for the server's folder, file or volume p.
func folderGrant(p string) ([]grant, error) {
	if !strings.HasPrefix(p, "/") {
		// docker takes . for the folder it is run in, which is the server's /.
		if !volumeName.MatchString(p) {
			return nil, fmt.Errorf("its folder %s can't be made out", shown(p))
		}
		return []grant{{"volume " + p, ""}}, nil
	}
	c := path.Clean(p)
	return []grant{{"folder " + c, folderAsked(c)}}, nil
}

// folderAsked is what being given a server's folder or file comes to, "" when
// it is an ordinary one below /mnt.
func folderAsked(c string) string {
	switch {
	case c == "/etc/localtime" || c == "/etc/timezone":
		return ""
	case strings.HasSuffix(c, "/docker.sock"):
		return "Control of Docker, and through it of this server (" + shown(c) + ")"
	case c == "/mnt" || c == "/mnt/user" || c == "/mnt/user0":
		return "All your shares (" + c + ")"
	case !within(c, "/mnt"):
		return "The folder " + shown(c) + " on this server, outside your shares and pools"
	}
	return ""
}

// How an option of docker create is read.
const (
	// takes is one with a value, and alone one without.
	takes = iota
	alone
	// common is takes for one that gives a container nothing of the server's.
	common
	commonAlone
)

// options are all of docker create's, those of docker 27 and 29.
var options = map[string]int{
	"add-host": common, "annotation": takes, "attach": common, "blkio-weight": common, "blkio-weight-device": common, "cap-add": takes, "cap-drop": common,
	"cgroup-parent": takes, "cgroupns": takes, "cidfile": takes, "cpu-count": common, "cpu-percent": common, "cpu-period": common, "cpu-quota": common,
	"cpu-rt-period": common, "cpu-rt-runtime": common, "cpu-shares": common, "cpus": common, "cpuset-cpus": common, "cpuset-mems": common,
	"device": takes, "device-cgroup-rule": takes, "device-read-bps": common, "device-read-iops": common, "device-write-bps": common,
	"device-write-iops": common, "disable-content-trust": commonAlone, "dns": common, "dns-opt": common, "dns-option": common, "dns-search": common,
	"domainname": common, "entrypoint": common, "env": common, "env-file": takes, "expose": common, "gpus": takes, "group-add": takes,
	"health-cmd": common, "health-interval": common, "health-retries": common, "health-start-interval": common, "health-start-period": common,
	"health-timeout": common, "hostname": common, "init": commonAlone, "interactive": commonAlone, "ip": common, "ip6": common, "ipc": takes,
	"isolation": takes, "kernel-memory": common, "label": common, "label-file": takes, "link": takes, "link-local-ip": common, "log-driver": common,
	"log-opt": common, "mac-address": common, "memory": common, "memory-reservation": common, "memory-swap": common, "memory-swappiness": common,
	"mount": takes, "net": takes, "net-alias": common, "network": takes, "network-alias": common, "no-healthcheck": commonAlone,
	"oom-kill-disable": commonAlone, "oom-score-adj": takes, "pid": takes, "pids-limit": common, "platform": common, "privileged": alone,
	"publish": common, "publish-all": commonAlone, "pull": common, "quiet": commonAlone, "read-only": commonAlone, "restart": common, "rm": alone,
	"runtime": takes, "security-opt": takes, "shm-size": common, "stop-signal": common, "stop-timeout": common, "storage-opt": common,
	"sysctl": takes, "tmpfs": common, "tty": commonAlone, "ulimit": common, "umask": common, "use-api-socket": alone, "user": common,
	"userns": takes, "uts": takes, "volume": takes, "volume-driver": takes, "volumes-from": takes, "workdir": common,
}

// short are the options of one letter.
var short = map[byte]string{'a': "attach", 'c': "cpu-shares", 'e': "env", 'h': "hostname", 'i': "interactive", 'l': "label", 'm': "memory",
	'p': "publish", 'P': "publish-all", 'q': "quiet", 't': "tty", 'u': "user", 'v': "volume", 'w': "workdir"}

// paramsGrants reads ExtraParams as docker does. The image comes right after
// them, and PostArgs after that: were the last option to take the image for
// its value, or a word here to be taken for the image, docker would go on
// reading options where nobody looks for them. So they have to be whole by
// themselves.
func paramsGrants(text string) ([]grant, error) {
	ws, plain := words(text, "")
	if !plain {
		return nil, errors.New("its extra parameters have something a shell would run or fill in")
	}
	var out []grant
	macs := 0
	value := func(name string) (string, error) {
		if len(ws) == 0 {
			return "", fmt.Errorf("%s at the end of its extra parameters has no value", name)
		}
		v := ws[0]
		ws = ws[1:]
		return v, nil
	}
	for len(ws) > 0 {
		w := ws[0]
		ws = ws[1:]
		if name, long := strings.CutPrefix(w, "--"); long && name != "" {
			name, v, has := strings.Cut(name, "=")
			kind, known := options[name]
			var err error
			switch {
			case !known && has:
				out = append(out, grant{"option " + name, "The docker option " + shown(w) + ", which isn't known here"})
				continue
			case !known:
				return nil, fmt.Errorf("%s in its extra parameters can't be used, or isn't known here", shown(w))
			case kind == alone || kind == commonAlone:
				on := true
				if has {
					on, err = strconv.ParseBool(v)
				}
				if err != nil {
					return nil, fmt.Errorf("%s in its extra parameters can't be made out", shown(w))
				}
				if !on {
					continue
				}
			case !has:
				v, err = value(w)
			}
			if err != nil {
				return nil, err
			}
			if name == "mac-address" {
				macs++
			}
			gs, err := optionGrants(name, v, kind)
			if err != nil {
				return nil, err
			}
			out = append(out, gs...)
			continue
		}
		letters, isShort := strings.CutPrefix(w, "-")
		if !isShort || letters == "" || letters[0] == '-' {
			return nil, fmt.Errorf("%s in its extra parameters isn't an option", shown(w))
		}
		for letters != "" {
			name := short[letters[0]]
			kind, known := options[name]
			letters = letters[1:]
			if !known || strings.HasPrefix(letters, "=") && (kind == commonAlone || letters == "=") {
				return nil, fmt.Errorf("%s in its extra parameters can't be made out", shown(w))
			}
			if kind == commonAlone {
				continue
			}
			v := strings.TrimPrefix(letters, "=")
			var err error
			if letters = ""; v == "" {
				v, err = value(w)
			}
			var gs []grant
			if err == nil {
				gs, err = optionGrants(name, v, kind)
			}
			if err != nil {
				return nil, err
			}
			out = append(out, gs...)
		}
	}
	return out, macsPlain(text, macs)
}

// macsPlain refuses extra parameters in which --mac-address is anything but
// an option of its own: Unraid takes it out, quoted or not, once it has read
// it, and would leave a gap where it was another option's value.
func macsPlain(text string, options int) error {
	fs := strings.Fields(text)
	seen := 0
	for i, f := range fs {
		if v, ok := strings.CutPrefix(f, "--mac-address"); ok {
			if v == "" && i+1 < len(fs) {
				v = "=" + fs[i+1]
			}
			if v, ok := strings.CutPrefix(v, "="); ok && macAddress.MatchString(v) {
				seen++
			}
		}
	}
	if seen != options || strings.Count(text, "--mac-address") != options {
		return errors.New("--mac-address in its extra parameters can't be made out")
	}
	return nil
}

func optionGrants(name, v string, kind int) ([]grant, error) {
	bad := fmt.Errorf("--%s %s in its extra parameters can't be made out", name, shown(v))
	switch name {
	case "privileged":
		return []grant{{"privileged", "Full access to this server (privileged)"}}, nil
	case "use-api-socket":
		return folderGrant("/var/run/docker.sock")
	case "net", "network":
		if strings.Contains(v, `"`) {
			return nil, bad
		}
		if strings.Contains(v, "=") {
			n := ""
			for f := range strings.SplitSeq(v, ",") {
				if k, o, _ := strings.Cut(f, "="); strings.TrimSpace(strings.ToLower(k)) == "name" && n == "" {
					n = o
				} else if strings.TrimSpace(strings.ToLower(k)) == "name" {
					return nil, bad
				}
			}
			v = n
		}
		if !networkName.MatchString(v) {
			return nil, bad
		}
		return []grant{networkGrant(v)}, nil
	case "cap-add":
		return []grant{capGrant(v)}, nil
	case "device":
		dev, _, _ := strings.Cut(v, ":")
		return []grant{deviceGrant(dev)}, nil
	case "gpus":
		return []grant{{"option gpus", "The graphics card (--gpus " + shown(v) + ")"}}, nil
	case "volume":
		from, _, named := strings.Cut(v, ":")
		if !named {
			return nil, nil
		}
		return folderGrant(from)
	case "mount":
		return mountGrants(v, bad)
	}
	if kind == common || kind == commonAlone {
		return nil, nil
	}
	return []grant{{"option " + name, "The docker option --" + strings.TrimSpace(name+" "+shown(v))}}, nil
}

func mountGrants(v string, bad error) ([]grant, error) {
	fs, err := csv.NewReader(strings.NewReader(v)).Read()
	if err != nil {
		return nil, bad
	}
	kind, from := "volume", ""
	for _, f := range fs {
		k, o, _ := strings.Cut(f, "=")
		switch strings.ToLower(k) {
		case "type":
			kind = strings.ToLower(o)
		case "source", "src":
			from = o
		}
	}
	out := []grant{{"option mount", "The docker option --mount " + shown(v)}}
	if from == "" || kind != "bind" && kind != "volume" {
		return out, nil
	}
	gs, err := folderGrant(from)
	return append(out, gs...), err
}

// words splits text as a shell does; loose are more characters that can be in
// a word. plain is false when a shell would do more than that: run something,
// or put something else in its place.
func words(text, loose string) (out []string, plain bool) {
	var w strings.Builder
	in := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '\'':
			end := strings.IndexByte(text[i+1:], c)
			if end < 0 || strings.ContainsAny(text[i+1:i+1+end], "\n\r\x00") {
				return nil, false
			}
			w.WriteString(text[i+1 : i+1+end])
			in, i = true, i+1+end
		case c == '"':
			for i++; i < len(text) && text[i] != '"'; i++ {
				if strings.IndexByte("$`\n\r\x00", text[i]) >= 0 {
					return nil, false
				}
				if text[i] == '\\' && i+1 < len(text) && strings.IndexByte("$`\"\\", text[i+1]) >= 0 {
					i++
				}
				w.WriteByte(text[i])
			}
			if i >= len(text) {
				return nil, false
			}
			in = true
		case c == ' ' || c == '\t':
			if in {
				out = append(out, w.String())
			}
			w.Reset()
			in = false
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80 || strings.IndexByte("_@%+=:,./-", c) >= 0 || strings.IndexByte(loose, c) >= 0:
			w.WriteByte(c)
			in = true
		default:
			return nil, false
		}
	}
	if in {
		out = append(out, w.String())
	}
	return out, true
}

// odd reports whether Unraid would read v as something other than it says: it
// undoes escapes once more, and drops what looks like a tag.
func odd(v string) bool { return html.UnescapeString(v) != v || strings.ContainsAny(v, "<\x00") }

// shown is text from a backup on one line, all of it to be seen.
func shown(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.Map(func(r rune) rune {
		// Such characters can turn round or hide what stands beside them.
		if r < ' ' || r >= 0x7f && r < 0xa0 || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2060 && r <= 0x2069 || r == 0xfeff {
			return '\uFFFD'
		}
		return r
	}, s)
}
