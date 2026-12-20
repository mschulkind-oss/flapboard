//go:build unix

package server

import (
	"syscall"
	"testing"
	"time"
)

// processCPUTime returns the whole process's user+sys CPU time via getrusage(RUSAGE_SELF).
func processCPUTime() (time.Duration, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), true
}

var cpuSink uint64

func TestProcessCPUTimeAdvances(t *testing.T) {
	before, ok := processCPUTime()
	if !ok {
		t.Fatal("processCPUTime unavailable on a unix platform")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		for i := uint64(0); i < 1_000_000; i++ {
			cpuSink += i * 2654435761
		}
		after, ok := processCPUTime()
		if !ok {
			t.Fatal("processCPUTime became unavailable")
		}
		if after-before >= 10*time.Millisecond {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("CPU time advanced only %v after 5s of busy loop", after-before)
		}
	}
}
