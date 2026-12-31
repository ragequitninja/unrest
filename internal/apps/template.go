package apps

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	// templates is where Unraid's Docker manager keeps the owner's.
	templates = "/boot/config/plugins/dockerMan/templates-user"
	// projects is where the Compose Manager plugin keeps its stacks.
	projects = "/boot/config/plugins/compose.manager/projects"
)

// Definition is what a backup says of an app, to make it again by.
type Definition struct {
	// App and Inspect are its app.json and inspect.json, or a virtual machine's
	// vm.json and domain.xml.
	App, Inspect []byte
	// Boot are the files it has on the boot device, by their path there: its
	// template, or its stack's project.
	Boot map[string][]byte
	// Accepted is whether the owner was shown what Asks says of it and wants
	// it.
	Accepted bool
}

// shortName is a name FAT gives a second time to a file with a long one.
var shortName = regexp.MustCompile(`~[0-9]`)

// OnBoot reports whether p, a clean path, is one an app's backup can put back
// on the boot device: a template, or a stack's project and what is in it.
func OnBoot(p string) bool {
	if p != path.Clean(p) || strings.ContainsAny(p, "\x00\n\\") {
		return false
	}
	if name, ok := strings.CutPrefix(p, templates+"/"); ok {
		return !strings.Contains(name, "/") && !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".xml") && !shortName.MatchString(name)
	}
	name, ok := strings.CutPrefix(p, projects+"/")
	return ok && !slices.ContainsFunc(strings.Split(name, "/"), func(n string) bool {
		// FAT leaves out dots and spaces at the end, so that "name." is "name".
		return strings.TrimRight(n, ". ") != n || shortName.MatchString(n)
	})
}

// ErrNotRemade is start's answer when an app's files are back and its
// containers couldn't be made again.
var ErrNotRemade = errors.New("its container couldn't be made again")

// NotRemade is why, and what the owner does next, in whole sentences.
type NotRemade struct{ Why, Next string }

func (e *NotRemade) Error() string { return strings.TrimSpace(e.Why + " " + e.Next) }

// Is has errors.Is find ErrNotRemade.
func (e *NotRemade) Is(target error) bool { return target == ErrNotRemade }

// defined is app.json.
type defined struct {
	Version       int           `json:"version"`
	OS            string        `json:"os"`
	OSVersion     string        `json:"os_version,omitempty"`
	Kind          string        `json:"kind"`
	Name          string        `json:"name"`
	Image         string        `json:"image,omitempty"`
	Icon          string        `json:"icon,omitempty"`
	WebUI         string        `json:"webui,omitempty"`
	Autostart     bool          `json:"autostart"`
	AutostartWait int           `json:"autostart_wait"`
	Running       bool          `json:"running"`
	Template      string        `json:"template,omitempty"`
	ProjectDir    string        `json:"project_dir,omitempty"`
	Parts         []definedPart `json:"parts"`
}

type definedPart struct {
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Target   string `json:"target"`
	Included bool   `json:"included"`
}

// app.json's kinds.
const (
	kindTemplate = "dockerman"
	kindStack    = "compose"
	kindByHand   = "container"
)

// element is one directly below a template's root.
type element struct {
	name, text string
	attrs      map[string]string
}

// template is one of the Docker manager's, version 2.
type template struct {
	version  string
	elements []element
}

var declaration = regexp.MustCompile(`^version=["']1\.\d["'](\s+encoding=["'](?i:utf-8|us-ascii)["'])?(\s+standalone=["'](yes|no)["'])?\s*$`)

// parseTemplate reads a template as PHP's SimpleXML does, and refuses what the
// two could read differently.
func parseTemplate(b []byte) (*template, error) {
	t := &template{}
	d := xml.NewDecoder(bytes.NewReader(b))
	depth := 0
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch tok := tok.(type) {
		case xml.Directive:
			return nil, errors.New("it has a document type")
		case xml.ProcInst:
			// Another encoding could be read as other text.
			if tok.Target != "xml" || !declaration.Match(tok.Inst) {
				return nil, errors.New("it isn't plain UTF-8")
			}
		case xml.StartElement:
			attrs := map[string]string{}
			for _, a := range tok.Attr {
				if _, twice := attrs[a.Name.Local]; twice || a.Name.Space != "" || a.Name.Local == "xmlns" {
					return nil, errors.New("it has a name space")
				}
				attrs[a.Name.Local] = a.Value
			}
			switch depth++; {
			case tok.Name.Space != "":
				return nil, errors.New("it has a name space")
			case depth == 1 && (tok.Name.Local != "Container" || t.version != "" || t.elements != nil):
				return nil, errors.New("it isn't a container's")
			case depth == 1:
				t.version = attrs["version"]
			case depth == 2:
				t.elements = append(t.elements, element{name: tok.Name.Local, attrs: attrs})
			case t.elements[len(t.elements)-1].name != "Networking" && sensitive(t.elements[len(t.elements)-1].name), sensitive(tok.Name.Local):
				return nil, fmt.Errorf("%s is inside another setting", tok.Name.Local)
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 2 {
				t.elements[len(t.elements)-1].text += string(tok)
			}
		}
	}
	if t.elements == nil {
		return nil, errors.New("it is empty")
	}
	for i, e := range t.elements {
		if e.name != "Config" && sensitive(e.name) && slices.ContainsFunc(t.elements[:i], func(o element) bool { return o.name == e.name }) {
			return nil, fmt.Errorf("it has %s twice", e.name)
		}
	}
	return t, nil
}

// line are the settings that end up in the command that makes the container.
var line = []string{"Name", "Repository", "Network", "ExtraNetworks", "MyIP", "MyMAC", "CPUset", "Memory", "Privileged", "ExtraParams", "PostArgs",
	"TailscaleEnabled", "TailscaleIsExitNode", "TailscaleUserspaceNetworking", "TailscaleServe"}

// sensitive are the settings that say what a container can do.
func sensitive(name string) bool { return name == "Config" || slices.Contains(line, name) }

func (t *template) get(name string) string {
	for _, e := range t.elements {
		if e.name == name {
			return e.text
		}
	}
	return ""
}

// flag reports whether a setting is true.
func (t *template) flag(name string) bool {
	return strings.EqualFold(strings.TrimSpace(t.get(name)), "true")
}

// network is the template's network.
func (t *template) network() string { return strings.TrimSpace(t.get("Network")) }

// value is a Config's: its default stands in when it has none. Its attributes
// are escaped once more than its text.
func (e element) value() string {
	if e.text != "" {
		return e.text
	}
	return html.UnescapeString(e.attrs["Default"])
}

var (
	// containerName is what Docker takes for one.
	containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)
	imageName     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@-]*$`)
	// projectName is one that Compose Manager's scripts can be given: they
	// have a shell read it.
	projectName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 _.-]*$`)
)

// sound refuses a template of the app called name that the Docker manager's
// scripts can't be given: they put these two into a command as they are.
func (t *template) sound(name string) error {
	if t.get("Name") != name || !containerName.MatchString(name) {
		return errors.New("it is another container's")
	}
	if !imageName.MatchString(strings.TrimSpace(t.get("Repository"))) {
		return errors.New("its image has no proper name")
	}
	return nil
}
