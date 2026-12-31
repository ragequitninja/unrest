package restic

import (
	"os/exec"
	"runtime"
	"syscall"
)

const ioprioWhoProcess = 1

// priorities are nice values and I/O priorities: low is the idle I/O class,
// high the top of best-effort, as real-time could starve everything else.
var priorities = map[string]struct{ nice, io int }{
	"low":  {19, 3 << 13},
	"high": {-10, 2 << 13},
}

// start starts c at a priority. It is per thread on Linux and a child
// inherits it from the thread that forks it, so c is started from a thread
// given it.
func start(c *exec.Cmd, priority string) error {
	p, ok := priorities[priority]
	if !ok {
		return c.Start()
	}
	errc := make(chan error, 1)
	go func() {
		// Never unlocked: Go ends the thread with the goroutine, so its
		// priority is not handed on to other work.
		runtime.LockOSThread()
		tid := syscall.Gettid()
		if err := syscall.Setpriority(syscall.PRIO_PROCESS, tid, p.nice); err != nil {
			errc <- err
			return
		}
		if _, _, e := syscall.Syscall(syscall.SYS_IOPRIO_SET, ioprioWhoProcess, uintptr(tid), uintptr(p.io)); e != 0 {
			errc <- e
			return
		}
		errc <- c.Start()
	}()
	return <-errc
}
