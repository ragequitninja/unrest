package fakehost

import (
	"fmt"
	"hash/fnv"
	"path"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/vms"
)

// file is a file as the backups hold it. gone is one since deleted, changed
// one since written to.
type file struct {
	path          string
	size          int64
	text          string
	mod           time.Time
	gone, changed bool
}

// tree is every file on the server, and those only its backups still have.
// The empty server has no apps.
func tree(empty bool) []file {
	var out []file
	add := func(dir string, year int, names ...string) {
		for _, n := range names {
			f := file{path: path.Join(dir, strings.TrimRight(n, "-+")), gone: strings.HasSuffix(n, "-"), changed: strings.HasSuffix(n, "+")}
			h := fnv.New32a()
			_, _ = h.Write([]byte(f.path))
			r := int64(h.Sum32())
			f.mod = time.Date(year, time.Month(1+r%11), int(1+r%27), int(8+r%12), int(r%60), int(r%59), 0, time.UTC)
			f.text = texts[path.Base(f.path)]
			if f.size = int64(len(f.text)); f.size == 0 {
				f.size = typical(path.Ext(f.path))
				f.size += r % f.size
			}
			out = append(out, f)
		}
	}
	text := func(p, t string) {
		out = append(out, file{path: p, text: t, size: int64(len(t)), mod: time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)})
	}
	// large adds files of about size each.
	large := func(size int64, dir string, year int, names ...string) {
		n := len(out)
		add(dir, year, names...)
		for i := n; i < len(out); i++ {
			out[i].size = size - size/50*int64(i%5)
		}
	}
	docs := "/mnt/user/documents"
	for y := 2021; y <= 2026; y++ {
		add(fmt.Sprintf("%s/Taxes/%d", docs, y), y, "Tax return.pdf", "Payslips.pdf", "Receipts.xlsx")
	}
	add(docs+"/House", 2022, "Mortgage.pdf", "Insurance policy.pdf", "Floor plan.png", "Boiler manual.pdf")
	large(29*gb, docs+"/Archive", 2023, "Old laptop.zip", "Old desktop.zip", "Camcorder tapes.zip")
	add(docs+"/Manuals", 2025, "nas-case.pdf", "ups.pdf")
	add(docs+"/Letters", 2025, "Letter to the council.odt+", "Letter to the council (draft).odt-", "Reference for Kim.odt")
	add(docs, 2025, "Recipes.txt", "Passport scans.pdf", "Budget 2026.xlsx+")

	photos := "/mnt/user/photos"
	for _, a := range []struct {
		year  int
		album string
		first int
		n     int
	}{
		{2023, "Norway", 1042, 24}, {2023, "Christmas", 1288, 12}, {2024, "Garden", 1702, 9}, {2024, "Kim's graduation", 1811, 18},
		{2025, "Summer in Wales", 2207, 32}, {2025, "Birthday party", 2391, 14}, {2026, "Lisbon", 2650, 28},
	} {
		dir := fmt.Sprintf("%s/%d/%s", photos, a.year, a.album)
		for i := range a.n {
			ext := ".jpg"
			switch {
			case i%9 == 8:
				ext = ".mp4"
			case a.album == "Garden" && i > 6:
				ext = ".jpg-"
			}
			add(dir, a.year, fmt.Sprintf("IMG_%d%s", a.first+i, ext))
		}
	}
	for y := 2015; y <= 2022; y++ {
		large(150*gb, photos+"/library", y, fmt.Sprintf("originals-%d.tar", y))
	}
	films := "/mnt/user/media/films"
	large(62*gb, films, 2024, "Metropolis (1927).mkv", "Nosferatu (1922).mkv", "The General (1926).mkv", "Sherlock Jr. (1924).mkv")
	for i := range 40 {
		large(70*gb, films+"/Newsreels", 2023, fmt.Sprintf("Reel %02d.mkv", i+1))
	}
	music := "/mnt/user/media/music/Holst - The Planets"
	add(music, 2022, "01 Mars.flac", "02 Venus.flac", "03 Mercury.flac", "04 Jupiter.flac")
	for _, show := range []string{"Harbour Lights", "The Night Mail", "Allotment"} {
		for season := 1; season <= 4; season++ {
			for e := 1; e <= 10; e++ {
				large(46*gb, fmt.Sprintf("/mnt/user/media/tv/%s/Season %d", show, season), 2020+season, fmt.Sprintf("%s S%02dE%02d.mkv", show, season, e))
			}
		}
	}
	add("/mnt/user/nextcloud/data", 2026, "nextcloud.log+")
	add("/mnt/user/nextcloud/data/maria/files", 2026, "budget.ods", "Notes.txt")
	large(41*gb, "/mnt/user/nextcloud/data/maria/files", 2025, "Camera uploads.zip", "Old phone.zip", "Videos.zip", "Scans.zip")
	add("/mnt/user/isos", 2025, "debian-13.iso", "Windows 11.iso", "virtio-win.iso")
	large(50*gb, "/mnt/user/downloads/complete", 2026, "dataset-1.tar", "dataset-2.tar", "dataset-3.tar", "dataset-4.tar")
	large(34*gb, "/mnt/user/domains/Home Assistant", 2026, "vdisk1.img")
	large(100*gb, "/mnt/user/domains/Windows 11", 2026, "vdisk1.img")
	large(43*gb, "/mnt/user/system/docker", 2026, "docker.img")
	large(gb, "/mnt/user/system/libvirt", 2026, "libvirt.img")
	for _, g := range guests {
		text("/etc/libvirt/qemu/"+g.name+".xml", g.definition())
		add(vms.NVRAM, 2026, path.Base(g.nvram()))
	}

	add("/boot", 2026, "bzimage", "bzroot", "changes.txt")
	add("/boot/config", 2026, "ident.cfg", "share.cfg", "docker.cfg", "domain.cfg", "network.cfg", "go", "super.dat", "passwd", "shadow", "smbpasswd")
	add("/boot/config/shares", 2026, "documents.cfg", "photos.cfg", "media.cfg")
	if empty {
		return out
	}
	large(38*gb, appdata+"/plex/Library/Media", 2026, "previews.db")
	kept := func(a app) {
		add(a.folder(), 2026, a.files...)
		for _, m := range a.mounts {
			add(m.Source, 2026, m.files...)
		}
	}
	for _, a := range containers {
		kept(a)
		text(a.template(), a.templateText())
	}
	large(9*gb, appdata+"/forgejo/forgejo/git/lfs", 2026, "objects.pack")
	for _, s := range stacks {
		for _, a := range s.services {
			kept(a)
		}
		text(s.project()+"/docker-compose.yml", s.composeText())
	}
	for _, a := range everything() {
		def := path.Join(apps.Definitions, a.title())
		text(def+"/app.json", a.definition())
		text(def+"/inspect.json", fmt.Sprintf("[{\"Name\":\"/%s\"}]\n", a.title()))
	}
	for _, g := range guests {
		text(vms.Folder(g.id())+"/vm.json", g.described())
		text(vms.Folder(g.id())+"/domain.xml", g.definition())
	}
	return out
}

// typical is about half the size of files with this extension.
func typical(ext string) int64 {
	switch ext {
	case ".mkv", ".iso", ".img":
		return 4 * gb
	case ".mp4":
		return 90 * mb
	case ".flac":
		return 28 * mb
	case "":
		return 20_000
	case ".jpg", ".png":
		return 3 * mb
	case ".db", ".dump":
		return 6 * mb
	case ".pdf", ".docx", ".odt", ".ods":
		return mb / 3
	}
	return 9000
}

var texts = map[string]string{
	"Recipes.txt": "Flatbread\n\n250 g flour\n150 ml warm water\n1 tsp salt\n\nKnead, rest for an hour, and fry in a dry pan.\n",
	"Notes.txt":   "Call the plumber on Monday.\nThe spare key is with Kim.\n",
	"ident.cfg":   "NAME=\"Tower\"\ntimeZone=\"Europe/London\"\n",
	"docker.cfg":  "DOCKER_ENABLED=\"yes\"\n",
	"domain.cfg":  "SERVICE=\"enable\"\n",
	"go":          "#!/bin/bash\n/usr/local/sbin/emhttp\n",
}

// runningMachine is what libvirt keeps of a machine while it runs.
const runningMachine = `<domstatus state='running' reason='booted' pid='5150'>
  <domain type='kvm' id='1'>
    <name>Home Assistant</name>
    <devices>
      <disk type='file' device='disk'>
        <source file='/mnt/user/domains/Home Assistant/vdisk1.img' index='1'/>
        <target dev='hdc' bus='virtio'/>
      </disk>
    </devices>
  </domain>
</domstatus>
`
