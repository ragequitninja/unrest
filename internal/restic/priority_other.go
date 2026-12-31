//go:build !linux

package restic

import "os/exec"

func start(c *exec.Cmd, _ string) error { return c.Start() }
