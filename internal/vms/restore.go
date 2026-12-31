package vms

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/refuse"
)

// asked is what a definition is checked and restored by.
type asked struct {
	defined
	domain
	text []byte
}

// read reads d as machine id's, and refuses one that isn't, or that puts files
// back where no machine keeps any.
func read(id string, d apps.Definition) (asked, error) {
	a := asked{text: d.Inspect}
	unusable := refuse.Conflict("That backup doesn't say how to set " + Name(id) + " up again. Restore its files into a folder instead.")
	if json.Unmarshal(d.App, &a.defined) != nil || xml.Unmarshal(d.Inspect, &a.domain) != nil {
		return a, unusable
	}
	uuid := strings.TrimSpace(a.domain.UUID)
	if a.defined.Name != Name(id) || strings.TrimSpace(a.domain.Name) != Name(id) || uuid == "" || uuid != a.defined.UUID || strings.ContainsAny(uuid, "/.") {
		return a, unusable
	}
	return a, nil
}

// Own reports whether a backup of the machine with uuid can put p back outside
// the owner's files: its own NVRAM and TPM state.
func Own(p, uuid string) bool {
	return p == path.Clean(p) && uuid != "" &&
		(path.Dir(p) == NVRAM && strings.HasPrefix(path.Base(p), uuid) || p == path.Join(TPM, uuid))
}

// UUID is the machine a definition is of, "" when it can't be used.
func UUID(id string, d apps.Definition) string {
	a, err := read(id, d)
	if err != nil {
		return ""
	}
	return a.defined.UUID
}

// Asks is what the machine of a backup is given of this server that the one
// here isn't already, whoever made the backup.
func (v *VMs) Asks(id string, d apps.Definition) ([]string, error) {
	a, err := read(id, d)
	if err != nil {
		return nil, err
	}
	m, err := v.find(id)
	if err != nil {
		return nil, refuse.Unavailable("libvirt didn't answer. Try again in a minute.")
	}
	var has []string
	if m != nil {
		if m.uuid != a.defined.UUID {
			return nil, refuse.Conflict("Another virtual machine called " + m.Name + " is here. Rename that one, or restore the files into a folder instead.")
		}
		if has, err = grants(m.text, nil); err != nil {
			return nil, err
		}
	}
	var own []string
	for _, p := range a.Parts {
		if p.Included {
			own = append(own, p.Path)
		}
	}
	asks, err := grants(d.Inspect, own)
	if err != nil {
		return nil, refuse.Conflict("That backup's definition of " + Name(id) + " can't be read. Restore its files into a folder instead.")
	}
	return slices.DeleteFunc(asks, func(s string) bool { return slices.Contains(has, s) }), nil
}

// usual are what every machine on Unraid has.
var usual = []string{"/usr/local/sbin/qemu", "/usr/share/qemu/", "/dev/urandom", "/dev/random"}

// grants is all that a definition gives a machine of this server, each once,
// but for own, what is usual and its own NVRAM. Every text with a slash in it
// is taken for a path, so that none is missed.
func grants(text []byte, own []string) ([]string, error) {
	var out, in []string
	add := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	var d domain
	if err := xml.Unmarshal(text, &d); err != nil {
		return nil, err
	}
	look := func(s string) {
		s = strings.TrimSpace(s)
		if !strings.Contains(s, "/") || slices.Contains(own, s) || Own(s, strings.TrimSpace(d.UUID)) ||
			slices.ContainsFunc(usual, func(u string) bool {
				return s == u || strings.HasSuffix(u, "/") && strings.HasPrefix(s, u) && s == path.Clean(s)
			}) {
			return
		}
		switch {
		case slices.Contains(in, "emulator"):
			add("The program " + s)
		case slices.Contains(in, "filesystem"):
			add("The folder " + s)
		case strings.HasPrefix(s, "/dev/"):
			add("The device " + s)
		default:
			add("The file " + s)
		}
	}
	dec := xml.NewDecoder(bytes.NewReader(text))
	for {
		t, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "metadata", "title", "description", "name":
				if len(in) == 1 {
					if err := dec.Skip(); err != nil {
						return nil, err
					}
					continue
				}
			case "hostdev", "interface":
				if t.Name.Local == "interface" && !slices.ContainsFunc(t.Attr, func(a xml.Attr) bool { return a.Name.Local == "type" && a.Value == "hostdev" }) {
					break
				}
				s, err := device(dec, t)
				if err != nil {
					return nil, err
				}
				add(s)
				continue
			case "commandline":
				s, err := arguments(dec, t)
				if err != nil {
					return nil, err
				}
				add(s)
				continue
			}
			in = append(in, t.Name.Local)
			for _, a := range t.Attr {
				if a.Name.Space != "xmlns" && a.Name.Local != "xmlns" {
					look(a.Value)
				}
			}
		case xml.EndElement:
			in = in[:len(in)-1]
		case xml.CharData:
			look(string(t))
		case xml.Directive:
			// It could give elements what isn't written in them.
			return nil, errors.New("it has a document type")
		}
	}
}

// device is a device of this server's passed through, by its address.
func device(dec *xml.Decoder, at xml.StartElement) (string, error) {
	var d struct {
		Type   string `xml:"type,attr"`
		Source struct {
			Inner   string `xml:",innerxml"`
			Address struct {
				Domain   string `xml:"domain,attr"`
				Bus      string `xml:"bus,attr"`
				Slot     string `xml:"slot,attr"`
				Function string `xml:"function,attr"`
			} `xml:"address"`
			Vendor struct {
				ID string `xml:"id,attr"`
			} `xml:"vendor"`
			Product struct {
				ID string `xml:"id,attr"`
			} `xml:"product"`
		} `xml:"source"`
	}
	if err := dec.DecodeElement(&d, &at); err != nil {
		return "", err
	}
	hex := func(s string) string { return strings.TrimPrefix(s, "0x") }
	switch s := d.Source; {
	case d.Type == "pci" && s.Address.Bus != "":
		return fmt.Sprintf("The PCI device %s:%s:%s.%s", hex(s.Address.Domain), hex(s.Address.Bus), hex(s.Address.Slot), hex(s.Address.Function)), nil
	case d.Type == "usb" && s.Vendor.ID != "":
		return fmt.Sprintf("The USB device %s:%s", hex(s.Vendor.ID), hex(s.Product.ID)), nil
	default:
		return "A device of this server: " + strings.Join(strings.Fields(cmp.Or(s.Inner, d.Type)), " "), nil
	}
}

// arguments are what QEMU is told besides what libvirt makes of a definition.
func arguments(dec *xml.Decoder, at xml.StartElement) (string, error) {
	var c struct {
		Args []struct {
			Value string `xml:"value,attr"`
		} `xml:"arg"`
		Env []struct {
			Name  string `xml:"name,attr"`
			Value string `xml:"value,attr"`
		} `xml:"env"`
	}
	if err := dec.DecodeElement(&c, &at); err != nil {
		return "", err
	}
	var all []string
	for _, e := range c.Env {
		all = append(all, e.Name+"="+e.Value)
	}
	for _, a := range c.Args {
		all = append(all, a.Value)
	}
	return "QEMU started with " + strings.Join(all, " "), nil
}

// Restore is WhileStopped for putting a machine back from def: once back has
// put its disks back, it is defined as it was, and started if it ran before or
// when it was backed up. When back fails it is started again as it was. start
// can be an *apps.NotRemade.
func (v *VMs) Restore(ctx context.Context, id string, def apps.Definition, out io.Writer, back func(context.Context) error) (err, start error) {
	a, err := read(id, def)
	if err != nil {
		return err, nil
	}
	asks, err := v.Asks(id, def)
	if err != nil {
		return err, nil
	}
	if len(asks) > 0 && !def.Accepted {
		return refuse.Conflict(Name(id) + " asks for more than it has here: " + strings.Join(asks, ", ") + "."), nil
	}
	m, err := v.take(id)
	if err != nil {
		return err, nil
	}
	here := m != nil
	if !here {
		m = &machine{id: id, uuid: a.defined.UUID, state: "shut off", domain: domain{Name: Name(id)}}
	}
	if err := v.shutdown(ctx, m); err != nil {
		return err, v.letGo(id)
	}
	if err := back(ctx); err != nil {
		return err, v.letGo(id)
	}
	if err := v.define(a.text); err != nil {
		not := &apps.NotRemade{Why: m.Name + "'s disks are back, but libvirt didn't take its definition: " + err.Error() + ".", Next: "It is set up as it was before."}
		if !here {
			not.Next = "Restore its files into a folder, and add it on the VMs page with the disks from there."
		}
		return nil, errors.Join(not, v.letGo(id))
	}
	_, _ = io.WriteString(out, "set up as it was\n")
	if !here && a.Autostart {
		if err := v.act("autostart", m.uuid); err != nil {
			_, _ = io.WriteString(out, "it isn't started with the VM manager: "+err.Error()+"\n")
		}
	}
	h, _ := v.getHeld(id)
	h.Run = h.Run || a.Running
	if err := v.setHeld(id, &h); err != nil {
		return nil, errors.Join(err, v.letGo(id))
	}
	return nil, v.letGo(id)
}

var _ Folders = (*folders.Folders)(nil)
