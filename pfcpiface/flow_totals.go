// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package pfcpiface

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-upf/logger"
	pb "github.com/TOSSI-Foundation/tossi-upf/pfcpiface/bess_pb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// flowModules are the flow-measure modules a read covers, in the order sessionFlows returns them.
var flowModules = [...]string{PreQosFlowMeasure, PostUlQosFlowMeasure, PostDlQosFlowMeasure}

// flowPercentiles are the latency and jitter percentiles requested from the flow-measure modules.
var flowPercentiles = []float64{50, 90, 99}

type flowKey struct{ fseid, pdr uint64 }

// flowTotals owns the BESS flow measurements when something besides the Prometheus scrape needs
// them (the Nupf_EventExposure service). The modules are read-and-clear: every reader takes
// the counts since the previous read, so two readers would each see part of the traffic. One
// collector reads them on a timer and keeps cumulative counts per session rule, plus the latest
// latency and jitter; SessionStats and the usage reports read these totals instead.
type flowTotals struct {
	mu      sync.Mutex
	modules [len(flowModules)]map[flowKey]*pb.FlowMeasureReadResponse_Statistic
	readAt  time.Time // when the last read was folded in
}

func newFlowTotals() *flowTotals {
	t := &flowTotals{}
	for i := range t.modules {
		t.modules[i] = map[flowKey]*pb.FlowMeasureReadResponse_Statistic{}
	}
	return t
}

// add folds one read (the counts since the previous read) into the totals.
func (t *flowTotals) add(reads [len(flowModules)]*pb.FlowMeasureReadResponse) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.readAt = time.Now()
	for i, r := range reads {
		for _, s := range r.GetStatistics() {
			k := flowKey{s.Fseid, s.Pdr}
			c, ok := t.modules[i][k]
			if !ok {
				t.modules[i][k] = proto.Clone(s).(*pb.FlowMeasureReadResponse_Statistic)
				continue
			}
			c.TotalPackets += s.TotalPackets
			c.TotalBytes += s.TotalBytes
			if s.TotalPackets > 0 {
				// Latency and jitter describe the packets of the last read only.
				c.Latency, c.Jitter = s.Latency, s.Jitter
			}
		}
	}
}

// forget drops the rules of sessions that keep returns false for.
func (t *flowTotals) forget(keep func(fseid uint64) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range t.modules {
		for k := range m {
			if !keep(k.fseid) {
				delete(m, k)
			}
		}
	}
}

// lastRead is when the totals were last updated (zero before the first read).
func (t *flowTotals) lastRead() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.readAt
}

// snapshot returns copies of the totals, shaped as reads of the three modules.
func (t *flowTotals) snapshot() [len(flowModules)]*pb.FlowMeasureReadResponse {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out [len(flowModules)]*pb.FlowMeasureReadResponse
	for i, m := range t.modules {
		r := &pb.FlowMeasureReadResponse{}
		for _, s := range m {
			r.Statistics = append(r.Statistics, proto.Clone(s).(*pb.FlowMeasureReadResponse_Statistic))
		}
		out[i] = r
	}
	return out
}

// sessionFlows flips the buffer flag of the flow-measure modules (which waits for in-flight
// packets to drain) and reads the now inactive side of each with clear.
func (b *bess) sessionFlows(ctx context.Context) ([len(flowModules)]*pb.FlowMeasureReadResponse, error) {
	var out [len(flowModules)]*pb.FlowMeasureReadResponse
	flip, err := b.flipFlowMeasurementBufferFlag(ctx, PreQosFlowMeasure)
	if err != nil {
		logger.BessLog.Errorw("BESS module read failed", "module", PreQosFlowMeasure, "error", err)
		return out, err
	}
	for i, module := range flowModules {
		if out[i], err = b.readFlowMeasurement(ctx, module, flip.OldFlag, true, flowPercentiles); err != nil {
			logger.BessLog.Errorw("BESS module read failed", "module", module, "error", err)
			return out, err
		}
	}
	return out, nil
}

// The buffer sides of the flow-measure modules (bess/core/modules/flow_measure.h Flag).
const (
	flowFlagA uint64 = 1
	flowFlagB uint64 = 2
	// flowCmdRead is the flow-measure module command that reads one side.
	flowCmdRead = "read"
)

// collectRead is one collection of the flow measurements. The pre-QoS module is the leader: it
// stamps each packet with the side it writes to, and a flip moves it to the other side. The
// post-QoS modules follow, and learn the side only from the packets they process: after a flip
// one that has seen no packet since still takes the old side for the active one, and refuses
// to read it ("refusing to read active buffer"); the counts are not lost, they become readable
// once traffic has moved it. So every module is read on both sides, with clear: the side a
// module takes for active is refused and read on a later collection, a side read twice is
// empty the second time, and every read that succeeds is kept, whatever the others did.
func (b *bess) collectRead(ctx context.Context) [len(flowModules)]*pb.FlowMeasureReadResponse {
	var out [len(flowModules)]*pb.FlowMeasureReadResponse
	if _, err := b.flipFlowMeasurementBufferFlag(ctx, PreQosFlowMeasure); err != nil {
		logger.BessLog.Warnw("Flow collector: measurement flip failed", "error", err)
	}
	for i, module := range flowModules {
		r := &pb.FlowMeasureReadResponse{}
		for _, flag := range []uint64{flowFlagA, flowFlagB} {
			got, refused, err := b.readFlowSide(ctx, module, flag)
			switch {
			case refused:
			case err != nil:
				logger.BessLog.Debugw("Flow collector side", "module", module, "flag", flag, "error", err)
			default:
				r.Statistics = append(r.Statistics, got.GetStatistics()...)
			}
		}
		out[i] = r
	}
	return out
}

// readFlowSide reads one side of a flow-measure module with clear. refused reports the module's
// refusal to read the side it takes for active, which is not an error here.
func (b *bess) readFlowSide(ctx context.Context, module string, flag uint64) (*pb.FlowMeasureReadResponse, bool, error) {
	arg, err := anypb.New(&pb.FlowMeasureCommandReadArg{
		Clear: true, LatencyPercentiles: flowPercentiles, JitterPercentiles: flowPercentiles, FlagToRead: flag,
	})
	if err != nil {
		return nil, false, err
	}
	resp, err := b.client.ModuleCommand(ctx, &pb.CommandRequest{Name: module, Cmd: flowCmdRead, Arg: arg})
	if err != nil {
		return nil, false, err
	}
	if e := resp.GetError(); e != nil {
		if strings.Contains(e.Errmsg, "refusing to read active buffer") {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("%s: %s", module, e.Errmsg)
	}
	stats := &pb.FlowMeasureReadResponse{}
	if err := resp.Data.UnmarshalTo(stats); err != nil {
		return nil, false, err
	}
	return stats, false, nil
}

// collectFlows reads the flow measurements every interval into b.flows until ctx ends, and
// forgets the sessions keep no longer knows.
func (b *bess) collectFlows(ctx context.Context, interval time.Duration, keep func(fseid uint64) bool) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		// Clearing large tables is slow; this does not block the data path.
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		reads := b.collectRead(rctx)
		cancel()
		b.flows.add(reads)
		b.slices.add(reads[0])
		b.flows.forget(keep)
	}
}
