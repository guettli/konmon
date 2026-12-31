package checks

import (
	"time"

	"golang.org/x/sys/unix"
)

// threadCPU returns a clock of the CPU time used by the calling OS thread,
// which the caller must have locked (runtime.LockOSThread). The clock may be
// read from any goroutine. ok is false if the clock is not available.
func threadCPU() (clock func() time.Duration, ok bool) {
	// The clock id of a thread, as pthread_getcpuclockid makes it:
	// CPUCLOCK_SCHED | CPUCLOCK_PERTHREAD_MASK.
	id := int32(^uint32(unix.Gettid())<<3 | 6) //nolint:gosec // the encoding of the kernel
	read := func() (time.Duration, bool) {
		var ts unix.Timespec
		if err := unix.ClockGettime(id, &ts); err != nil {
			return 0, false
		}
		return time.Duration(ts.Nano()), true
	}
	start, ok := read()
	if !ok {
		return nil, false
	}
	return func() time.Duration {
		now, ok := read()
		if !ok {
			// The thread is gone: the call ended.
			return 0
		}
		return now - start
	}, true
}
