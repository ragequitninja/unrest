package folders

import (
	"cmp"
	"encoding/xml"
	"os"
	"path"
	"strings"

	"github.com/ragequitninja/unrest/internal/array"
)

// systemShare is where Unraid puts Docker's and libvirt's images unless told
// otherwise.
const systemShare = "system"

// setting is one of Unraid's from a file on the boot device, or what the
// webGui takes it to be when it isn't there.
func (f *Folders) setting(file, key, otherwise string) string {
	ini, err := array.ReadINI(f.host.Path("/boot/config/" + file))
	if err != nil {
		return otherwise
	}
	return cmp.Or(ini[""][key], otherwise)
}

// libvirt is its image, or the folder used in place of one. It holds the
// virtual machines' definitions, which the settings backup reads where it is
// mounted.
func (f *Folders) libvirt() string {
	p := path.Clean(f.setting("domain.cfg", "IMAGE_FILE", "/mnt/user/system/libvirt/libvirt.img"))
	// A setting that is wrong must not leave out more than itself.
	if locate(p).rest == "" {
		return ""
	}
	return p
}

// appdata is where Docker's apps keep their folders.
func (f *Folders) appdata() string {
	p := path.Clean(f.setting("docker.cfg", "DOCKER_APP_CONFIG_PATH", "/mnt/user/appdata/"))
	if w := locate(p); w.kind == "" || w.kind != kindShare && w.rest == "" {
		return ""
	}
	return p
}

// moved reports whether the mover takes files from p, a path without links,
// to another pool or to the array. It goes by a share's primary storage, its
// cachePool, whose files it moves away with useCache yes and to which it brings
// them with prefer.
func (f *Folders) moved(p string) bool {
	w := locate(p)
	if w.kind != kindPool && w.kind != kindArray {
		return false
	}
	top, _, _ := strings.Cut(w.rest, "/")
	ini, err := array.ReadINI(f.host.Path("/var/local/emhttp/shares.ini"))
	if err != nil || strings.HasPrefix(top, ".") {
		return false
	}
	share := ini[top]
	switch share["useCache"] {
	case "yes":
		return w.name == share["cachePool"]
	case "prefer":
		return w.name != share["cachePool"]
	}
	return false
}

// domain is what libvirt keeps of a running virtual machine.
type domain struct {
	State  string `xml:"state,attr"`
	Domain struct {
		Name  string `xml:"name"`
		Disks []struct {
			Device string `xml:"device,attr"`
			Source struct {
				File string `xml:"file,attr"`
			} `xml:"source"`
		} `xml:"devices>disk"`
	} `xml:"domain"`
}

// machines are the images of the virtual machines that run now, by the names
// they go by. libvirt has a file for each for as long as it runs, so it needn't
// be asked, or run at all.
func (f *Folders) machines(t table) []user {
	const dir = "/var/run/libvirt/qemu"
	entries, err := os.ReadDir(f.host.Path(dir))
	if err != nil {
		return nil
	}
	var out []user
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".xml") {
			continue
		}
		b, err := os.ReadFile(f.host.Path(path.Join(dir, e.Name())))
		if err != nil {
			continue
		}
		var d domain
		if xml.Unmarshal(b, &d) != nil || d.State == "shutoff" {
			continue
		}
		for _, disk := range d.Domain.Disks {
			if disk.Source.File == "" || disk.Device == "cdrom" || disk.Device == "floppy" {
				continue
			}
			n, _ := f.resolve(t, disk.Source.File)
			out = append(out, user{n, d.Domain.Name})
		}
	}
	return out
}
