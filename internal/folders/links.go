package folders

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
)

// maxLinks is how many links a path may go through, as in Linux.
const maxLinks = 40

// real is where a path leads.
type real struct {
	// path has no links in it but those below what isn't there.
	path string
	// linked is set when a link led there that isn't Unraid's own for an
	// exclusive share.
	linked bool
	// self is set when the path itself is a link, an exclusive share's
	// included.
	self bool
	// there is whether something is.
	there bool
	// err is why it can't be told: links that lead back to themselves, or a
	// disk that doesn't answer.
	err error
}

// follow goes through p's links one by one. The system would follow them out
// of a fake host's folder, and doesn't say which there were.
func (f *Folders) follow(p string) real {
	r := real{path: "/"}
	rest := strings.Split(strings.Trim(path.Clean(p), "/"), "/")
	links, ended := 0, false
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]
		// The first time nothing is left is at p's own last name.
		own := len(rest) == 0 && !ended
		ended = ended || own
		switch name {
		case "", ".":
			continue
		case "..":
			r.path = path.Dir(r.path)
			continue
		}
		at := path.Join(r.path, name)
		fi, err := os.Lstat(f.host.Path(at))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			r.path = path.Join(append([]string{at}, rest...)...)
			return r
		}
		if err != nil {
			r.path, r.err = path.Join(append([]string{at}, rest...)...), err
			return r
		}
		if fi.Mode().Type() != fs.ModeSymlink {
			r.path = at
			continue
		}
		if links++; links > maxLinks {
			return real{path: p, linked: true, err: syscall.ELOOP}
		}
		to, err := os.Readlink(f.host.Path(at))
		if err != nil {
			r.path, r.err = at, err
			return r
		}
		r.self = r.self || own
		if w := locate(at); w.kind != kindShare || w.rest != "" || !shareLink(w.name, to) {
			r.linked = true
		}
		if path.IsAbs(to) {
			r.path = "/"
		}
		rest = append(strings.Split(to, "/"), rest...)
	}
	r.there = true
	return r
}

// shareLink reports whether to, what the entry of share in /mnt/user links to,
// is the share's own folder on a pool or a disk. Unraid makes such a link for
// an exclusive share; one to anywhere else is the owner's.
func shareLink(share, to string) bool {
	if !path.IsAbs(to) {
		to = path.Join(User, to)
	}
	w := locate(path.Clean(to))
	return (w.kind == kindPool || w.kind == kindArray) && w.rest == share
}
