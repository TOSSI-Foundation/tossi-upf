// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package pfcpiface

import (
	"context"
	"fmt"
	"time"

	"github.com/TOSSI-Foundation/tossi-upf/logger"
	"github.com/TOSSI-Foundation/tossi-upf/pkg/nrf"
)

const nrfDeregisterTimeout = 3 * time.Second

// nrfAgent is the UPF's NRF registration (nrf section of upf.jsonc), when enabled.
type nrfAgent struct {
	agent  *nrf.Agent
	cancel context.CancelFunc
	done   chan struct{}
}

// startNRF registers the UPF at the NRF and keeps it registered, if nrf.enable is set. A
// configuration the agent refuses is fatal, as other configuration errors are.
func (p *PFCPIface) startNRF() {
	if !p.conf.NRF.Enable {
		return
	}
	a, err := nrf.New(p.conf.NRF, p.upf.nodeID, nrf.Interfaces{N3: p.upf.accessIP, N6: p.upf.coreIP}, p.loadMeter(), p.nrfServices()...)
	if err != nil {
		logger.NrfLog.Fatalw("NRF registration could not be set up", "error", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.nrf = &nrfAgent{agent: a, cancel: cancel, done: make(chan struct{})}
	logger.NrfLog.Infow("Registering with the NRF", "nf_instance", a.NfInstanceID(), "nrf", p.conf.NRF.URI)
	go func() {
		defer close(p.nrf.done)
		a.Run(ctx)
	}()
}

// stopNRF ends the heart-beat and deregisters (best effort, bounded).
func (p *PFCPIface) stopNRF() {
	if p.nrf == nil {
		return
	}
	p.nrf.cancel()
	<-p.nrf.done
	ctx, cancel := context.WithTimeout(context.Background(), nrfDeregisterTimeout)
	defer cancel()
	if err := p.nrf.agent.Deregister(ctx); err != nil {
		logger.NrfLog.Warnw("NRF deregistration failed", "error", err)
	}
}

// loadMeter measures load on the BESS N3/N6 ports against nrf.nf_load_bps, or else the N3 slice
// rate limit; without a capacity, or without BESS, the heart-beat carries no load.
func (p *PFCPIface) loadMeter() *nrf.LoadMeter {
	capacity := p.conf.NRF.NfLoadBps
	if capacity == 0 {
		capacity = p.conf.SliceMeterConfig.N3RateBps
	}
	b, ok := p.fp.(*bess)
	if capacity == 0 || !ok {
		logger.NrfLog.Infow("NRF heartbeat carries no load: no capacity (nrf.nf_load_bps, n3_bps) or no BESS data path")
		return nil
	}
	logger.NrfLog.Infow("NF load is the highest N3/N6 throughput as a percentage of the capacity", "capacity_bps", capacity)
	return nrf.NewLoadMeter(capacity, func() (map[string]uint64, error) {
		return b.portBytes(p.upf.accessIface, p.upf.coreIface)
	}, nil)
}

// portBytes returns the cumulative rx/tx byte counters of the access and core ports.
func (b *bess) portBytes(access, core string) (map[string]uint64, error) {
	out := map[string]uint64{}
	for label, iface := range map[string]string{"access": access, "core": core} {
		res := b.getPortStats(iface)
		if res == nil || res.Inc == nil || res.Out == nil {
			return nil, fmt.Errorf("no port statistics for %s", iface)
		}
		out[label+"/rx"], out[label+"/tx"] = res.Inc.Bytes, res.Out.Bytes
	}
	return out, nil
}
