// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package pfcpiface

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/TOSSI-Foundation/tossi-upf/logger"
	pb "github.com/TOSSI-Foundation/tossi-upf/pfcpiface/bess_pb"
	"github.com/TOSSI-Foundation/tossi-upf/pkg/nrf"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	labelSnssai       = "snssai"
	directionUplink   = "uplink"
	directionDownlink = "downlink"
)

var sliceSdRe = regexp.MustCompile(`^[A-Fa-f0-9]{6}$`)

// sliceTotals are the per-slice counters upf_slice_bytes_total and upf_slice_packets_total.
// They carry no per-session label. Every read of the pre-QoS flow-measure module is a delta
// (the module is read-and-clear), whoever reads it: the flow collector of nupf_ee, or the
// scrape of the per-session metrics without it. Each read is added here, so the totals only
// grow, the counts of a session deleted after its last read are added with that read, and a
// BESS restart adds nothing negative. Each rule counts as uplink or downlink by its source
// interface (access or core), as in the Nupf_EventExposure usage reports: the volumes are what
// the UPF matched before QoS, without the downlink GTP-U encapsulation.
type sliceTotals struct {
	// snssai is the label of every series: PFCP gives the UPF no slice per session, so the
	// counts are the slice's only when the UPF serves exactly one S-NSSAI (nrf.slices).
	snssai string
	// lookup finds a session by its F-SEID.
	lookup func(fseid uint64) (PFCPSession, bool)

	mu      sync.Mutex
	dirs    map[flowKey]string // the direction of each rule seen, kept while its session exists
	bytes   map[string]uint64  // by direction
	packets map[string]uint64

	bytesDesc   *prometheus.Desc
	packetsDesc *prometheus.Desc
}

func newSliceTotals(snssai string, lookup func(fseid uint64) (PFCPSession, bool)) *sliceTotals {
	return &sliceTotals{
		snssai:  snssai,
		lookup:  lookup,
		dirs:    map[flowKey]string{},
		bytes:   map[string]uint64{directionUplink: 0, directionDownlink: 0},
		packets: map[string]uint64{directionUplink: 0, directionDownlink: 0},
		bytesDesc: prometheus.NewDesc(prometheus.BuildFQName("upf", "slice", "bytes_total"),
			"Bytes the UPF matched for the slice's PDU sessions before QoS (downlink without GTP-U encapsulation), from the flow-measure modules",
			[]string{labelSnssai, labelDirection}, nil,
		),
		packetsDesc: prometheus.NewDesc(prometheus.BuildFQName("upf", "slice", "packets_total"),
			"Packets the UPF matched for the slice's PDU sessions before QoS, from the flow-measure modules",
			[]string{labelSnssai, labelDirection}, nil,
		),
	}
}

// snssaiLabel is "SST" or "SST-SD" (SD in lower-case hex) when slices lists exactly one
// S-NSSAI, and "unknown" otherwise.
func snssaiLabel(slices []nrf.Slice) string {
	if len(slices) != 1 {
		return UnknownString
	}
	s := slices[0]
	switch {
	case s.Sst < 0 || s.Sst > 255:
		return UnknownString
	case s.Sd == "":
		return fmt.Sprint(s.Sst)
	case sliceSdRe.MatchString(s.Sd):
		return fmt.Sprintf("%d-%s", s.Sst, strings.ToLower(s.Sd))
	}
	return UnknownString
}

// add folds one read of the pre-QoS flow-measure module (the counts since the previous read)
// into the totals, then forgets the rules of sessions that no longer exist: their last counts
// were in this read, as the pre-QoS module is read completely at every read. Counts of a rule
// whose session was deleted before any of its counts was read have no known direction and are
// not counted.
func (t *sliceTotals) add(pre *pb.FlowMeasureReadResponse) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range pre.GetStatistics() {
		k := flowKey{s.Fseid, s.Pdr}
		dir, ok := t.dirs[k]
		if !ok {
			if dir, ok = t.direction(k); !ok {
				continue
			}
			t.dirs[k] = dir
		}
		t.bytes[dir] += s.TotalBytes
		t.packets[dir] += s.TotalPackets
	}
	gone := map[uint64]bool{}
	for k := range t.dirs {
		g, checked := gone[k.fseid]
		if !checked {
			_, exists := t.lookup(k.fseid)
			g = !exists
			gone[k.fseid] = g
		}
		if g {
			delete(t.dirs, k)
		}
	}
}

// direction is the direction of a rule of an existing session.
func (t *sliceTotals) direction(k flowKey) (string, bool) {
	session, ok := t.lookup(k.fseid)
	if !ok {
		return "", false
	}
	rule, ok := session.findPDR(uint32(k.pdr))
	if !ok {
		return "", false
	}
	switch rule.srcIface {
	case access:
		return directionUplink, true
	case core:
		return directionDownlink, true
	}
	return "", false
}

// Describe writes the descriptors of the per-slice counters.
func (t *sliceTotals) Describe(ch chan<- *prometheus.Desc) {
	ch <- t.bytesDesc
	ch <- t.packetsDesc
}

// Collect writes the per-slice counters; it reads no BESS module.
func (t *sliceTotals) Collect(ch chan<- prometheus.Metric) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, dir := range []string{directionUplink, directionDownlink} {
		ch <- prometheus.MustNewConstMetric(t.bytesDesc, prometheus.CounterValue, float64(t.bytes[dir]), t.snssai, dir)
		ch <- prometheus.MustNewConstMetric(t.packetsDesc, prometheus.CounterValue, float64(t.packets[dir]), t.snssai, dir)
	}
}

// setupSliceMetrics registers the per-slice counters when the flow-measure modules are in the
// pipeline (measure_flow) and the data path is BESS. Their counts come from every read of the
// pre-QoS module: with nupf_ee, the flow collector's reads (every collect_interval); without
// it, the reads of a scrape of the per-session metrics, so the totals then advance only when
// /metrics is scraped (a scrape may show the counts of the previous one).
func (p *PFCPIface) setupSliceMetrics() {
	if !p.conf.EnableFlowMeasure {
		return
	}
	b, ok := p.fp.(*bess)
	if !ok {
		return
	}
	t := newSliceTotals(snssaiLabel(p.conf.NRF.Slices), p.findSession)
	if err := prometheus.Register(t); err != nil {
		logger.PfcpLog.Errorw("Per-slice metrics not registered", "error", err)
		return
	}
	b.slices = t
	logger.PfcpLog.Infow("Per-slice metrics enabled", "snssai", t.snssai)
}
