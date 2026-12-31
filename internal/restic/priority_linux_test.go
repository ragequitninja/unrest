package restic

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestStartPriority(t *testing.T) {
	for _, tc := range []struct {
		priority, nice string
		io             uintptr
	}{
		{"low", "19", 3 << 13},
		{"normal", "0", 0},
		{"high", "-10", 2 << 13},
	} {
		t.Run(tc.priority, func(t *testing.T) {
			c := exec.Command("sleep", "5")
			if err := start(c, tc.priority); errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
				t.Skip("raising a priority takes CAP_SYS_NICE:", err)
			} else if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
			stat, err := os.ReadFile("/proc/" + strconv.Itoa(c.Process.Pid) + "/stat")
			if err != nil {
				t.Fatal(err)
			}
			// The fields after the command's name; nice is the 19th of the line.
			fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+2:]))
			if fields[16] != tc.nice {
				t.Errorf("nice %s", fields[16])
			}
			prio, _, e := syscall.Syscall(syscall.SYS_IOPRIO_GET, ioprioWhoProcess, uintptr(c.Process.Pid), 0)
			if e != 0 || tc.priority != "normal" && prio != tc.io {
				t.Errorf("ioprio %#x %v", prio, e)
			}
			if n, _ := syscall.Getpriority(syscall.PRIO_PROCESS, 0); n != 20 {
				t.Errorf("the daemon's own priority changed: %d", 20-n)
			}
		})
	}
}
