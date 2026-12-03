// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrf

import (
	"math"
	"sync"
	"time"
)

// ByteCounters returns cumulative byte counters, by name (for example "access/rx"). The BESS
// port counters qualify: GetPortStats does not clear them, unlike the session and latency
// statistics.
type ByteCounters func() (map[string]uint64, error)

// LoadMeter turns cumulative byte counters into the NF load of TS 29.510 (0-100): the highest
// bit rate of any counter since the previous sample, as a percentage of a capacity. A data path
// that busy-polls keeps its CPU near 100 % at any traffic, so CPU time would not show load.
type LoadMeter struct {
	mu          sync.Mutex
	capacityBps float64
	read        ByteCounters
	now         func() time.Time
	last        map[string]uint64
	lastAt      time.Time
}

// NewLoadMeter returns a meter of capacityBps (> 0).
func NewLoadMeter(capacityBps uint64, read ByteCounters, now func() time.Time) *LoadMeter {
	if now == nil {
		now = time.Now
	}
	return &LoadMeter{capacityBps: float64(capacityBps), read: read, now: now}
}

// Sample returns the load since the previous sample. The first sample, a failed read, and a
// counter that went backwards (a data path restart) only set the baseline: ok is false.
func (m *LoadMeter) Sample() (load int32, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, err := m.read()
	at := m.now()
	if err != nil {
		m.last = nil
		return 0, false
	}
	prev, prevAt := m.last, m.lastAt
	m.last, m.lastAt = cur, at
	secs := at.Sub(prevAt).Seconds()
	if prev == nil || secs <= 0 {
		return 0, false
	}
	var peak float64
	for name, v := range cur {
		p, seen := prev[name]
		if !seen {
			continue
		}
		if v < p {
			return 0, false
		}
		peak = math.Max(peak, float64(v-p)*8/secs)
	}
	return int32(math.Min(100, math.Round(peak/m.capacityBps*100))), true
}
