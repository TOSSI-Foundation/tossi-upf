// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package pfcpiface

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TOSSI-Foundation/tossi-upf/pkg/nrf"
)

// usageSessions takes each session's pre-QoS counts, uplink for its access rule and downlink for
// its core rule, and names the UE from the uplink rule; a session no association knows any more
// is left out.
func TestUsageSessions(t *testing.T) {
	store := NewInMemoryStore()
	err := store.PutSession(PFCPSession{
		localSEID: statsTestFSEID,
		PacketForwardingRules: PacketForwardingRules{pdrs: []pdr{
			{pdrID: statsTestULPDR, srcIface: access, ueAddress: ip2int(net.ParseIP(statsTestUEIP))},
			{pdrID: statsTestDLPDR, srcIface: core},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	node := &PFCPNode{}
	node.pConns.Store("smf", &PFCPConn{store: store})
	p := &PFCPIface{fp: &bess{client: flowMeasureStub{}, flows: collected(t, 2)}, node: node}
	got := p.usageSessions()
	if len(got) != 1 {
		t.Fatalf("%d sessions, want 1: %+v", len(got), got)
	}
	s := got[0]
	// flowMeasureStub's pre-QoS rules: uplink 12 packets / 12600 B, downlink 9 / 9500, per read.
	if s.ID != statsTestFSEID || s.UEIPv4.String() != statsTestUEIP || s.ULBytes != 25200 || s.ULPackets != 24 ||
		s.DLBytes != 19000 || s.DLPackets != 18 {
		t.Errorf("session %+v, want UL 25200 B/24 packets and DL 19000 B/18 packets for %s (two reads)", s, statsTestUEIP)
	}
	node.pConns.Store("smf", &PFCPConn{store: NewInMemoryStore()}) // the session was deleted
	if got := p.usageSessions(); len(got) != 0 {
		t.Errorf("deleted session still reported: %+v", got)
	}
}

func TestNupfConfig(t *testing.T) {
	const on, off = "true", "false"
	base := `{"mode": "af_packet", "measure_flow": %s, "nupf_ee": %s}`
	for _, c := range []struct {
		name, flow, nupf string
		ok               bool
	}{
		{"off", off, `{"enable": false}`, true},
		{"on", on, `{"enable": true, "api_root": "http://upf.aether-5gc.svc.cluster.local:8080", "collect_interval": "5s"}`, true},
		{"without measure_flow", off, `{"enable": true, "api_root": "http://upf:8080"}`, false},
		{"API root with a path", on, `{"enable": true, "api_root": "http://upf:8080/nupf-ee/v1"}`, false},
		{"no API root", on, `{"enable": true}`, false},
		{"short interval", on, `{"enable": true, "api_root": "http://upf:8080", "collect_interval": "100ms"}`, false},
	} {
		path := t.TempDir() + "/conf.jsonc"
		mustWriteStringToDisk(fmt.Sprintf(base, c.flow, c.nupf), path)
		_, err := LoadConfigFile(path)
		if (err == nil) != c.ok {
			t.Errorf("%s: error %v, want ok %t", c.name, err, c.ok)
		}
	}
}

// setupNupf serves the Nupf resources on the http server's mux, takes the flow-measure modules
// for its collector, puts the single slice into the reports, and lists nupf-ee for the NRF.
const testAPIRoot = "http://upf:8080"

func TestSetupNupf(t *testing.T) {
	conf := Conf{
		NupfEE: NupfEEConfig{Enable: true, APIRoot: testAPIRoot},
		NRF:    nrf.Config{Slices: []nrf.Slice{{Snssai: nrf.Snssai{Sst: 1, Sd: "010203"}, Dnns: []string{"internet"}}}},
	}
	b := &bess{client: flowMeasureStub{}}
	p := &PFCPIface{conf: conf, fp: b}
	mux := http.NewServeMux()
	p.setupNupf(mux)
	if b.flows == nil || p.nupf == nil {
		t.Fatal("collector or service not set up")
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	resp, err := http.Post(srv.URL+"/nupf-ee/v1/ee-subscriptions", "application/json", strings.NewReader(`{}`)) //nolint:noctx // test
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST without a subscription answered %d, want 400 from the Nupf service", resp.StatusCode)
	}
	if s := p.nrfServices(); len(s) != 1 || s[0].Name != "nupf-ee" || s[0].APIRoot != testAPIRoot {
		t.Errorf("NRF services %+v", s)
	}

	off := &PFCPIface{conf: Conf{}, fp: &bess{}}
	off.setupNupf(http.NewServeMux())
	if off.nupf != nil || off.nrfServices() != nil {
		t.Error("service set up while nupf_ee is off")
	}
}

// The reports' slice comes from the slices the UPF serves: one S-NSSAI is always in them, even when
// it has several DNNs (live 2026-11-06: internet + ims gave no S-NSSAI, the NWDAF said "unknown").
func TestReportSlice(t *testing.T) {
	one := nrf.Snssai{Sst: 1, Sd: "010203"}
	for _, c := range []struct {
		name   string
		slices []nrf.Slice
		snssai *nrf.Snssai
		dnn    string
	}{
		{"one slice, one DNN", []nrf.Slice{{Snssai: one, Dnns: []string{"internet"}}}, &one, "internet"},
		{"one slice, two DNNs", []nrf.Slice{{Snssai: one, Dnns: []string{"internet", "ims"}}}, &one, ""},
		{"two slices", []nrf.Slice{{Snssai: one, Dnns: []string{"internet"}}, {Snssai: nrf.Snssai{Sst: 2}, Dnns: []string{"iot"}}}, nil, ""},
		{"none", nil, nil, ""},
	} {
		s, dnn := reportSlice(c.slices)
		switch {
		case c.snssai == nil && s != nil:
			t.Errorf("%s: S-NSSAI %+v, want none", c.name, *s)
		case c.snssai != nil && (s == nil || s.Sst != c.snssai.Sst || s.Sd != c.snssai.Sd):
			t.Errorf("%s: S-NSSAI %+v, want %+v", c.name, s, *c.snssai)
		case dnn != c.dnn:
			t.Errorf("%s: DNN %q, want %q", c.name, dnn, c.dnn)
		}
	}
}

// With nupf_ee the http server accepts HTTP/2 without TLS (h2c with prior knowledge, what the
// NWDAF sends to an http API root) and still HTTP/1.1; without it the server is unchanged.
func TestHTTPProtocols(t *testing.T) {
	conf := Conf{NupfEE: NupfEEConfig{Enable: true, APIRoot: testAPIRoot}}
	p := &PFCPIface{conf: conf, fp: &bess{client: flowMeasureStub{}}}
	mux := http.NewServeMux()
	p.setupNupf(mux)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = p.httpProtocols()
	srv.Start()
	t.Cleanup(srv.Close)

	for name, client := range map[string]*http.Client{
		"h2c":      {Transport: &http.Transport{Protocols: unencryptedHTTP2()}},
		"HTTP/1.1": http.DefaultClient,
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, srv.URL+"/nupf-ee/v1/ee-subscriptions/none", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		resp.Body.Close()
		want := 1
		if name == "h2c" {
			want = 2
		}
		if resp.StatusCode != http.StatusNotFound || resp.ProtoMajor != want {
			t.Errorf("%s: %d over %s, want 404 over HTTP/%d", name, resp.StatusCode, resp.Proto, want)
		}
	}
	if (&PFCPIface{}).httpProtocols() != nil {
		t.Error("protocols set without nupf_ee")
	}
}

func unencryptedHTTP2() *http.Protocols {
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	return &p
}
