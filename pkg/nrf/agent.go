// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrf

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-upf/logger"
)

const (
	defaultHeartBeat = 60 * time.Second
	requestTimeout   = 10 * time.Second
)

// Agent keeps the UPF registered at the NRF.
type Agent struct {
	cfg     Config
	url     string // the NF instance resource
	profile nfProfile
	client  *http.Client
	meter   *LoadMeter // nil: the heart-beat carries no load
	now     func() time.Time
	// wait sleeps for d, or returns false when ctx ends first (replaced in tests).
	wait func(ctx context.Context, d time.Duration) bool

	mu         sync.Mutex
	registered bool
	heartBeat  time.Duration
}

// New returns an agent for an enabled configuration. nodeID is the FQDN when nrf.fqdn is empty;
// meter may be nil; services are listed in the profile's nfServiceList.
func New(cfg Config, nodeID string, ifs Interfaces, meter *LoadMeter, services ...Service) (*Agent, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	id := cfg.NfInstanceID
	if id == "" {
		var err error
		if id, err = newUUID(); err != nil {
			return nil, err
		}
	}
	fqdn := cfg.FQDN
	if fqdn == "" {
		fqdn = nodeID
	}
	profile, err := buildProfile(cfg, id, fqdn, ifs, services)
	if err != nil {
		return nil, err
	}
	client, err := ClientTLS(cfg.CACert, requestTimeout)
	if err != nil {
		return nil, fmt.Errorf("nrf.ca_cert: %w", err)
	}
	return &Agent{
		cfg:     cfg,
		url:     strings.TrimRight(cfg.URI, "/") + "/nnrf-nfm/v1/nf-instances/" + id,
		profile: profile,
		client:  client,
		meter:   meter,
		now:     time.Now,
		wait:    sleep,
	}, nil
}

// ClientTLS returns an HTTP client (TLS 1.2 or later, HTTP/2 over TLS) that verifies servers
// against the PEM file caCert, or the system roots when it is empty. The TossiCore SBI uses
// certificates of the chart's own CA.
func ClientTLS(caCert string, timeout time.Duration) (*http.Client, error) {
	tlsConf := &tls.Config{MinVersion: tls.VersionTLS12}
	if caCert != "" {
		pem, err := os.ReadFile(caCert)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no PEM certificate", caCert)
		}
		tlsConf.RootCAs = pool
	}
	// A custom TLS configuration turns off net/http's automatic HTTP/2 unless asked for: the
	// TossiCore NFs serve HTTP/2 over TLS.
	transport := &http.Transport{TLSClientConfig: tlsConf, ForceAttemptHTTP2: true}
	return &http.Client{Transport: transport, Timeout: timeout}, nil
}

// NfInstanceID is the ID the UPF registers under.
func (a *Agent) NfInstanceID() string { return a.profile.NfInstanceID }

// Registered says whether the NRF accepted the last registration or heart-beat.
func (a *Agent) Registered() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.registered
}

// Run registers, then sends a heart-beat every heartBeatTimer the NRF granted, until ctx ends.
// A heart-beat answered 404 (TS 29.510) or 500 (the TossiCore NRF's answer for a profile it has
// expired) registers again at once.
func (a *Agent) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if !a.Registered() {
			if err := a.register(ctx); err != nil {
				logger.NrfLog.Warnw("NRF registration failed, retrying", "nrf", a.cfg.URI, "retry_in", a.cfg.registerRetry(), "error", err)
				if !a.wait(ctx, a.cfg.registerRetry()) {
					return
				}
				continue
			}
		}
		a.mu.Lock()
		hb := a.heartBeat
		a.mu.Unlock()
		if !a.wait(ctx, hb) {
			return
		}
		a.heartbeat(ctx)
	}
}

// Deregister removes the profile (NFDeregister) if the UPF is registered.
func (a *Agent) Deregister(ctx context.Context) error {
	if !a.Registered() {
		return nil
	}
	status, _, err := a.do(ctx, http.MethodDelete, "", nil)
	if err != nil {
		return err
	}
	a.setRegistered(false, 0)
	if status != http.StatusNoContent && status != http.StatusNotFound {
		return fmt.Errorf("NFDeregister answered %d", status)
	}
	logger.NrfLog.Infow("Deregistered from the NRF", "nf_instance", a.profile.NfInstanceID)
	return nil
}

func (a *Agent) register(ctx context.Context) error {
	body, err := json.Marshal(a.profile)
	if err != nil {
		return err
	}
	status, resp, err := a.do(ctx, http.MethodPut, "application/json", body)
	if err != nil {
		return err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return fmt.Errorf("answered %d: %s", status, truncate(resp))
	}
	var granted struct {
		HeartBeatTimer int32 `json:"heartBeatTimer"`
	}
	hb := defaultHeartBeat
	if json.Unmarshal(resp, &granted) == nil && granted.HeartBeatTimer > 0 {
		hb = time.Duration(granted.HeartBeatTimer) * time.Second
	}
	a.setRegistered(true, hb)
	logger.NrfLog.Infow("Registered with the NRF", "nf_instance", a.profile.NfInstanceID, "status", status, "heartbeat_every", hb)
	return nil
}

type patchItem struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

func (a *Agent) heartbeat(ctx context.Context) {
	patch := []patchItem{{Op: "replace", Path: "/nfStatus", Value: statusRegistered}}
	if a.meter != nil {
		if load, ok := a.meter.Sample(); ok {
			patch = append(patch,
				patchItem{Op: "add", Path: "/load", Value: load},
				patchItem{Op: "add", Path: "/loadTimeStamp", Value: a.now().UTC().Format(time.RFC3339)})
		}
	}
	body, err := json.Marshal(patch)
	if err != nil {
		logger.NrfLog.Errorw("NRF heartbeat body could not be made", "error", err)
		return
	}
	status, resp, err := a.do(ctx, http.MethodPatch, "application/json-patch+json", body)
	switch {
	case err != nil:
		logger.NrfLog.Warnw("NRF heartbeat failed", "nrf", a.cfg.URI, "error", err)
	case status == http.StatusOK || status == http.StatusNoContent:
	case status == http.StatusNotFound || status == http.StatusInternalServerError:
		logger.NrfLog.Warnw("NRF no longer holds this UPF: registering again", "status", status, "nf_instance", a.profile.NfInstanceID)
		a.setRegistered(false, 0)
	default:
		logger.NrfLog.Warnw("NRF heartbeat refused", "status", status, "body", truncate(resp))
	}
}

func (a *Agent) do(ctx context.Context, method, contentType string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json, application/problem+json")
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

func (a *Agent) setRegistered(r bool, hb time.Duration) {
	a.mu.Lock()
	a.registered = r
	if hb > 0 {
		a.heartBeat = hb
	}
	a.mu.Unlock()
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func truncate(b []byte) string {
	const limit = 200
	if len(b) > limit {
		return string(b[:limit]) + "..."
	}
	return string(b)
}

// newUUID returns a random (version 4) UUID.
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
