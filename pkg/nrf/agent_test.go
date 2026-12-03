// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrf

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testID = "6a1b2c3d-0000-4000-8000-0000000000a1"

type request struct {
	method, path, contentType string
	body                      []byte
}

// fakeNRF records requests and answers PUT, PATCH and DELETE with scripted statuses (then the
// defaults 201, 204, 204).
type fakeNRF struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []request
	put  []int
	pat  []int
	hb   int32
}

func newFakeNRF(t *testing.T, tlsServer bool) *fakeNRF {
	f := &fakeNRF{hb: 30}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("fake NRF: read request: %v", err)
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, request{r.Method, r.URL.Path, r.Header.Get("Content-Type"), b})
		status := map[string]int{http.MethodPut: http.StatusCreated, http.MethodPatch: http.StatusNoContent, http.MethodDelete: http.StatusNoContent}[r.Method]
		switch {
		case r.Method == http.MethodPut && len(f.put) > 0:
			status, f.put = f.put[0], f.put[1:]
		case r.Method == http.MethodPatch && len(f.pat) > 0:
			status, f.pat = f.pat[0], f.pat[1:]
		}
		hb := f.hb
		f.mu.Unlock()
		if r.Method == http.MethodPut && status < 300 {
			var p map[string]any
			if err := json.Unmarshal(b, &p); err != nil {
				t.Errorf("fake NRF: profile is not JSON: %v", err)
			}
			p["heartBeatTimer"] = hb
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			if err := json.NewEncoder(w).Encode(p); err != nil {
				t.Errorf("fake NRF: answer: %v", err)
			}
			return
		}
		w.WriteHeader(status)
	})
	if tlsServer {
		f.srv = httptest.NewTLSServer(h)
	} else {
		f.srv = httptest.NewServer(h)
	}
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeNRF) requests() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]request(nil), f.reqs...)
}

func mustNew(t *testing.T, cfg Config) *Agent {
	t.Helper()
	a, err := New(cfg, "upf", Interfaces{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func testConfig(uri string) Config {
	return Config{
		Enable: true, URI: uri, NfInstanceID: testID, FQDN: "upf.aether-5gc.svc.cluster.local",
		Plmns:  []Plmn{{Mcc: "001", Mnc: "01"}},
		Slices: []Slice{{Snssai: Snssai{Sst: 1, Sd: "010203"}, Dnns: []string{"internet"}}},
	}
}

// stepper replaces Agent.wait: each wait is reported on waits and lasts until the test sends on
// tick.
type stepper struct {
	waits chan time.Duration
	tick  chan struct{}
}

func newStepper(a *Agent) *stepper {
	s := &stepper{waits: make(chan time.Duration, 16), tick: make(chan struct{})}
	a.wait = func(ctx context.Context, d time.Duration) bool {
		select {
		case s.waits <- d:
		case <-ctx.Done():
			return false
		}
		select {
		case <-s.tick:
			return true
		case <-ctx.Done():
			return false
		}
	}
	return s
}

func (s *stepper) next(t *testing.T, want time.Duration) {
	t.Helper()
	select {
	case d := <-s.waits:
		if d != want {
			t.Fatalf("agent waits %s, want %s", d, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent does not wait")
	}
}

func start(t *testing.T, a *Agent) (*stepper, context.CancelFunc) {
	s := newStepper(a)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return s, cancel
}

func TestRegisterProfile(t *testing.T) {
	f := newFakeNRF(t, false)
	a, err := New(testConfig(f.srv.URL), "upf", Interfaces{N3: net.ParseIP("192.168.252.3"), N6: net.ParseIP("192.168.250.3")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := start(t, a)
	s.next(t, 30*time.Second) // the NRF's heartBeatTimer
	r := f.requests()[0]
	if r.method != http.MethodPut || r.path != "/nnrf-nfm/v1/nf-instances/"+testID || r.contentType != "application/json" {
		t.Fatalf("request %s %s %s, want PUT of the instance as application/json", r.method, r.path, r.contentType)
	}
	var got nfProfile
	if err := json.Unmarshal(r.body, &got); err != nil {
		t.Fatal(err)
	}
	want := nfProfile{
		NfInstanceID: testID, NfType: "UPF", NfStatus: "REGISTERED",
		PlmnList: []Plmn{{"001", "01"}}, SNssais: []Snssai{{1, "010203"}}, Fqdn: "upf.aether-5gc.svc.cluster.local",
		UpfInfo: upfInfo{
			SNssaiUpfInfoList: []snssaiUpfInfoItem{{SNssai: Snssai{1, "010203"}, DnnUpfInfoList: []dnnUpfInfoItem{{"internet"}}}},
			InterfaceUpfInfoList: []interfaceUpfInfoItem{
				{InterfaceType: "N3", Ipv4EndpointAddresses: []string{"192.168.252.3"}},
				{InterfaceType: "N6", Ipv4EndpointAddresses: []string{"192.168.250.3"}},
			},
		},
	}
	if g, w := mustJSON(t, got), mustJSON(t, want); g != w {
		t.Errorf("profile\n %s\nwant\n %s", g, w)
	}
	if !a.Registered() {
		t.Error("not registered after 201")
	}
}

func TestHeartbeatCarriesLoad(t *testing.T) {
	f := newFakeNRF(t, false)
	var mu sync.Mutex
	counters := map[string]uint64{ctrAccessRx: 0, ctrCoreTx: 0}
	clock := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	meter := NewLoadMeter(10_000_000_000, func() (map[string]uint64, error) {
		mu.Lock()
		defer mu.Unlock()
		c := map[string]uint64{}
		for k, v := range counters {
			c[k] = v
		}
		return c, nil
	}, func() time.Time { mu.Lock(); defer mu.Unlock(); return clock })
	meter.Sample() // baseline
	a, err := New(testConfig(f.srv.URL), "upf", Interfaces{}, meter)
	if err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time { return clock }
	s, _ := start(t, a)
	s.next(t, 30*time.Second)
	mu.Lock()
	clock = clock.Add(30 * time.Second)
	counters[ctrAccessRx] = 30 * 2_500_000_000 / 8 // 2.5 Gbit/s for 30 s
	counters[ctrCoreTx] = 30 * 1_000_000_000 / 8
	mu.Unlock()
	s.tick <- struct{}{}
	s.next(t, 30*time.Second)
	r := f.requests()[1]
	if r.method != http.MethodPatch || r.contentType != "application/json-patch+json" {
		t.Fatalf("heart-beat %s %s, want PATCH application/json-patch+json", r.method, r.contentType)
	}
	want := `[{"op":"replace","path":"/nfStatus","value":"REGISTERED"},{"op":"add","path":"/load","value":25},` +
		`{"op":"add","path":"/loadTimeStamp","value":"2026-10-31T12:00:30Z"}]`
	if string(r.body) != want {
		t.Errorf("heart-beat body\n %s\nwant\n %s", r.body, want)
	}
}

func TestHeartbeatWithoutMeterSendsStatusOnly(t *testing.T) {
	f := newFakeNRF(t, false)
	a := mustNew(t, testConfig(f.srv.URL))
	s, _ := start(t, a)
	s.next(t, 30*time.Second)
	s.tick <- struct{}{}
	s.next(t, 30*time.Second)
	if got := string(f.requests()[1].body); got != `[{"op":"replace","path":"/nfStatus","value":"REGISTERED"}]` {
		t.Errorf("heart-beat body %s", got)
	}
}

// TestRegisterAgainWhenForgotten: 404 (TS 29.510) and 500 (the TossiCore NRF for an expired
// profile) to a heart-beat register again at once; other errors keep the heart-beat going.
func TestRegisterAgainWhenForgotten(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := newFakeNRF(t, false)
			f.pat = []int{http.StatusServiceUnavailable, status}
			a := mustNew(t, testConfig(f.srv.URL))
			s, _ := start(t, a)
			s.next(t, 30*time.Second)
			s.tick <- struct{}{} // heart-beat 1: 503, still registered
			s.next(t, 30*time.Second)
			s.tick <- struct{}{} // heart-beat 2: forgotten, so PUT at once
			s.next(t, 30*time.Second)
			var methods []string
			for _, r := range f.requests() {
				methods = append(methods, r.method)
			}
			if got := strings.Join(methods, " "); got != "PUT PATCH PATCH PUT" {
				t.Errorf("requests %s, want PUT PATCH PATCH PUT", got)
			}
		})
	}
}

func TestRegisterRetry(t *testing.T) {
	f := newFakeNRF(t, false)
	f.put = []int{http.StatusServiceUnavailable}
	cfg := testConfig(f.srv.URL)
	cfg.RegisterRetry = "3s"
	a := mustNew(t, cfg)
	s, _ := start(t, a)
	s.next(t, 3*time.Second)
	if a.Registered() {
		t.Fatal("registered after 503")
	}
	s.tick <- struct{}{}
	s.next(t, 30*time.Second)
	if !a.Registered() || len(f.requests()) != 2 {
		t.Errorf("registered %t after %d requests, want true after 2", a.Registered(), len(f.requests()))
	}
}

func TestDeregister(t *testing.T) {
	f := newFakeNRF(t, false)
	a := mustNew(t, testConfig(f.srv.URL))
	if err := a.Deregister(context.Background()); err != nil || len(f.requests()) != 0 {
		t.Fatalf("deregister before registering: %v, %d requests; want nothing sent", err, len(f.requests()))
	}
	s, cancel := start(t, a)
	s.next(t, 30*time.Second)
	cancel()
	if err := a.Deregister(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := f.requests()[len(f.requests())-1]
	if r.method != http.MethodDelete || r.path != "/nnrf-nfm/v1/nf-instances/"+testID || a.Registered() {
		t.Errorf("last request %s %s, registered %t; want DELETE of the instance", r.method, r.path, a.Registered())
	}
}

// TestRegisterOverTLS: the NRF's certificate is verified against nrf.ca_cert.
func TestRegisterOverTLS(t *testing.T) {
	f := newFakeNRF(t, true)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw})
	if err := os.WriteFile(ca, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(f.srv.URL)
	cfg.CACert = ca
	a, err := New(cfg, "upf", Interfaces{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := start(t, a)
	s.next(t, 30*time.Second)
	if !a.Registered() {
		t.Fatal("not registered over TLS with the CA")
	}

	cfg.CACert = ""
	untrusted := mustNew(t, cfg)
	if err := untrusted.register(context.Background()); err == nil {
		t.Error("registered against an unknown CA")
	}
}

func TestGeneratedInstanceID(t *testing.T) {
	cfg := testConfig("http://nrf:29510")
	cfg.NfInstanceID = ""
	a, err := New(cfg, "upf", Interfaces{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !uuidRe.MatchString(a.NfInstanceID()) || a.NfInstanceID()[14] != '4' {
		t.Errorf("instance ID %q, want a version 4 UUID", a.NfInstanceID())
	}
}

func TestValidate(t *testing.T) {
	ok := testConfig("https://nrf:29510")
	for name, edit := range map[string]func(*Config){
		"uri":       func(c *Config) { c.URI = "nrf:29510" },
		"id":        func(c *Config) { c.NfInstanceID = "not-a-uuid" },
		"no plmn":   func(c *Config) { c.Plmns = nil },
		"mcc":       func(c *Config) { c.Plmns = []Plmn{{Mcc: "1", Mnc: "01"}} },
		"no slice":  func(c *Config) { c.Slices = nil },
		"sd":        func(c *Config) { c.Slices[0].Sd = "xyz" },
		"sst":       func(c *Config) { c.Slices[0].Sst = 256 },
		"no dnn":    func(c *Config) { c.Slices[0].Dnns = nil },
		"retry":     func(c *Config) { c.RegisterRetry = "soon" },
		"neg retry": func(c *Config) { c.RegisterRetry = "-1s" },
	} {
		c := ok
		c.Slices = append([]Slice(nil), ok.Slices...)
		edit(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted %+v", name, c)
		}
	}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid config refused: %v", err)
	}
	if err := (Config{URI: "garbage"}).Validate(); err != nil {
		t.Errorf("disabled config checked: %v", err)
	}
}

// TestProfileServices: an offered service (nupf-ee) is listed in nfServiceList with the
// scheme, host and port of its API root, as the NWDAF reads them for the API root.
const svcNupfEE = "nupf-ee"

func TestProfileServices(t *testing.T) {
	f := newFakeNRF(t, false)
	a, err := New(testConfig(f.srv.URL), "upf", Interfaces{}, nil,
		Service{Name: svcNupfEE, APIRoot: "http://upf.aether-5gc.svc.cluster.local:8080", APIFullVersion: "1.3.0"})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := start(t, a)
	s.next(t, 30*time.Second)
	var got map[string]any
	if uerr := json.Unmarshal(f.requests()[0].body, &got); uerr != nil {
		t.Fatal(uerr)
	}
	want := `{"nupf-ee":{"serviceInstanceId":"nupf-ee","serviceName":"nupf-ee","versions":[{"apiVersionInUri":"v1","apiFullVersion":"1.3.0"}],` +
		`"scheme":"http","nfServiceStatus":"REGISTERED","fqdn":"upf.aether-5gc.svc.cluster.local","ipEndPoints":[{"port":8080}]}}`
	var wantList any
	if uerr := json.Unmarshal([]byte(want), &wantList); uerr != nil {
		t.Fatal(uerr)
	}
	if g := mustJSON(t, got["nfServiceList"]); g != mustJSON(t, wantList) {
		t.Errorf("nfServiceList\n %s\nwant\n %s", g, want)
	}

	byIP, err := nfServiceOf(Service{Name: svcNupfEE, APIRoot: "https://10.0.0.7"})
	if err != nil || byIP.Fqdn != "" || len(byIP.IPEndPoints) != 1 || byIP.IPEndPoints[0].Ipv4Address != "10.0.0.7" || byIP.Scheme != "https" {
		t.Errorf("IP API root: %+v, %v", byIP, err)
	}
	for _, bad := range []string{"upf:8080", "http://upf:8080/nupf-ee/v1", "ftp://upf"} {
		if _, err := New(testConfig(f.srv.URL), "upf", Interfaces{}, nil, Service{Name: svcNupfEE, APIRoot: bad}); err == nil {
			t.Errorf("API root %q accepted", bad)
		}
	}
}
