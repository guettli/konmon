//go:build !linux

package checks

import "time"

// threadCPU is not available: the time limit of a call is wall-clock time.
func threadCPU() (clock func() (time.Duration, bool), ok bool) {
	return nil, false
}
