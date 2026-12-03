// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package pfcpiface

import (
	"context"
	"testing"

	pb "github.com/TOSSI-Foundation/tossi-upf/pfcpiface/bess_pb"
	"google.golang.org/grpc"
)

// portStatsStub answers GetPortStats from a table by port name (the interface name + "Fast").
type portStatsStub struct {
	pb.BESSControlClient
	ports map[string]*pb.GetPortStatsResponse
}

func (s portStatsStub) GetPortStats(_ context.Context, req *pb.GetPortStatsRequest, _ ...grpc.CallOption) (*pb.GetPortStatsResponse, error) {
	if r, ok := s.ports[req.Name]; ok {
		return r, nil
	}
	return &pb.GetPortStatsResponse{Error: &pb.Error{Code: 2, Errmsg: "no such port"}}, nil
}

func portStat(rx, tx uint64) *pb.GetPortStatsResponse {
	return &pb.GetPortStatsResponse{
		Inc: &pb.GetPortStatsResponse_Stat{Bytes: rx},
		Out: &pb.GetPortStatsResponse_Stat{Bytes: tx},
	}
}

func TestPortBytes(t *testing.T) {
	b := &bess{client: portStatsStub{ports: map[string]*pb.GetPortStatsResponse{
		"accessFast": portStat(100, 200), "coreFast": portStat(300, 400),
	}}}
	got, err := b.portBytes("access", "core")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]uint64{"access/rx": 100, "access/tx": 200, "core/rx": 300, "core/tx": 400}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %d, want %d (all: %v)", k, got[k], v, got)
		}
	}
	if _, err := b.portBytes("access", "n6"); err == nil {
		t.Error("no error for a port BESS does not know")
	}
}

// TestLoadMeterCapacity: nrf.nf_load_bps, else the N3 slice rate; no meter without a capacity or
// without BESS.
func TestLoadMeterCapacity(t *testing.T) {
	withBess := func(c Conf) *PFCPIface {
		return &PFCPIface{conf: c, fp: &bess{client: portStatsStub{}}, upf: &upf{accessIface: "access", coreIface: "core"}}
	}
	c := Conf{}
	if withBess(c).loadMeter() != nil {
		t.Error("meter without a capacity")
	}
	c.SliceMeterConfig.N3RateBps = 10_000_000_000
	if withBess(c).loadMeter() == nil {
		t.Error("no meter with the N3 slice rate")
	}
	c.SliceMeterConfig.N3RateBps, c.NRF.NfLoadBps = 0, 1_000_000_000
	if withBess(c).loadMeter() == nil {
		t.Error("no meter with nrf.nf_load_bps")
	}
	sim := &PFCPIface{conf: c, fp: &fakeDP{}, upf: &upf{}}
	if sim.loadMeter() != nil {
		t.Error("meter without BESS")
	}
}
