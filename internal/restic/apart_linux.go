package restic

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// helper is the name this program runs itself by to set up what restic sees.
const helper = "restic-apart"

// setup is what the helper does before it becomes restic.
type setup struct {
	Bin, Hostname string
	// Paths are what restic reads. Behind has, by link among them, the folder
	// shown in its place.
	Paths  []string
	Behind map[string]string
	// Into is a folder shown at At, if it is still the one open as intoFD.
	Into, At string
}

const intoFD = 3

// apart has cmd run with hostname as the server's name, for each link in
// behind with the folder it has there in its place, and with into, if any, at
// the empty folder at. All of it holds for that process alone and is gone with
// it, however it ends. Beside a link, only what paths need is left.
func apart(cmd *exec.Cmd, hostname string, paths []string, behind map[string]string, into *os.File, at string) error {
	if hostname == "" && len(behind) == 0 && into == nil {
		return nil
	}
	s := setup{Bin: cmd.Path, Hostname: hostname, Paths: paths, Behind: behind}
	if into != nil {
		s.Into, s.At = into.Name(), at
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	cmd.Path, cmd.Args = "/proc/self/exe", append([]string{helper, string(b)}, cmd.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUTS}
	if len(behind) > 0 || into != nil {
		cmd.SysProcAttr.Cloneflags |= syscall.CLONE_NEWNS
	}
	if into != nil {
		cmd.ExtraFiles = []*os.File{into}
	}
	return nil
}

// Reexec turns this process into restic when apart started it, and returns
// otherwise. main calls it first.
func Reexec() {
	if os.Args[0] != helper || len(os.Args) < 3 {
		return
	}
	err := become(os.Args[1], os.Args[2:])
	fmt.Fprintln(os.Stderr, "restic:", err)
	os.Exit(1)
}

func become(doc string, args []string) error {
	var s setup
	if err := json.Unmarshal([]byte(doc), &s); err != nil {
		return err
	}
	if s.Hostname != "" {
		if err := syscall.Sethostname([]byte(s.Hostname)); err != nil {
			return fmt.Errorf("naming this server: %w", err)
		}
	}
	if len(s.Behind) > 0 || s.Into != "" {
		// Nothing mounted here reaches the server's own mounts, while what it
		// unmounts goes here too.
		if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_SLAVE, ""); err != nil {
			return err
		}
	}
	if s.Into != "" {
		if err := enter(s.Into, s.At); err != nil {
			return fmt.Errorf("opening the folder to restore into: %w", err)
		}
	}
	if len(s.Behind) > 0 {
		if err := show(s.Paths, s.Behind); err != nil {
			return fmt.Errorf("showing the folders behind links: %w", err)
		}
	}
	return syscall.Exec(s.Bin, args, os.Environ())
}

// show puts the folder behind each link in the link's place. A mount can't go
// over a link, so an empty folder goes over the one the links are in, and what
// paths need from there is put back in it. It is an error when that would hide
// anything restic is to read.
func show(paths []string, behind map[string]string) error {
	there := slices.DeleteFunc(slices.Clone(paths), func(p string) bool {
		// restic says that it is missing.
		_, err := os.Lstat(p)
		return err != nil
	})
	// Folders reached by different names are the same one, so everything here
	// goes by where paths really are. in has what to put back, by folder and
	// place: from is shown there, and links are made again.
	in, from := map[string]map[string]int{}, map[string]string{}
	for link, to := range behind {
		dir, err := filepath.EvalSymlinks(filepath.Dir(link))
		if err != nil {
			return err
		}
		for _, p := range there {
			if root, err := filepath.EvalSymlinks(p); err == nil && (dir == root || strings.HasPrefix(dir, root+"/")) {
				return fmt.Errorf("%s is a link inside %s, which is read too", link, p)
			}
		}
		in[dir], from[filepath.Join(dir, filepath.Base(link))] = map[string]int{}, to
	}
	links := map[string]string{}
	for _, p := range there {
		err := walk(p, func(place, link string) (stop bool, err error) {
			to, shown := from[place]
			entries := in[filepath.Dir(place)]
			switch {
			case entries == nil:
				return shown, nil
			case link != "" && !shown:
				links[place] = link
				return false, nil
			}
			if _, ok := entries[place]; ok {
				return shown, nil
			}
			// Opened before anything covers it.
			src := cmp.Or(to, place)
			fd, err := syscall.Open(src, oPath|syscall.O_CLOEXEC, 0)
			if err != nil {
				return false, &os.PathError{Op: "open", Path: src, Err: err}
			}
			entries[place] = fd
			return shown, nil
		})
		if err != nil {
			return err
		}
	}
	// A folder comes before those in it, or it would cover them.
	for _, dir := range slices.Sorted(maps.Keys(in)) {
		if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, "mode=755,size=64k"); err != nil {
			return err
		}
		for place, fd := range in[dir] {
			if err := put(place, fd); err != nil {
				return fmt.Errorf("%s: %w", place, err)
			}
		}
		for place, link := range links {
			if filepath.Dir(place) == dir {
				if err := os.Symlink(link, place); err != nil {
					return err
				}
			}
		}
	}
	for _, p := range there {
		if fi, err := os.Lstat(p); err != nil {
			return err
		} else if behind[p] != "" && !fi.IsDir() {
			return fmt.Errorf("%s is still a link", p)
		}
	}
	return nil
}

// walk calls visit with each place on the way to p, as its folder's real path
// and its name, and where it leads if it is a link, until visit says to stop.
func walk(p string, visit func(place, link string) (stop bool, err error)) error {
	at, rest := "/", strings.Split(strings.Trim(p, "/"), "/")
	for hops := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			at = filepath.Dir(at)
			continue
		}
		place := filepath.Join(at, name)
		link, err := os.Readlink(place)
		if err != nil && !errors.Is(err, syscall.EINVAL) {
			return err
		}
		if stop, err := visit(place, link); stop || err != nil {
			return err
		}
		if link == "" {
			at = place
			continue
		}
		if hops++; hops > 40 {
			return &os.PathError{Op: "open", Path: p, Err: syscall.ELOOP}
		}
		if filepath.IsAbs(link) {
			at = "/"
		}
		// A chosen path's own link is not followed unless it is shown.
		if len(rest) > 0 {
			rest = append(strings.Split(link, "/"), rest...)
		}
	}
	return nil
}

// enter shows the folder at path at the folder at. What is open from outside
// can't be mounted here, so path is opened again, and is refused when it leads
// somewhere else by now.
func enter(path, at string) error {
	fd, err := syscall.Open(path, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	var now, was syscall.Stat_t
	if err := errors.Join(syscall.Fstat(fd, &now), syscall.Fstat(intoFD, &was), syscall.Close(intoFD)); err != nil {
		return err
	}
	if now.Dev != was.Dev || now.Ino != was.Ino {
		return fmt.Errorf("%s was replaced meanwhile", path)
	}
	return syscall.Mount(fmt.Sprintf("/proc/self/fd/%d", fd), at, "", syscall.MS_BIND|syscall.MS_REC, "")
}

// put mounts what fd is open on at place, in an empty folder.
func put(place string, fd int) error {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	var err error
	if st.Mode&syscall.S_IFMT == syscall.S_IFDIR {
		err = os.Mkdir(place, 0o755)
	} else {
		err = os.WriteFile(place, nil, 0o600)
	}
	if err != nil {
		return err
	}
	return syscall.Mount(fmt.Sprintf("/proc/self/fd/%d", fd), place, "", syscall.MS_BIND|syscall.MS_REC, "")
}

// oPath is O_PATH, which syscall doesn't have.
const oPath = 0x200000
