//go:build !unix

package server

import "time"

// processCPUTime reports CPU time as unavailable on non-unix platforms.
func processCPUTime() (time.Duration, bool) {
	return 0, false
}
