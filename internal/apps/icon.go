package apps

import (
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/ragequitninja/unrest/internal/refuse"
)

// icons are where the Docker manager keeps those it has downloaded: in memory,
// and in Docker's own data.
var icons = []string{"/usr/local/emhttp/state/plugins/dynamix.docker.manager/images", "/var/lib/docker/unraid/images"}

// maxIcon is more than any icon.
const maxIcon = 4 << 20

// Icon is an app's icon and its media type, live or kept.
func (a *Apps) Icon(id string) ([]byte, string, error) {
	if p, ok := a.app(a.look(), id); ok {
		for _, c := range p.Containers {
			file := a.icon(c)
			if file == "" {
				continue
			}
			if b, err := os.ReadFile(file); err == nil {
				return b, imageType(b), nil
			}
		}
	}
	return nil, "", refuse.Missing(name(id) + " has no icon.")
}

// icon is the file with a container's icon, "" when it has none. What the
// Docker manager downloaded is called .png whatever it is, an error page too.
func (a *Apps) icon(container string) string {
	if !containerName.MatchString(container) {
		return ""
	}
	for _, dir := range icons {
		name := a.Host.Path(dir + "/" + container + "-icon.png")
		f, err := os.Open(name)
		if err != nil {
			continue
		}
		head, _ := io.ReadAll(io.LimitReader(f, 4096))
		fi, err := f.Stat()
		_ = f.Close()
		if err == nil && fi.Mode().IsRegular() && fi.Size() <= maxIcon && imageType(head) != "" {
			return name
		}
	}
	return ""
}

// imageType is the media type of an image, "" for anything else.
func imageType(b []byte) string {
	if t := http.DetectContentType(b); strings.HasPrefix(t, "image/") {
		return t
	}
	for d := xml.NewDecoder(bytes.NewReader(b)); ; {
		tok, err := d.RawToken()
		if err != nil {
			return ""
		}
		if s, ok := tok.(xml.StartElement); ok {
			if s.Name.Local == "svg" {
				return "image/svg+xml"
			}
			return ""
		}
	}
}
