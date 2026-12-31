package apps

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/safefile"
)

// staysUp is how long a container just put back has to go on running to count
// as one that does.
var staysUp = 3 * time.Second

// Restore is WhileStopped for putting an app back from def: once back has put
// its files back, its template or its stack's project folder among them, its
// container is made again, if it isn't as the template says already, and
// started if it ran before or when it was backed up. None of that is done, and
// what was stopped is started again as it was, when back fails. Other
// containers with the same folders are stopped meanwhile. What it does is
// written to out. start can be a *NotRemade.
func (a *Apps) Restore(ctx context.Context, id string, def Definition, out io.Writer, back func(context.Context) error) (err, start error) {
	r := &remaking{a: a, id: id, name: name(id), def: def, out: out}
	if err := r.read(); err != nil {
		return err, nil
	}
	if r.v, r.live, err = a.ask(ctx, id); err != nil {
		return cmp.Or(ctx.Err(), err), nil
	}
	p := r.live
	if p == nil {
		p = &found{App: App{ID: id, Name: r.name}}
	} else {
		r.was = r.file(p.def.Template)
	}
	r.before = map[string][]byte{}
	for f := range def.Boot {
		r.before[f] = r.file(f)
	}
	leads := r.leads()
	all := slices.Clone(p.containers)
	for _, c := range r.sharing() {
		if !slices.ContainsFunc(all, func(o docker.Container) bool { return o.ID == c.ID }) {
			all = append(all, c)
		}
	}
	all = append(all, r.v.after(all)...)
	if err := a.stop(ctx, p, all[len(p.containers):], out); err != nil {
		return err, a.start(id)
	}
	if err := back(ctx); err != nil {
		return err, a.start(id)
	}
	not := r.links(leads)
	if not != nil {
		not = r.undo(not)
	} else {
		not = r.make(ctx)
	}
	start = a.start(id)
	switch {
	case not != nil && start != nil:
		return nil, errors.Join(not, start)
	case not != nil:
		return nil, not
	case start != nil:
		return nil, start
	}
	return nil, r.runs(ctx)
}

// remaking is an app being put back.
type remaking struct {
	a        *Apps
	id, name string
	def      Definition
	out      io.Writer

	app defined
	// asks is what its owner agreed to.
	asks []string
	// path is where its template is, "" for an app with none.
	path string
	v    *view
	// live is the app as Docker had it, nil when it had none.
	live *found
	// was is the template the live one was made from, and before what was on
	// the boot device where def's files go.
	was    []byte
	before map[string][]byte
	// started is whether it is to run.
	started bool
	// keys are what its container may have, none when its template is the one
	// that was here.
	keys []string
}

// read reads def, and refuses one that isn't of this app or asks for what its
// owner hasn't agreed to.
func (r *remaking) read() error {
	asks, keys, err := r.a.asks(r.def)
	if err != nil {
		return err
	}
	if len(asks) > 0 && !r.def.Accepted {
		return refuse.Conflict(r.name + " asks for more than it has here: " + strings.Join(asks, ", ") + ".")
	}
	r.asks, r.keys = asks, keys
	if err := json.Unmarshal(r.def.App, &r.app); err != nil || r.app.Name != r.name {
		return refuse.Conflict("The backup doesn't say how to make " + r.name + " again. Restore its files into a folder instead.")
	}
	for f := range r.def.Boot {
		if !OnBoot(f) {
			return refuse.Conflict("The backup has " + f + ", which isn't an app's to put back. Restore its files into a folder instead.")
		}
		if path.Dir(f) == templates {
			if r.path != "" {
				return refuse.Conflict("The backup has two templates for " + r.name + ". Restore its files into a folder instead.")
			}
			r.path = f
		}
	}
	return nil
}

// file is what a file on the boot device holds, nil when it isn't there.
func (r *remaking) file(p string) []byte {
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(r.a.Host.Path(p))
	if err != nil {
		return nil
	}
	return append([]byte{}, b...)
}

func (r *remaking) write(p string, b []byte) error {
	return safefile.Write(r.a.Host.Path(p), b, 0o600)
}

// sharing are the running containers with a folder mounted that is put back,
// or one in it. They would go on with the one set aside.
func (r *remaking) sharing() []docker.Container {
	var back []string
	for _, p := range r.app.Parts {
		if p.Included && p.Path != "" {
			n, _ := r.a.Folders.Resolve(path.Clean(p.Path))
			back = append(back, n)
		}
	}
	var out []docker.Container
	for _, c := range r.v.containers {
		if c.Running && slices.ContainsFunc(c.Mounts, func(m docker.Mount) bool {
			n, _ := r.a.Folders.Resolve(path.Clean(m.Source))
			return m.Source != "" && slices.ContainsFunc(back, func(b string) bool { return within(n, b) })
		}) {
			out = append(out, c)
		}
	}
	return out
}

// not is why the container isn't as the backup has it, and what the owner does
// about it: first, when there is something, and then restore it again, or add
// it when it isn't here.
func (r *remaking) not(why, first string) error {
	n := &NotRemade{Why: r.name + "'s files are back, but " + why + "."}
	if r.live != nil {
		n.Next = "It is set up as it was before."
		if first != "" {
			n.Next += " " + first + ", then restore it again."
		}
		return n
	}
	n.Next = "Choose Add Container on the Docker page, and " + strings.TrimSuffix(path.Base(r.path), ".xml") + " as its template."
	if first != "" {
		n.Next = first + ", then c" + n.Next[1:]
	}
	return n
}

// make makes the container again when it has to be, its files being back.
func (r *remaking) make(ctx context.Context) error {
	a := r.a
	for f, b := range r.def.Boot {
		// What was asked about is what it is made from.
		if !bytes.Equal(r.file(f), b) {
			if err := r.write(f, b); err != nil {
				return r.undo(r.not("its template couldn't be written: "+err.Error(), ""))
			}
		}
	}
	if a.touched(r.id) {
		return r.undo(&NotRemade{Why: r.name + " was started while its files were put back, so they may not fit together.", Next: "Restore it again, and leave it stopped until that is done."})
	}
	r.started = r.app.Running || r.live != nil && r.live.Running
	named := func(c docker.Container) bool { return c.Name == r.name }
	switch {
	case !strings.HasPrefix(r.id, "container:"):
		if r.live != nil {
			r.started = r.live.Running
			return nil
		}
		at := "Compose Manager has it on the Docker page: choose Compose Up there."
		if d := r.app.ProjectDir; !strings.HasPrefix(d, projects+"/") {
			at = "Add its project folder, " + shown(d) + ", to Compose Manager, and choose Compose Up."
		}
		return &NotRemade{Why: r.name + "'s files are back, but Unraid can't make the containers of a stack by itself.", Next: at}
	case r.live == nil && slices.ContainsFunc(r.v.containers, named):
		return &NotRemade{Why: r.name + "'s files are back, but another container is called " + r.name + ", one of a stack's.",
			Next: "Rename or remove that one, then choose Add Container on the Docker page, and pick its template."}
	case r.path == "" && r.live != nil:
		return r.run()
	case r.path == "":
		return &NotRemade{Why: r.name + "'s files are back, but it was made manually, without a template, so it can't be made again.",
			Next: "Make it again manually. It ran the image " + shown(r.app.Image) + "."}
	case r.live != nil && r.live.containers[0].Labels[labelManaged] != kindTemplate:
		return r.undo(&NotRemade{Why: r.name + "'s files are back, but the container called " + r.name + " that is here wasn't made from a template, so it was left as it is.",
			Next: "To have the one from the backup, remove it and restore again."})
	case r.live != nil && bytes.Equal(r.was, r.def.Boot[r.path]):
		return r.run()
	}

	t, err := parseTemplate(r.def.Boot[r.path])
	if err == nil {
		err = t.sound(r.name)
	}
	if err != nil {
		return r.undo(r.not("its template can't be used: "+err.Error(), ""))
	}
	if why, first := r.lacks(ctx, t); why != "" {
		return r.undo(r.not(why, first))
	}
	if err := r.alone(); err != nil {
		return r.undo(r.not("another template of the same name is in the way: "+err.Error(), ""))
	}
	if err := r.run(); err != nil {
		return err
	}
	h, _ := a.getHeld(r.id)
	h.Make, h.Only = true, r.keys
	if err := a.setHeld(r.id, &h); err != nil {
		return err
	}
	if a.stays() {
		return nil
	}
	if len(r.asks) > 0 {
		_, _ = io.WriteString(r.out, "It asks for: "+strings.Join(r.asks, ", ")+"\n")
	}
	_, _ = io.WriteString(r.out, "Making its container from its template, with its image downloaded again\n")
	soon, cancel := context.WithTimeout(ctx, makeLimit)
	defer cancel()
	err = a.make(soon, r.id, &h, &capped{w: r.out, left: maxOutput})
	if err != nil && a.stays() || errors.Is(err, docker.ErrDown) {
		// It is still written down as one to make.
		return nil
	}
	if err == nil {
		_, _ = io.WriteString(r.out, "Its container was made\n")
		if r.live == nil && r.app.Autostart {
			if err := a.addAutostart(r.name, r.app.AutostartWait); err != nil {
				slog.Warn("having Unraid start an app with Docker", "app", r.name, "err", err)
			}
		}
		return nil
	}
	switch {
	case ctx.Err() != nil:
		err = errors.New("the restore was stopped before its container was made")
	case soon.Err() != nil:
		err = errors.New("making its container took longer than an hour")
	}
	h, _ = a.getHeld(r.id)
	h.Make, h.Only = false, nil
	if err := a.setHeld(r.id, &h); err != nil {
		return err
	}
	var more *excess
	if errors.As(err, &more) && (r.live == nil || r.was == nil) {
		return &NotRemade{Why: r.name + "'s files are back, but " + more.Error() + ".",
			Next: "Its template was renamed to " + path.Base(r.path) + refused + ". Look at what else is in that backup before you use it."}
	}
	if _, lost := a.state(r.name); r.live == nil || !errors.Is(lost, docker.ErrMissing) {
		return r.undo(r.not(err.Error(), ""))
	}
	// The old one was removed before the new one couldn't be made.
	lost := &NotRemade{Why: r.name + "'s files are back, but its container is gone: " + err.Error() + ".",
		Next: "Choose Add Container on the Docker page, and pick its template."}
	if r.was == nil {
		return lost
	}
	_, _ = io.WriteString(r.out, "Making it again as it was before\n")
	why := r.undo(r.not(err.Error(), ""))
	late, cancel := context.WithTimeout(context.WithoutCancel(ctx), makeLimit)
	defer cancel()
	h, _ = a.getHeld(r.id)
	if err := a.make(late, r.id, &h, &capped{w: r.out, left: maxOutput}); err != nil {
		return lost
	}
	return why
}

// undo gives a container that stays as it is the template it was made from
// back, and answers why.
func (r *remaking) undo(why error) error {
	if r.live == nil {
		return why
	}
	r.started = r.live.Running
	if r.path == "" {
		return errors.Join(why, r.run())
	}
	var err error
	if b := r.before[r.path]; b != nil {
		err = r.write(r.path, b)
	} else {
		err = os.Remove(r.a.Host.Path(r.path))
	}
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if t := r.live.def.Template; t != "" && t != r.path && r.file(t) == nil {
		err = errors.Join(err, r.write(t, r.was))
	}
	if err != nil {
		slog.Warn("putting a template back as it was", "app", r.name, "err", err)
	}
	return errors.Join(why, r.run())
}

// run has the container started, when it is to run.
func (r *remaking) run() error {
	h, _ := r.a.getHeld(r.id)
	i := slices.IndexFunc(h.Containers, func(c stopped) bool { return c.Name == r.name })
	switch {
	case i < 0:
		h.Containers = slices.Insert(h.Containers, 0, stopped{Name: r.name, Run: r.started})
	case h.Containers[i].Run == r.started:
		return nil
	default:
		h.Containers[i].Run = r.started
	}
	return r.a.setHeld(r.id, &h)
}

// lacks is what this server doesn't have that a container from t needs, and
// what to do first. Unraid would make it without a network, and say nothing.
func (r *remaking) lacks(ctx context.Context, t *template) (why, first string) {
	n := t.network()
	if other, ok := strings.CutPrefix(n, "container:"); ok {
		if _, err := r.a.state(other); errors.Is(err, docker.ErrMissing) {
			return "it uses the network of the container " + other + ", which isn't here", "Restore or add " + other
		}
		return "", ""
	}
	nets, err := r.a.Engine.Networks(ctx)
	if err == nil && n != "" && !slices.Contains(nets, n) {
		return "it uses the Docker network " + n + ", which this server doesn't have", "Make that network"
	}
	return "", ""
}

// alone puts other templates of the same container out of Unraid's sight, as
// it would take the first by name.
func (r *remaking) alone() error {
	here, err := os.Stat(r.a.Host.Path(r.path))
	if err != nil {
		return err
	}
	for _, t := range r.a.templateFiles() {
		if t.Name != r.name || t.path == r.path {
			continue
		}
		// The boot device may not tell capitals apart.
		name := r.a.Host.Path(t.path)
		if fi, err := os.Stat(name); err != nil || os.SameFile(fi, here) {
			continue
		}
		if err := os.Rename(name, name+".before-restore"); err != nil {
			return err
		}
		_, _ = io.WriteString(r.out, "Renamed its other template to "+path.Base(t.path)+".before-restore\n")
	}
	return nil
}

// runs is whether what was started goes on running.
func (r *remaking) runs(ctx context.Context) error {
	if !r.started || !strings.HasPrefix(r.id, "container:") {
		return nil
	}
	_ = wait(ctx, staysUp)
	if st, err := r.a.state(r.name); err == nil && !st.Running && !st.Paused {
		return &NotRemade{Why: r.name + " was put back and started, but it stopped again at once, with code " + strconv.Itoa(st.ExitCode) + ".", Next: "Its log on the Docker page says why."}
	}
	return nil
}

// make has the Docker manager make app id's container in place of the one h
// has, and those that use its network after it.
func (a *Apps) make(ctx context.Context, id string, h *hold, out io.Writer) error {
	own := name(id)
	i := slices.IndexFunc(h.Containers, func(c stopped) bool { return c.Name == own })
	old, err := a.state(own)
	switch {
	case errors.Is(err, docker.ErrMissing):
	case err != nil:
		return err
	case i >= 0 && h.Containers[i].ID != "" && old.ID != h.Containers[i].ID:
		// It was made just before the daemon ended.
		if err := a.fits(own, h); err != nil {
			return err
		}
		return a.made(id, h, i, old)
	}
	// One of a daemon that died goes on by itself.
	for a.updating(own) {
		if err := wait(ctx, poll); err != nil {
			return err
		}
	}
	failed := a.Engine.Make(ctx, own, out)
	now, err := a.state(own)
	for n := 0; n < 10 && errors.Is(err, docker.ErrMissing) && ctx.Err() != nil; n++ {
		// It was cut short, and docker may still be making it.
		time.Sleep(poll)
		now, err = a.state(own)
	}
	switch {
	case err == nil && now.ID != old.ID:
		if err := a.fits(own, h); err != nil {
			return err
		}
		return a.made(id, h, i, now)
	case errors.Is(err, docker.ErrDown), ctx.Err() != nil && err == nil:
		return errors.Join(err, ctx.Err())
	case ctx.Err() != nil && old.ID != "" && !a.stays():
		// Without it there is no app at all. Its image is here by now.
		late, cancel := context.WithTimeout(context.WithoutCancel(ctx), startLimit)
		defer cancel()
		return a.make(late, id, h, out)
	case ctx.Err() != nil:
		return ctx.Err()
	case failed != nil:
		return failed
	}
	image := a.templates()[own].Repository
	has, err := a.Engine.HasImage(ctx, image)
	switch {
	case err != nil:
		return err
	case has && now.ID == "" && old.ID != "":
		return errors.New("Docker wouldn't make its container")
	case has && now.ID == "":
		return errors.New("its image " + image + " couldn't be downloaded, or Docker wouldn't make its container")
	}
	return errors.New("its image " + image + " couldn't be downloaded")
}

// made notes the new container of h, at i, and has those that use its network
// made again: they name it by its old number.
func (a *Apps) made(id string, h *hold, i int, now docker.State) error {
	own := stopped{Name: name(id), Run: true}
	if i >= 0 {
		own = h.Containers[i]
		h.Containers = slices.Delete(slices.Clone(h.Containers), i, i+1)
	}
	was := own.ID
	own.ID, own.Started = now.ID, now.Started
	h.Containers, h.Make, h.Only = slices.Insert(h.Containers, 0, own), false, nil
	if err := a.setHeld(id, h); err != nil || was == "" {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), startLimit)
	defer cancel()
	cs, err := a.Engine.Containers(ctx)
	if err != nil {
		return nil
	}
	tmpls := a.templates()
	for _, c := range cs {
		if _, ok := tmpls[c.Name]; !ok || c.Labels[labelManaged] != kindTemplate || c.Network != "container:"+was {
			continue
		}
		if err := a.Engine.Rebuild(ctx, c.Name, io.Discard); err != nil {
			slog.Warn("making a container again that uses another's network", "container", c.Name, "err", err)
		}
		k := slices.IndexFunc(h.Containers, func(o stopped) bool { return o.Name == c.Name })
		if st, err := a.state(c.Name); err == nil && k >= 0 {
			h.Containers[k].ID, h.Containers[k].Started = st.ID, st.Started
		}
	}
	return a.setHeld(id, h)
}

// updating reports whether the Docker manager is making container again.
func (a *Apps) updating(container string) bool {
	return a.process(func(args []string) bool {
		i := slices.IndexFunc(args, func(s string) bool { return path.Base(s) == "update_container" })
		if i < 0 || i+1 >= len(args) {
			return false
		}
		names, _ := url.PathUnescape(args[i+1])
		return slices.Contains(strings.Split(names, "*"), container)
	})
}

// addAutostart has Unraid start a container with Docker, after the others.
func (a *Apps) addAutostart(container string, wait int) error {
	if _, there := a.autostarts()[container]; there {
		return nil
	}
	line := container
	if wait > 0 {
		line += " " + strconv.Itoa(wait)
	}
	f, err := os.OpenFile(a.Host.Path(autostart), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	return errors.Join(err, f.Close())
}
