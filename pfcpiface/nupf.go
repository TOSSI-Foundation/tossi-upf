// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package pfcpiface

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/TOSSI-Foundation/tossi-upf/logger"
	"github.com/TOSSI-Foundation/tossi-upf/pkg/nrf"
	"github.com/TOSSI-Foundation/tossi-upf/pkg/nupf"
)

// NupfEEConfig is the nupf_ee section of upf.jsonc: the Nupf_EventExposure service
// (USER_DATA_USAGE_MEASURES per PDU session, pkg/nupf). Off unless enable is set.
type NupfEEConfig struct {
	Enable bool `json:"enable"`
	// APIRoot is this UPF's SBI root as consumers reach it (scheme://host:port of the http
	// server, http_port), e.g. http://upf.aether-5gc.svc.cluster.local:8080.
	APIRoot string `json:"api_root"`
	// CollectInterval is the period of the flow-measure reads (default 5s).
	CollectInterval string `json:"collect_interval"`
	// ThroughputStatistics adds throughputStatisticsMeasurement (average and peak rates; peaks
	// over the collect interval) to the THROUGHPUT_MEASUREMENT reports. Default off.
	ThroughputStatistics bool `json:"throughput_statistics"`
	// CACert verifies https notification URIs; empty uses the system roots.
	CACert string `json:"ca_cert"`
}

const (
	defaultCollectInterval = 5 * time.Second
	nupfAPIFullVersion     = "1.3.0"
	nupfNotifyTimeout      = 5 * time.Second
)

func validateNupf(conf Conf) error {
	n := conf.NupfEE
	if !n.Enable {
		return nil
	}
	u, err := url.Parse(n.APIRoot)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || (u.Path != "" && u.Path != "/") {
		return ErrInvalidArgumentWithReason("conf.NupfEE.APIRoot", n.APIRoot, "must be scheme://host[:port]")
	}
	if n.CollectInterval != "" {
		if d, err := time.ParseDuration(n.CollectInterval); err != nil || d < time.Second {
			return ErrInvalidArgumentWithReason("conf.NupfEE.CollectInterval", n.CollectInterval, "a duration of at least 1s")
		}
	}
	if !conf.EnableFlowMeasure {
		return ErrInvalidArgumentWithReason("conf.EnableFlowMeasure", false, "nupf_ee needs measure_flow: the per-session counts come from the flow-measure modules")
	}
	return nil
}

func (c NupfEEConfig) collectInterval() time.Duration {
	if d, err := time.ParseDuration(c.CollectInterval); err == nil && d >= time.Second {
		return d
	}
	return defaultCollectInterval
}

// nupfService is the running Nupf_EventExposure service, when enabled.
type nupfService struct {
	svc    *nupf.Service
	cancel context.CancelFunc
}

// setupNupf creates the service and adds its resources to mux, if nupf_ee is enabled and the
// data path is BESS. The flow collector then owns the flow-measure modules.
func (p *PFCPIface) setupNupf(mux *http.ServeMux) {
	if !p.conf.NupfEE.Enable {
		return
	}
	b, ok := p.fp.(*bess)
	if !ok {
		logger.PfcpLog.Warnw("Nupf_EventExposure not served: nupf_ee is on but the data path is not BESS")
		return
	}
	client, err := nrf.ClientTLS(p.conf.NupfEE.CACert, nupfNotifyTimeout)
	if err != nil {
		logger.PfcpLog.Fatalw("nupf_ee.ca_cert could not be read", "error", err)
	}
	cfg := nupf.Config{APIRoot: p.conf.NupfEE.APIRoot, Client: client, ThroughputStatistics: p.conf.NupfEE.ThroughputStatistics}
	cfg.Snssai, cfg.Dnn = reportSlice(p.conf.NRF.Slices)
	switch s := p.conf.NRF.Slices; {
	case len(s) > 1:
		logger.PfcpLog.Infow("Nupf_EventExposure reports carry no S-NSSAI or DNN: the UPF serves several slices", "slices", len(s))
	case len(s) == 0:
		logger.PfcpLog.Infow("Nupf_EventExposure reports carry no S-NSSAI or DNN: nrf.slices lists none")
	case cfg.Dnn == "":
		logger.PfcpLog.Infow("Nupf_EventExposure reports carry the S-NSSAI, not the DNN: the slice has several DNNs",
			"snssai", fmt.Sprintf("%d-%s", s[0].Sst, s[0].Sd), "dnns", strings.Join(s[0].Dnns, ","))
	}
	b.flows = newFlowTotals()
	p.nupf = &nupfService{svc: nupf.New(cfg, p.usageSessions)}
	p.nupf.svc.Register(mux)
}

// reportSlice is the S-NSSAI and DNN the UPF's reports carry. PFCP gives the UPF none per
// session, so they come from the slices it serves (nrf.slices, set by the deploy): a UPF of one
// S-NSSAI puts it into every report, and its DNN too when that slice has one (live 2026-11-06: a
// slice with internet and ims got no S-NSSAI at all, and the NWDAF counted its traffic as
// "unknown"). Several slices: neither, as the UPF cannot tell a session's slice.
func reportSlice(s []nrf.Slice) (*nupf.Snssai, string) {
	if len(s) != 1 {
		return nil, ""
	}
	sl := &nupf.Snssai{Sst: s[0].Sst, Sd: s[0].Sd}
	if len(s[0].Dnns) == 1 {
		return sl, s[0].Dnns[0]
	}
	return sl, ""
}

// startNupf starts the flow collector and the reporter.
func (p *PFCPIface) startNupf() {
	if p.nupf == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.nupf.cancel = cancel
	b := p.fp.(*bess)
	go b.collectFlows(ctx, p.conf.NupfEE.collectInterval(), func(fseid uint64) bool {
		_, ok := p.findSession(fseid)
		return ok
	})
	go p.nupf.svc.Run(ctx)
	logger.PfcpLog.Infow("Nupf_EventExposure served", "api_root", p.conf.NupfEE.APIRoot, "read_every", p.conf.NupfEE.collectInterval())
}

func (p *PFCPIface) stopNupf() {
	if p.nupf != nil && p.nupf.cancel != nil {
		p.nupf.cancel()
	}
}

// httpProtocols are the protocols of the http server: with nupf_ee, HTTP/1.1 and HTTP/2 without
// TLS (h2c with prior knowledge), as SBI consumers speak it (TS 29.500 requires HTTP/2; the
// NWDAF sends h2c to http API roots); nil otherwise, which leaves the server as before.
func (p *PFCPIface) httpProtocols() *http.Protocols {
	if p.nupf == nil {
		return nil
	}
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	return &protocols
}

// nrfServices are the services listed in the UPF's NRF profile.
func (p *PFCPIface) nrfServices() []nrf.Service {
	if p.nupf == nil {
		return nil
	}
	return []nrf.Service{{Name: "nupf-ee", APIRoot: p.conf.NupfEE.APIRoot, APIFullVersion: nupfAPIFullVersion}}
}

// usageSessions are the PDU sessions with their cumulative usage, from the pre-QoS flow-measure
// module: it leads the buffer flip, so its counts are read completely at every collection (the
// post-QoS modules can only be read once traffic has passed them after a flip, so their last
// counts of an idle session can stay unread). Each rule counts as uplink or downlink by its
// source interface (access or core); the volumes are what the UPF matched before QoS (packets the
// rate limits drop later are included) and without the downlink GTP-U encapsulation.
func (p *PFCPIface) usageSessions() []nupf.Session {
	b, ok := p.fp.(*bess)
	if !ok || b.flows == nil {
		return nil
	}
	byID := map[uint64]*nupf.Session{}
	at := b.flows.lastRead()
	for _, s := range b.flows.snapshot()[0].GetStatistics() {
		session, ok := p.findSession(s.Fseid)
		if !ok {
			continue // deleted since the last read
		}
		rule, ok := session.findPDR(uint32(s.Pdr))
		if !ok {
			continue
		}
		se, seen := byID[s.Fseid]
		if !seen {
			se = &nupf.Session{ID: s.Fseid, At: at}
			for _, r := range session.pdrs {
				if r.IsUplink() && r.ueAddress > 0 {
					se.UEIPv4 = int2ip(r.ueAddress)
					break
				}
			}
			byID[s.Fseid] = se
		}
		switch rule.srcIface {
		case access:
			se.ULBytes += s.TotalBytes
			se.ULPackets += s.TotalPackets
		case core:
			se.DLBytes += s.TotalBytes
			se.DLPackets += s.TotalPackets
		}
	}
	out := make([]nupf.Session, 0, len(byID))
	for _, se := range byID {
		out = append(out, *se)
	}
	return out
}

// findSession looks a session up by its F-SEID in every PFCP association.
func (p *PFCPIface) findSession(fseid uint64) (PFCPSession, bool) {
	var (
		found PFCPSession
		ok    bool
	)
	if p.node == nil {
		return found, false
	}
	p.node.pConns.Range(func(_, value any) bool {
		if con, isConn := value.(*PFCPConn); isConn && con.store != nil {
			found, ok = con.store.GetSession(fseid)
		}
		return !ok
	})
	return found, ok
}

func (c NupfEEConfig) String() string {
	return fmt.Sprintf("{Enable:%t APIRoot:%s CollectInterval:%s ThroughputStatistics:%t}", c.Enable, c.APIRoot, c.CollectInterval, c.ThroughputStatistics)
}
