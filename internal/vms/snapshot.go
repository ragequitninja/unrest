package vms

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ragequitninja/unrest/internal/apps"
)

// overlay ends the name of the file a machine writes to beside its disk's
// while that is read. A disk that has one was left so by a run.
const overlay = ".unrest-snapshot"

const (
	// mergeLimit bounds writing one back.
	mergeLimit = 2 * time.Hour
	// mergeAgain is how long one that couldn't be is left before it is tried
	// again.
	mergeAgain = 10 * time.Minute
	// arrives is how long libvirt has, once the array is started, to start those
	// it starts by itself. One whose snapshot is being merged wouldn't.
	arrives = 2 * time.Minute
	// leastRoom is what has to be free for what a machine writes meanwhile.
	leastRoom = 8 << 30
)

// snapshotted has a machine write beside its disks while back reads them.
func (v *VMs) snapshotted(ctx context.Context, m *machine, out io.Writer, back func(context.Context) error) (err, start error) {
	v.own(m.id, true)
	defer v.own(m.id, false)
	if err := v.snapshot(m, out); err != nil {
		return &apps.NotRead{Why: "A snapshot of " + m.Name + " couldn't be taken, so it wasn't backed up", Err: err}, v.merged(m)
	}
	_, _ = io.WriteString(out, "a snapshot was taken, and it runs on\n")
	err = back(ctx)
	if v.stays() {
		return err, waits{"its snapshot is merged once the array is started again", apps.ErrStays}
	}
	if start = v.merged(m); start == nil {
		_, _ = io.WriteString(out, "its snapshot was merged\n")
	}
	return err, start
}

// merged merges a machine's snapshot, and says so if it couldn't be.
func (v *VMs) merged(m *machine) error {
	v.letting.Lock()
	defer v.letting.Unlock()
	if err := v.merge(m.uuid); err != nil {
		return v.setStuck(m.id, err)
	}
	// With the disk full it was paused until there was room.
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	if why, _ := v.virsh(ctx, "domstate", m.uuid, "--reason"); why == "paused (I/O error)" {
		if err := v.act("resume", m.uuid); err != nil {
			return &notStarted{m.Name + " ran out of room and couldn't be resumed: " + err.Error(), "Resume it on the VMs page."}
		}
	}
	return nil
}

func (v *VMs) setStuck(id string, err error) error {
	e := &notStarted{Name(id) + "'s snapshot couldn't be merged: " + err.Error(), "It runs on, writing to a file beside its disk. Merging is tried again every 10 minutes."}
	v.holding.Lock()
	defer v.holding.Unlock()
	v.stuck[id] = apps.Told(e)
	v.again = time.Now().Add(mergeAgain)
	return e
}

// Stuck is why the snapshots of machines couldn't be merged, by their ids.
func (v *VMs) Stuck() map[string]string {
	v.holding.Lock()
	defer v.holding.Unlock()
	return maps.Clone(v.stuck)
}

// mergeLeft merges the snapshots of runs that are over. Those that couldn't be
// are left until v.again, unless now. v.letting is held.
func (v *VMs) mergeLeft(now bool) {
	if !now && time.Now().Before(v.again) {
		return
	}
	v.fresh()
	left := map[string]error{}
	for _, m := range v.look() {
		v.holding.Lock()
		mine := v.mine[m.id]
		v.holding.Unlock()
		if mine {
			continue
		}
		if !now && off(m.state) && m.autostart && time.Since(v.opened) < arrives {
			continue
		}
		if on, err := v.overlaid(m.uuid); err == nil && len(on) > 0 {
			slog.Info("merging the snapshot a backup left", "machine", m.Name)
			if err := v.merge(m.uuid); err != nil {
				slog.Warn("merging the snapshot a backup left", "machine", m.Name, "err", err)
				left[m.id] = err
			}
		}
	}
	v.holding.Lock()
	clear(v.stuck)
	v.holding.Unlock()
	for id, err := range left {
		_ = v.setStuck(id, err)
	}
}

// snapshot has a running machine write to a new file beside each of its disks.
// The guest is asked to finish what it writes first, if it has an agent.
func (v *VMs) snapshot(m *machine, out io.Writer) error {
	_, live, err := v.definition(m.uuid, false)
	if err != nil {
		return err
	}
	args := []string{"snapshot-create-as", m.uuid, "--name", "unrest", "--disk-only", "--atomic", "--no-metadata"}
	n := 0
	for _, d := range live.Disks {
		if d.Source.File == "" || d.removable() || d.ReadOnly != nil {
			args = append(args, "--diskspec", d.Target.Dev+",snapshot=no")
			continue
		}
		to := d.Source.File + overlay
		if err := v.clear(d.Source.File, to); err != nil {
			return err
		}
		if _, free, err := v.Host.Room(path.Dir(to)); err == nil && free < leastRoom {
			return fmt.Errorf("there is less than 8 GB free beside %s for what it writes meanwhile", v.Folders.Label(d.Source.File))
		}
		// virsh takes a comma for the end of the name, and two for one in it.
		args = append(args, "--diskspec", d.Target.Dev+",snapshot=external,driver=qcow2,file="+strings.ReplaceAll(to, ",", ",,"))
		n++
	}
	if n == 0 {
		return errors.New("none of its disks is a file it writes to")
	}
	for _, c := range live.Channels {
		if c.Target.Name == "org.qemu.guest_agent.0" && c.Target.State == "connected" {
			err := v.act(append(args, "--quiesce")...)
			if err == nil {
				return nil
			}
			_, _ = io.WriteString(out, "its guest agent couldn't hold its files still, so the snapshot is as after a power cut: "+err.Error()+"\n")
		}
	}
	return v.act(args...)
}

// clear removes a snapshot that was merged and not removed. One written to
// since the disk was may hold what the disk lacks.
func (v *VMs) clear(disk, over string) error {
	old, err := os.Stat(v.Host.Path(over))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if now, err := os.Stat(v.Host.Path(disk)); err != nil || old.ModTime().After(now.ModTime()) {
		return fmt.Errorf("%s is there from an earlier snapshot. Delete it if the virtual machine has all it should", v.Folders.Label(over))
	}
	return os.Remove(v.Host.Path(over))
}

// overlaid are the files a machine writes to in place of its disks, as it runs
// and as it next starts.
func (v *VMs) overlaid(uuid string) ([]string, error) {
	var out []string
	for _, inactive := range []bool{true, false} {
		_, d, err := v.definition(uuid, inactive)
		if err != nil {
			return nil, err
		}
		for _, k := range d.Disks {
			if strings.HasSuffix(k.Source.File, overlay) && !slices.Contains(out, k.Source.File) {
				out = append(out, k.Source.File)
			}
		}
	}
	return out, nil
}

// merge writes what a machine wrote beside its disks into them, and has it use
// them again. Cut short anywhere, it can be done again: until the machine uses
// its disk again, all is still in the file beside it.
func (v *VMs) merge(uuid string) error {
	files, err := v.overlaid(uuid)
	if err != nil || len(files) == 0 {
		return err
	}
	now, err := v.state(uuid)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), mergeLimit)
	defer cancel()
	if !off(now) {
		if err := v.commitLive(ctx, uuid); err != nil {
			return err
		}
	}
	if err := v.redefine(ctx, uuid, off(now)); err != nil {
		return err
	}
	switch left, err := v.overlaid(uuid); {
	case err != nil:
		return err
	case len(left) > 0:
		return errors.New("it still uses " + v.Folders.Label(left[0]))
	}
	for _, f := range files {
		if err := os.Remove(v.Host.Path(f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("removing a merged snapshot", "file", f, "err", err)
		}
	}
	return nil
}

// commitLive merges the snapshot of a machine that runs, only into the file
// right below it: those further down are snapshots of the owner's.
func (v *VMs) commitLive(ctx context.Context, uuid string) error {
	_, live, err := v.definition(uuid, false)
	if err != nil {
		return err
	}
	for _, d := range live.Disks {
		if !strings.HasSuffix(d.Source.File, overlay) {
			continue
		}
		// One begun before the daemon died is in the way. There mostly is none.
		_, _ = v.virsh(ctx, "blockjob", uuid, d.Target.Dev, "--abort")
		if _, err := v.virsh(ctx, "blockcommit", uuid, d.Target.Dev, "--active", "--shallow", "--pivot"); err != nil {
			return err
		}
	}
	return nil
}

var (
	diskFormat = regexp.MustCompile(`(<driver\b[^>]*\btype=)(['"])qcow2['"]`)
	below      = regexp.MustCompile(`(?s)\s*(<backingStore/>|<backingStore\b.*</backingStore>)`)
)

// redefine has a machine start from its disks again, when its definition says
// to start from its snapshot. With commit that is merged first: the machine is
// off.
func (v *VMs) redefine(ctx context.Context, uuid string, commit bool) error {
	text, _, err := v.definition(uuid, true)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	from, changed := int64(0), false
	dec := xml.NewDecoder(bytes.NewReader(text))
	for {
		at := dec.InputOffset()
		t, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		el, ok := t.(xml.StartElement)
		if !ok || el.Name.Local != "disk" {
			continue
		}
		var d disk
		if err := dec.DecodeElement(&d, &el); err != nil {
			return err
		}
		if !strings.HasSuffix(d.Source.File, overlay) {
			continue
		}
		is, err := v.chain(d)
		if err != nil {
			return err
		}
		if len(is) < 2 || is[1].File != strings.TrimSuffix(d.Source.File, overlay) {
			return errors.New("it isn't a snapshot of its disk")
		}
		if is[0].Format == "" {
			return errors.New("it doesn't say what its disk's format is")
		}
		if commit {
			if _, err := v.Run.Run(ctx, "qemu-img", "commit", "-d", "-f", "qcow2", v.Host.Path(d.Source.File)); err != nil {
				return err
			}
		}
		end := dec.InputOffset()
		el2 := string(text[at:end])
		el2 = strings.NewReplacer(overlay+"'", "'", overlay+`"`, `"`).Replace(el2)
		el2 = diskFormat.ReplaceAllString(el2, "${1}${2}"+is[0].Format+"${2}")
		el2 = below.ReplaceAllString(el2, "")
		out.Write(text[from:at])
		out.WriteString(el2)
		from, changed = end, true
	}
	if !changed {
		return nil
	}
	out.Write(text[from:])
	return v.define(out.Bytes())
}

// define gives libvirt a machine's definition, in place of what it had.
func (v *VMs) define(text []byte) error {
	f, err := os.CreateTemp(filepath.Dir(v.Held), "domain-*.xml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(text)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return v.act("define", f.Name())
}
