// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package pfcpiface

import (
	"strconv"
	"strings"
	"testing"

	pb "github.com/TOSSI-Foundation/tossi-upf/pfcpiface/bess_pb"
	"github.com/TOSSI-Foundation/tossi-upf/pkg/nrf"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// sliceTestStore holds one session with an uplink and a downlink rule (statsTest* IDs).
func sliceTestStore(t *testing.T) *InMemoryStore {
	t.Helper()
	store := NewInMemoryStore()
	err := store.PutSession(PFCPSession{
		localSEID: statsTestFSEID,
		PacketForwardingRules: PacketForwardingRules{pdrs: []pdr{
			{pdrID: statsTestULPDR, srcIface: access},
			{pdrID: statsTestDLPDR, srcIface: core},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func preRead(ul, dl uint64) *pb.FlowMeasureReadResponse {
	return &pb.FlowMeasureReadResponse{Statistics: []*pb.FlowMeasureReadResponse_Statistic{
		{Fseid: statsTestFSEID, Pdr: statsTestULPDR, TotalPackets: ul, TotalBytes: ul * 100},
		{Fseid: statsTestFSEID, Pdr: statsTestDLPDR, TotalPackets: dl, TotalBytes: dl * 1000},
	}}
}

func sliceWant(snssai string, ulB, ulP, dlB, dlP int) string {
	l := func(dir string) string { return `{direction="` + dir + `",snssai="` + snssai + `"}` }
	return `
# HELP upf_slice_bytes_total Bytes the UPF matched for the slice's PDU sessions before QoS (downlink without GTP-U encapsulation), from the flow-measure modules
# TYPE upf_slice_bytes_total counter
upf_slice_bytes_total` + l("downlink") + ` ` + strconv.Itoa(dlB) + `
upf_slice_bytes_total` + l("uplink") + ` ` + strconv.Itoa(ulB) + `
# HELP upf_slice_packets_total Packets the UPF matched for the slice's PDU sessions before QoS, from the flow-measure modules
# TYPE upf_slice_packets_total counter
upf_slice_packets_total` + l("downlink") + ` ` + strconv.Itoa(dlP) + `
upf_slice_packets_total` + l("uplink") + ` ` + strconv.Itoa(ulP) + `
`
}

func TestSnssaiLabel(t *testing.T) {
	one := func(sst int32, sd string) []nrf.Slice {
		return []nrf.Slice{{Snssai: nrf.Snssai{Sst: sst, Sd: sd}, Dnns: []string{"internet"}}}
	}
	for _, c := range []struct {
		slices []nrf.Slice
		want   string
	}{
		{one(1, ""), "1"},
		{one(1, "010203"), "1-010203"},
		{one(2, "ABCdef"), "2-abcdef"},
		{one(1, "12345"), "unknown"},
		{one(300, ""), "unknown"},
		{nil, "unknown"},
		{append(one(1, ""), one(2, "")...), "unknown"},
	} {
		if got := snssaiLabel(c.slices); got != c.want {
			t.Errorf("snssaiLabel(%+v) = %q, want %q", c.slices, got, c.want)
		}
	}
}

// Every read is a delta: the counters are their sum per direction, and they never go down,
// also when the counts after a BESS restart are lower than before.
func TestSliceTotalsAccumulateReads(t *testing.T) {
	st := newSliceTotals("1-010203", sliceTestStore(t).GetSession)
	if err := testutil.CollectAndCompare(st, strings.NewReader(sliceWant("1-010203", 0, 0, 0, 0))); err != nil {
		t.Errorf("before any read: %v", err)
	}
	st.add(preRead(10, 20))
	st.add(preRead(5, 1)) // smaller than before: still added
	st.add(nil)           // a failed read
	if err := testutil.CollectAndCompare(st, strings.NewReader(sliceWant("1-010203", 1500, 15, 21000, 21))); err != nil {
		t.Error(err)
	}
}

// The counts read after a session was deleted are added once with the direction learnt while
// it existed; the counters do not drop the session's earlier counts; the rule is then forgotten.
func TestSliceTotalsSessionDeletion(t *testing.T) {
	store := sliceTestStore(t)
	st := newSliceTotals("1", store.GetSession)
	st.add(preRead(10, 20))
	if err := store.DeleteSession(statsTestFSEID); err != nil {
		t.Fatal(err)
	}
	st.add(preRead(1, 2)) // the final counts, read after the deletion
	if len(st.dirs) != 0 {
		t.Errorf("rules of the deleted session still kept: %v", st.dirs)
	}
	st.add(preRead(7, 7)) // nothing known about the rules any more: not counted
	if err := testutil.CollectAndCompare(st, strings.NewReader(sliceWant("1", 1100, 11, 22000, 22))); err != nil {
		t.Error(err)
	}
}

// Rules of unknown sessions, or unknown rules of a known session, have no direction.
func TestSliceTotalsSkipUnknownRules(t *testing.T) {
	st := newSliceTotals("1", sliceTestStore(t).GetSession)
	st.add(&pb.FlowMeasureReadResponse{Statistics: []*pb.FlowMeasureReadResponse_Statistic{
		{Fseid: statsTestFSEID + 1, Pdr: statsTestULPDR, TotalPackets: 5, TotalBytes: 500},
		{Fseid: statsTestFSEID, Pdr: 99, TotalPackets: 5, TotalBytes: 500},
	}})
	if err := testutil.CollectAndCompare(st, strings.NewReader(sliceWant("1", 0, 0, 0, 0))); err != nil {
		t.Error(err)
	}
}

// Without the flow collector, the scrape of the per-session metrics reads the modules; the
// per-slice counters take every one of those reads and the per-session metrics are unchanged.
func TestSessionStatsFeedsSliceTotalsWithoutCollector(t *testing.T) {
	node := newSessionStatsNode(t)
	st := newSliceTotals("1", sliceTestStore(t).GetSession)
	b := node.upf.datapath.(*bess)
	b.slices = st
	nc := NewPFCPNodeCollector(node)
	for range 2 { // two scrapes
		ch := make(chan prometheus.Metric, 100)
		nc.Collect(ch)
		if len(ch) == 0 {
			t.Fatal("no per-session series")
		}
	}
	// flowMeasureStub: pre-QoS uplink 12 packets 12600 bytes, downlink 9 and 9500, per read.
	if err := testutil.CollectAndCompare(st, strings.NewReader(sliceWant("1", 25200, 24, 19000, 18))); err != nil {
		t.Error(err)
	}
}

// A nil sliceTotals (measure_flow off) ignores reads.
func TestSliceTotalsNilIgnoresReads(t *testing.T) {
	var st *sliceTotals
	st.add(preRead(1, 1))
}
