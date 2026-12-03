// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrf

import (
	"errors"
	"testing"
	"time"
)

// Counter names as the UPF reports them (pfcpiface portBytes).
const ctrAccessRx, ctrCoreTx = "access/rx", "core/tx"

func TestLoadMeter(t *testing.T) {
	at := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	var (
		cur map[string]uint64
		err error
	)
	m := NewLoadMeter(1_000_000_000, func() (map[string]uint64, error) { return cur, err }, func() time.Time { return at })
	step := func(d time.Duration, c map[string]uint64, e error) (int32, bool) {
		at, cur, err = at.Add(d), c, e
		return m.Sample()
	}
	for i, c := range []struct {
		name   string
		d      time.Duration
		values map[string]uint64
		err    error
		load   int32
		ok     bool
	}{
		{"first sample: baseline only", 0, map[string]uint64{ctrAccessRx: 0, ctrCoreTx: 0}, nil, 0, false},
		{"highest counter: 400 Mbit/s of 1 Gbit/s", 10 * time.Second, map[string]uint64{ctrAccessRx: 10 * 50_000_000, ctrCoreTx: 10 * 12_500_000}, nil, 40, true},
		{"idle", 10 * time.Second, map[string]uint64{ctrAccessRx: 10 * 50_000_000, ctrCoreTx: 10 * 12_500_000}, nil, 0, true},
		{"over capacity is 100", 1 * time.Second, map[string]uint64{ctrAccessRx: 10*50_000_000 + 250_000_000, ctrCoreTx: 10 * 12_500_000}, nil, 100, true},
		{"counter went back: baseline", 1 * time.Second, map[string]uint64{ctrAccessRx: 5, ctrCoreTx: 5}, nil, 0, false},
		{"after the reset", 1 * time.Second, map[string]uint64{ctrAccessRx: 5 + 12_500_000, ctrCoreTx: 5}, nil, 10, true},
		{"read error: baseline lost", 1 * time.Second, nil, errors.New("bess down"), 0, false},
		{"after the error", 1 * time.Second, map[string]uint64{ctrAccessRx: 0}, nil, 0, false},
		{"rounding: 0.6 % is 1", 1 * time.Second, map[string]uint64{ctrAccessRx: 750_000}, nil, 1, true},
	} {
		load, ok := step(c.d, c.values, c.err)
		if load != c.load || ok != c.ok {
			t.Errorf("%d %s: load %d ok %t, want %d %t", i, c.name, load, ok, c.load, c.ok)
		}
	}
}
