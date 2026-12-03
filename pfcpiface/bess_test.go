// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Open Networking Foundation
// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation

package pfcpiface

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
)

// The channel these tests pass to GRPCJoin is deliberately unbuffered, because that is
// what SendMsgToUPF allocated before this fix: it is the shape in which a stranded
// sender is observable.

func TestGRPCJoinWaitsForEveryCallBeforeReturning(t *testing.T) {
	b := &bess{}

	const calls = 4

	done := make(chan bool)

	var reported atomic.Int32

	// The failure is reported first and the successes arrive later. A join that returns
	// on the first failure leaves the remaining senders blocked forever on a channel
	// nobody will read again, and returns while their writes are still in flight.
	go func() {
		reported.Add(1)
		done <- false
	}()

	for i := 1; i < calls; i++ {
		go func() {
			time.Sleep(20 * time.Millisecond)
			reported.Add(1)
			done <- true
		}()
	}

	completed, succeeded := b.GRPCJoin(calls, time.Second, done)
	if !completed {
		t.Error("GRPCJoin reported a batch as incomplete when every call reported")
	}

	if succeeded {
		t.Error("GRPCJoin reported success for a batch containing a failed call")
	}

	if got := reported.Load(); got != calls {
		t.Errorf("GRPCJoin returned with %d of %d calls still in flight; every call must have reported",
			calls-int(got), calls)
	}
}

func TestGRPCJoinReportsSuccessWhenEveryCallSucceeds(t *testing.T) {
	b := &bess{}

	const calls = 3

	done := make(chan bool)

	for i := 0; i < calls; i++ {
		go func() { done <- true }()
	}

	if completed, succeeded := b.GRPCJoin(calls, time.Second, done); !completed || !succeeded {
		t.Errorf("GRPCJoin() = (%t, %t) for a batch in which every call succeeded, want (true, true)",
			completed, succeeded)
	}
}

func TestGRPCJoinReportsFailureWhenAnyCallFails(t *testing.T) {
	b := &bess{}

	const calls = 3

	done := make(chan bool)

	// The failure is reported last, so it cannot be found by returning early.
	for i := 0; i < calls-1; i++ {
		go func() { done <- true }()
	}

	go func() {
		time.Sleep(10 * time.Millisecond)
		done <- false
	}()

	if completed, succeeded := b.GRPCJoin(calls, time.Second, done); !completed || succeeded {
		t.Errorf("GRPCJoin() = (%t, %t) for a batch whose last call failed, want (true, false)",
			completed, succeeded)
	}
}

func TestGRPCJoinReturnsWhenACallNeverReports(t *testing.T) {
	b := &bess{}

	done := make(chan bool)

	go func() { done <- true }()

	start := time.Now()

	if completed, succeeded := b.GRPCJoin(2, 50*time.Millisecond, done); completed || succeeded {
		t.Errorf("GRPCJoin() = (%t, %t) for a batch one of whose calls never reported, want (false, false)",
			completed, succeeded)
	}

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("GRPCJoin took %v to give up; the deadline must bound it", elapsed)
	}
}

// A rule the worker abandons before reaching the datapath must still report a result.
// Where it reports nothing, the join can never account for it: the batch consumes its
// whole deadline and only then reports a failure whose cause is already known.
func TestAPDRThatCannotBeExpandedStillReportsItsResult(t *testing.T) {
	b := &bess{}

	done := make(chan bool, 1)

	// Both ports as range matches is refused by CreatePortRangeCartesianProduct, so
	// addPDR returns before it uses the datapath client at all.
	p := pdr{}
	p.appFilter.srcPortRange = newRangeMatchPortRange(100, 200)
	p.appFilter.dstPortRange = newRangeMatchPortRange(300, 400)

	b.addPDR(t.Context(), done, p)

	select {
	case ok := <-done:
		if ok {
			t.Error("a PDR that was never programmed was reported as done")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("addPDR reported nothing for a rule it abandoned; the batch cannot complete")
	}
}

func TestAnIdleLinkToBessdIsWokenNotCalledDown(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	srv := grpc.NewServer()
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if s := conn.GetState(); s != connectivity.Idle {
		t.Fatalf("a new client starts idle, got %v", s)
	}

	if !(&bess{conn: conn}).IsConnected(nil) {
		t.Fatal("an idle link to a running bessd was called down")
	}

	// nothing listening: down, and said within the wait
	dead, err := grpc.NewClient("127.0.0.1:1", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer dead.Close()

	start := time.Now()
	if (&bess{conn: dead}).IsConnected(nil) {
		t.Fatal("a bessd that is not there was called up")
	}

	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("took %v to say down", took)
	}
}
