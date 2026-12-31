package folders

import (
	"runtime"
	"syscall"
)

const (
	ioprioWhoProcess = 1
	ioprioClassIdle  = 3 << 13
)

// lower puts the calling goroutine on a thread of its own at the lowest
// CPU priority and in the idle I/O class. The thread is never unlocked, so
// Go ends it with the goroutine and its priority goes to no other work.
func lower() {
	runtime.LockOSThread()
	tid := syscall.Gettid()
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, tid, 19)
	_, _, _ = syscall.Syscall(syscall.SYS_IOPRIO_SET, ioprioWhoProcess, uintptr(tid), ioprioClassIdle)
}
