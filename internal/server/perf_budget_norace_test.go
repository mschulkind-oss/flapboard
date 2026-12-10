//go:build !race

package server

import "time"

const scaleLatencyBudget = 250 * time.Millisecond
