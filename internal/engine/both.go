package engine

import (
	"context"
	"io"

	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/vms"
)

// both are the apps and the virtual machines, for those that take either by its
// id.
type both struct {
	apps *apps.Apps
	vms  *vms.VMs
}

// holder is what an app and a virtual machine have in common.
type holder interface {
	Source(id string, skip []string) (apps.Source, error)
	Size(id string, skip []string) (bytes, files int64, ok bool)
	Live(id string) bool
	Idle(id string) bool
	Holds(id string) bool
	Why(id string) string
	Hold(ctx context.Context, id string, how apps.How, out io.Writer, back func(context.Context) error) (err, start error)
	WhileStopped(ctx context.Context, id string, back func(context.Context) error) (err, start error)
	Restore(ctx context.Context, id string, def apps.Definition, out io.Writer, back func(context.Context) error) (err, start error)
}

func (b both) of(id string) holder {
	if vms.Is(id) {
		return b.vms
	}
	return b.apps
}

func (b both) Docker() apps.Docker { return b.apps.Docker() }
func (b both) VMs() apps.Docker    { return b.vms.Manager() }

func (b both) List() apps.List {
	l := b.apps.List()
	l.VMs, l.Apps = b.VMs(), append(l.Apps, b.vms.List()...)
	return l
}

func (b both) Icon(id string) ([]byte, string, error) { return b.apps.Icon(id) }

func (b both) Title(id string) string {
	if vms.Is(id) {
		return vms.Name(id)
	}
	return b.apps.Title(id)
}

func (b both) Source(id string, skip []string) (apps.Source, error) { return b.of(id).Source(id, skip) }

func (b both) Size(id string, skip []string) (bytes, files int64, ok bool) {
	return b.of(id).Size(id, skip)
}

// First is only of apps: a machine has no containers.
func (b both) First(id string) string { return b.apps.First(id) }

func (b both) Live(id string) bool  { return b.of(id).Live(id) }
func (b both) Idle(id string) bool  { return b.of(id).Idle(id) }
func (b both) Holds(id string) bool { return b.of(id).Holds(id) }
func (b both) Why(id string) string { return b.of(id).Why(id) }

func (b both) Left() []string           { return append(b.apps.Left(), b.vms.Left()...) }
func (b both) Stuck() map[string]string { return b.vms.Stuck() }
func (b both) Keepers(path string) []string {
	return append(b.apps.Keepers(path), b.vms.Keepers(path)...)
}

func (b both) Hold(ctx context.Context, id string, how apps.How, out io.Writer, back func(context.Context) error) (err, start error) {
	return b.of(id).Hold(ctx, id, how, out, back)
}

func (b both) WhileStopped(ctx context.Context, id string, back func(context.Context) error) (err, start error) {
	return b.of(id).WhileStopped(ctx, id, back)
}

func (b both) Restore(ctx context.Context, id string, def apps.Definition, out io.Writer, back func(context.Context) error) (err, start error) {
	return b.of(id).Restore(ctx, id, def, out, back)
}

func (b both) Asks(id string, def apps.Definition) ([]string, error) {
	if vms.Is(id) {
		return b.vms.Asks(id, def)
	}
	return b.apps.Asks(def)
}

// Container is only of apps: a machine keeps its definition.
func (b both) Container(id string) (string, error) {
	if vms.Is(id) {
		return "", nil
	}
	return b.apps.Container(id)
}
