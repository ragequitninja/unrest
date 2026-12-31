// Package run runs the host's own programs. Packages that use one take a
// Runner, so their tests run on Fake.
package run

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// Runner runs a program and returns what it wrote to stdout; a failure is
// an error with what it wrote to stderr.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// Exec runs programs on this machine.
type Exec struct{}

// Run implements Runner.
func (Exec) Run(ctx context.Context, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	c := exec.CommandContext(ctx, name, args...)
	c.Stdout, c.Stderr = &stdout, &stderr
	if err := c.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return stdout.String(), fmt.Errorf("%s: %s", name, msg)
		}
		return stdout.String(), fmt.Errorf("%s: %w", name, err)
	}
	return stdout.String(), nil
}

// Fake records what is run and answers from Answer, which gets the
// command line; without it every run succeeds and writes nothing.
type Fake struct {
	Answer func(line string) (string, error)

	mu    sync.Mutex
	lines []string
}

// Run implements Runner.
func (f *Fake) Run(_ context.Context, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.mu.Lock()
	f.lines = append(f.lines, line)
	f.mu.Unlock()
	if f.Answer == nil {
		return "", nil
	}
	return f.Answer(line)
}

// Lines are the command lines run so far.
func (f *Fake) Lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lines...)
}
