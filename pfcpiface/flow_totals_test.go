// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package pfcpiface

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	pb "github.com/TOSSI-Foundation/tossi-upf/pfcpiface/bess_pb"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// noReadStub fails every module command and counts them: with a flow collector, SessionStats
// must not touch the read-and-clear modules.
type noReadStub struct {
	pb.BESSControlClient
	calls *atomic.Int32
}

func (s noReadStub) ModuleCommand(context.Context, *pb.CommandRequest, ...grpc.CallOption) (*pb.CommandResponse, error) {
	s.calls.Add(1)
	return nil, errors.New("the flow-measure modules belong to the collector")
}

// collected returns totals after n reads of flowMeasureStub.
func collected(t *testing.T, n int) *flowTotals {
	t.Helper()
	b := &bess{client: flowMeasureStub{}, flows: newFlowTotals()}
	for range n {
		reads, err := b.sessionFlows(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		b.flows.add(reads)
	}
	return b.flows
}

func stat(r *pb.FlowMeasureReadResponse, pdr uint64) *pb.FlowMeasureReadResponse_Statistic {
	for _, s := range r.Statistics {
		if s.Pdr == pdr {
			return s
		}
	}
	return nil
}

func TestFlowTotalsAccumulate(t *testing.T) {
	snap := collected(t, 2).snapshot()
	pre, ul, dl := snap[0], snap[1], snap[2]
	for _, c := range []struct {
		name           string
		got            *pb.FlowMeasureReadResponse_Statistic
		packets, bytes uint64
	}{
		{"pre-QoS uplink rule", stat(pre, statsTestULPDR), 24, 25200},
		{"pre-QoS downlink rule", stat(pre, statsTestDLPDR), 18, 19000},
		{"post-QoS uplink", stat(ul, statsTestULPDR), 22, 22000},
		{"post-QoS downlink", stat(dl, statsTestDLPDR), 16, 16800},
	} {
		if c.got == nil || c.got.TotalPackets != c.packets || c.got.TotalBytes != c.bytes {
			t.Errorf("%s: %v, want %d packets and %d bytes (two reads)", c.name, c.got, c.packets, c.bytes)
		}
	}
	if s := stat(ul, statsTestULPDR); s.Latency.PercentileValuesNs[2] != 300 {
		t.Errorf("latency %v, want the last read's percentiles", s.Latency.PercentileValuesNs)
	}
}

// The snapshot is a copy: SessionStats cannot change the totals.
func TestFlowTotalsSnapshotIsACopy(t *testing.T) {
	f := collected(t, 1)
	stat(f.snapshot()[1], statsTestULPDR).TotalBytes = 0
	if got := stat(f.snapshot()[1], statsTestULPDR).TotalBytes; got != 11000 {
		t.Errorf("totals changed through a snapshot: %d bytes, want 11000", got)
	}
}

func TestFlowTotalsForget(t *testing.T) {
	f := collected(t, 1)
	f.forget(func(fseid uint64) bool { return fseid != statsTestFSEID })
	for i, r := range f.snapshot() {
		if len(r.Statistics) != 0 {
			t.Errorf("module %s keeps %d rules of a deleted session", flowModules[i], len(r.Statistics))
		}
	}
}

// With a collector, SessionStats reports the cumulative totals and sends BESS nothing.
func TestSessionStatsReportsCollectorTotals(t *testing.T) {
	var calls atomic.Int32
	node := newSessionStatsNode(t)
	node.upf.datapath = &bess{client: noReadStub{calls: &calls}, flows: collected(t, 2)}

	ul := fmt.Sprintf(`direction="uplink",fseid="%d",pdr="%d",ue_ip="%s"`, statsTestFSEID, statsTestULPDR, statsTestUEIP)
	dl := fmt.Sprintf(`direction="downlink",fseid="%d",pdr="%d",ue_ip="%s"`, statsTestFSEID, statsTestDLPDR, statsTestUEIP)
	want := `
# HELP upf_session_tx_bytes Shows the total number of bytes for a given session in UPF. Downlink bytes include GTP-U encapsulation
# TYPE upf_session_tx_bytes gauge
upf_session_tx_bytes{` + ul + `} 22000
upf_session_tx_bytes{` + dl + `} 16800
# HELP upf_session_rx_packets Shows the total number of packets received for a given session in UPF
# TYPE upf_session_rx_packets gauge
upf_session_rx_packets{` + ul + `} 24
upf_session_rx_packets{` + dl + `} 18
`
	err := testutil.CollectAndCompare(NewPFCPNodeCollector(node), strings.NewReader(want), "upf_session_tx_bytes", "upf_session_rx_packets")
	if err != nil {
		t.Error(err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("SessionStats sent %d module commands; the collector owns the modules", n)
	}
}

// sidesStub models the flip and read semantics of bess/core/modules/flow_measure.cc: the
// pre-QoS module leads (a flip moves it to the other side); the post-QoS modules take as active
// the side of the last packet they saw; a read of the side a module takes for active is refused;
// reads clear what they return.
type sidesStub struct {
	pb.BESSControlClient
	mu      sync.Mutex
	current map[string]uint64                                                       // module -> side it takes for active
	sides   map[string]map[uint64]map[flowKey]*pb.FlowMeasureReadResponse_Statistic // module -> side -> rule
}

func newSidesStub() *sidesStub {
	s := &sidesStub{current: map[string]uint64{}, sides: map[string]map[uint64]map[flowKey]*pb.FlowMeasureReadResponse_Statistic{}}
	for _, m := range flowModules {
		s.current[m] = flowFlagA
		s.sides[m] = map[uint64]map[flowKey]*pb.FlowMeasureReadResponse_Statistic{flowFlagA: {}, flowFlagB: {}}
	}
	return s
}

// packet sends one uplink packet of a rule through the pre-QoS and post-QoS uplink modules.
func (s *sidesStub) packet(pdr uint64, bytes uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	side := s.current[PreQosFlowMeasure]
	s.current[PostUlQosFlowMeasure] = side // a follower learns the side from the packet
	for _, m := range []string{PreQosFlowMeasure, PostUlQosFlowMeasure} {
		k := flowKey{statsTestFSEID, pdr}
		st := s.sides[m][side][k]
		if st == nil {
			st = &pb.FlowMeasureReadResponse_Statistic{Fseid: k.fseid, Pdr: k.pdr}
			s.sides[m][side][k] = st
		}
		st.TotalPackets++
		st.TotalBytes += bytes
	}
}

func (s *sidesStub) ModuleCommand(_ context.Context, req *pb.CommandRequest, _ ...grpc.CallOption) (*pb.CommandResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var msg proto.Message
	switch req.Cmd {
	case "flip":
		if req.Name != PreQosFlowMeasure {
			return &pb.CommandResponse{Error: &pb.Error{Code: 22, Errmsg: "only leaders can flip the flag"}}, nil
		}
		old := s.current[req.Name]
		s.current[req.Name] = flowFlagA + flowFlagB - old
		msg = &pb.FlowMeasureFlipResponse{OldFlag: old}
	case "read":
		arg := &pb.FlowMeasureCommandReadArg{}
		if err := req.Arg.UnmarshalTo(arg); err != nil {
			return nil, err
		}
		if arg.FlagToRead == s.current[req.Name] {
			return &pb.CommandResponse{Error: &pb.Error{Code: 22, Errmsg: "refusing to read active buffer"}}, nil
		}
		r := &pb.FlowMeasureReadResponse{}
		for _, st := range s.sides[req.Name][arg.FlagToRead] {
			r.Statistics = append(r.Statistics, st)
		}
		if arg.Clear {
			s.sides[req.Name][arg.FlagToRead] = map[flowKey]*pb.FlowMeasureReadResponse_Statistic{}
		}
		msg = r
	default:
		return nil, fmt.Errorf("unexpected command %q", req.Cmd)
	}
	data, err := anypb.New(msg)
	if err != nil {
		return nil, err
	}
	return &pb.CommandResponse{Data: data}, nil
}

// TestCollectReadAcrossFlips: the live case of revision 8. After a flip the post-QoS uplink
// module still takes the old side for active and refuses it: the collection keeps the pre-QoS
// counts of that cycle, and the follower's counts arrive once traffic has moved it; nothing is
// counted twice.
func TestCollectReadAcrossFlips(t *testing.T) {
	stub := newSidesStub()
	b := &bess{client: stub, flows: newFlowTotals()}
	collect := func() { b.flows.add(b.collectRead(context.Background())) }
	total := func(module int) uint64 {
		var n uint64
		for _, s := range b.flows.snapshot()[module].Statistics {
			n += s.TotalPackets
		}
		return n
	}

	for range 5 {
		stub.packet(statsTestULPDR, 100)
	}
	collect() // flip A->B: pre-QoS reads A; the follower still takes A for active
	if pre, post := total(0), total(1); pre != 5 || post != 0 {
		t.Fatalf("after the first flip: pre-QoS %d, post-QoS %d packets; want 5 and 0 (follower not readable yet)", pre, post)
	}
	for range 3 {
		stub.packet(statsTestULPDR, 100) // stamped B: the follower moves to B
	}
	collect() // flip B->A: pre-QoS reads B; the follower's A is readable now
	if pre, post := total(0), total(1); pre != 8 || post != 5 {
		t.Fatalf("after the second flip: pre-QoS %d, post-QoS %d packets; want 8 and 5", pre, post)
	}
	stub.packet(statsTestULPDR, 100) // stamped A: the follower moves to A, B becomes readable
	collect()
	collect()
	if pre, post := total(0), total(1); pre != 9 || post != 8 {
		t.Errorf("finally: pre-QoS %d, post-QoS %d packets; want 9 and 8 (the follower's last packet waits for traffic)", pre, post)
	}
}
