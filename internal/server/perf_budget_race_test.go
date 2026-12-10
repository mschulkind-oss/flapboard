//go:build race

package server

import "time"

const scaleLatencyBudget = 1500 * time.Millisecond
