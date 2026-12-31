//go:build !linux

package restic

import (
	"errors"
	"os"
	"os/exec"
)

func apart(_ *exec.Cmd, _ string, _ []string, behind map[string]string, _ *os.File, _ string) error {
	if len(behind) > 0 {
		return errors.ErrUnsupported
	}
	return nil
}

// Reexec does nothing here.
func Reexec() {}
