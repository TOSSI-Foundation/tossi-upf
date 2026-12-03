// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package nrf registers the UPF at the NRF (TS 29.510 Nnrf_NFManagement): NFRegister with a UPF
// profile and upfInfo, a heart-beat that carries the UPF's load, registration again when the NRF
// no longer knows the profile, and NFDeregister at shutdown. It is off unless nrf.enable is set.
package nrf

import (
	"fmt"
	"net/url"
	"regexp"
	"time"
)

// Plmn is a PLMN ID (TS 29.571 PlmnId).
type Plmn struct {
	Mcc string `json:"mcc"`
	Mnc string `json:"mnc"`
}

// Snssai is an S-NSSAI (TS 29.571 Snssai); sd is optional.
type Snssai struct {
	Sst int32  `json:"sst"`
	Sd  string `json:"sd,omitempty"`
}

// Slice is one S-NSSAI the UPF serves, with its DNNs.
type Slice struct {
	Snssai
	Dnns []string `json:"dnns"`
}

// Config is the nrf section of upf.jsonc.
type Config struct {
	Enable bool `json:"enable"`
	// URI is the NRF API root, e.g. https://nrf:29510.
	URI string `json:"uri"`
	// CACert is a PEM file that verifies the NRF's certificate; empty uses the system roots.
	CACert string `json:"ca_cert"`
	// NfInstanceID is the UPF's NF instance ID; empty takes a new UUID at every start, as the
	// the TossiCore SMF does.
	NfInstanceID string `json:"nf_instance_id"`
	// FQDN of the UPF in its profile; empty uses the PFCP node ID.
	FQDN   string  `json:"fqdn"`
	Plmns  []Plmn  `json:"plmns"`
	Slices []Slice `json:"slices"`
	// NfLoadBps is the throughput that counts as 100 % load; 0 uses the N3 slice rate limit,
	// and without either the heart-beat carries no load.
	NfLoadBps uint64 `json:"nf_load_bps"`
	// RegisterRetry is the wait after a failed NFRegister (default 10s).
	RegisterRetry string `json:"register_retry"`
}

const defaultRegisterRetry = 10 * time.Second

var (
	uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	mccRe  = regexp.MustCompile(`^[0-9]{3}$`)
	mncRe  = regexp.MustCompile(`^[0-9]{2,3}$`)
	sdRe   = regexp.MustCompile(`^[A-Fa-f0-9]{6}$`)
)

// Validate checks an enabled configuration; a disabled one is not checked.
func (c Config) Validate() error {
	if !c.Enable {
		return nil
	}
	u, err := url.Parse(c.URI)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("nrf.uri %q must be an http or https URL", c.URI)
	}
	if c.NfInstanceID != "" && !uuidRe.MatchString(c.NfInstanceID) {
		return fmt.Errorf("nrf.nf_instance_id %q must be a lower-case UUID", c.NfInstanceID)
	}
	if len(c.Plmns) == 0 {
		return fmt.Errorf("nrf.plmns must list at least one PLMN")
	}
	for _, p := range c.Plmns {
		if !mccRe.MatchString(p.Mcc) || !mncRe.MatchString(p.Mnc) {
			return fmt.Errorf("nrf.plmns: %+v is not a valid MCC/MNC", p)
		}
	}
	// TS 29.510 UpfInfo: sNssaiUpfInfoList is mandatory, and each item needs a dnnUpfInfoList.
	if len(c.Slices) == 0 {
		return fmt.Errorf("nrf.slices must list at least one S-NSSAI")
	}
	for _, s := range c.Slices {
		if s.Sst < 0 || s.Sst > 255 || (s.Sd != "" && !sdRe.MatchString(s.Sd)) {
			return fmt.Errorf("nrf.slices: %+v is not a valid S-NSSAI", s.Snssai)
		}
		if len(s.Dnns) == 0 {
			return fmt.Errorf("nrf.slices: S-NSSAI %+v needs at least one DNN", s.Snssai)
		}
	}
	if c.RegisterRetry != "" {
		if d, err := time.ParseDuration(c.RegisterRetry); err != nil || d <= 0 {
			return fmt.Errorf("nrf.register_retry %q must be a positive duration", c.RegisterRetry)
		}
	}
	return nil
}

func (c Config) registerRetry() time.Duration {
	if d, err := time.ParseDuration(c.RegisterRetry); err == nil && d > 0 {
		return d
	}
	return defaultRegisterRetry
}
