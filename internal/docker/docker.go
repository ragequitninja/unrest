// Package docker is the part of Docker's Engine API that backups use, and of
// what Unraid's own Docker manager does on top of it.
package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// Socket is where Docker answers.
const Socket = "/var/run/docker.sock"

var (
	// ErrDown is Docker not answering, as while it is off or starting.
	ErrDown = errors.New("Docker isn't running")
	// ErrOff is the ErrDown of a Docker nothing listens for, rather than one
	// that broke off or is too busy.
	ErrOff = fmt.Errorf("%w: nothing listens at its socket", ErrDown)
	// ErrMissing is a container Docker doesn't have.
	ErrMissing = errors.New("there is no such container")
)

// Container is one that exists, running or not.
type Container struct {
	ID    string
	Name  string
	Image string
	// Running is also one that Docker keeps restarting. One that is paused
	// isn't running: it does nothing until its owner has it go on.
	Running, Paused bool
	// Network is its network mode: bridge, host, or container:<id> for one
	// that uses another's.
	Network string
	Labels  map[string]string
	Mounts  []Mount
}

// Mount is a folder of the server's, or a volume, in a container.
type Mount struct {
	// Type is bind or volume, and Name a volume's.
	Type, Name string
	// Source is where it is on the server, Target in the container.
	Source, Target string
	ReadOnly       bool
}

// Volume is one of Docker's. Options are what it was made with, such as the
// server a network share is on.
type Volume struct {
	Name, Driver string
	Options      map[string]string
}

// State is one container as it is now.
type State struct {
	ID              string
	Running, Paused bool
	// Started is when it last was, as Docker writes it; "" for never.
	Started  string
	ExitCode int
	// Health is "", starting, healthy or unhealthy.
	Health string
	// StopLimit is how long it says itself it can take to stop, 0 when it
	// doesn't, and less for as long as it takes.
	StopLimit time.Duration
}

// Engine is what backups ask of Docker. A container is named without the
// slash Docker puts before it. A Docker that doesn't answer is ErrDown, and a
// container that isn't there ErrMissing.
type Engine interface {
	Containers(ctx context.Context) ([]Container, error)
	Volumes(ctx context.Context) ([]Volume, error)
	// Networks are the names of Docker's networks.
	Networks(ctx context.Context) ([]string, error)
	// Inspect is docker inspect of the containers named: a JSON list.
	Inspect(ctx context.Context, names []string) ([]byte, error)
	Look(ctx context.Context, name string) (State, error)
	HasImage(ctx context.Context, image string) (bool, error)
	// Follow calls changed once Docker is followed, and after each change to
	// its containers, until ctx is done or Docker stops.
	Follow(ctx context.Context, changed func()) error
	// Stop returns once the container has stopped; one that has already is no
	// error. It is killed after limit, unless that is less than 0. Docker goes
	// on stopping it when ctx is done.
	Stop(ctx context.Context, name string, limit time.Duration) error
	Start(ctx context.Context, name string) error
	// Exec runs sh -c command in a running container, and writes what it says
	// to out. A command that ends with other than 0 is an error, and one still
	// running when ctx is done is killed.
	Exec(ctx context.Context, name, command string, out io.Writer) error
	// Make has Unraid's Docker manager make the container called name from its
	// template, in place of the one there is, with its image downloaded again.
	// It says nothing of how that went: Look tells. The new one runs only if
	// the old one did.
	Make(ctx context.Context, name string, out io.Writer) error
	// Rebuild is Make with the image that is here. The new one runs if it is
	// started with Docker.
	Rebuild(ctx context.Context, name string, out io.Writer) error
	// Remove removes a container, running or not, and keeps its volumes.
	Remove(ctx context.Context, name string) error
}
