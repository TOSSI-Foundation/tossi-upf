// SPDX-License-Identifier: Apache-2.0
// Copyright 2022-present Open Networking Foundation
// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation

package pfcpiface

import (
	"os"
	"testing"

	"go.uber.org/zap"
)

func mustWriteStringToDisk(s string, path string) {
	err := os.WriteFile(path, []byte(s), 0o600)
	if err != nil {
		panic(err)
	}
}

func TestLoadConfigFile(t *testing.T) {
	t.Run("sample config is valid", func(t *testing.T) {
		s := `{
			"mode": "dpdk",
			"log_level": "info",
			"workers": 1,
			"max_sessions": 50000,
			"table_sizes": {
				"pdrLookup": 50000,
				"appQERLookup": 200000,
				"sessionQERLookup": 100000,
				"farLookup": 150000
			},
			"access": {
				"ifname": "access"
			},
			"core": {
				"ifname": "core"
			},
			"measure_upf": true,
			"measure_flow": true,
			"enable_notify_bess": true,
			"notify_sockaddr": "/pod-share/notifycp",
			"cpiface": {
				"dnn": "internet",
				"hostname": "upf",
				"http_port": "8080"
			},
			"n6_bps": 1000000000,
			"n6_burst_bytes": 12500000,
			"n3_bps": 1000000000,
			"n3_burst_bytes": 12500000,
			"qci_qos_config": [{
				"qci": 0,
				"cbs": 50000,
				"ebs": 50000,
				"pbs": 50000,
				"burst_duration_ms": 10,
				"priority": 7
			}]
		}`
		confPath := t.TempDir() + "/conf.jsonc"
		mustWriteStringToDisk(s, confPath)

		_, err := LoadConfigFile(confPath)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("empty config has log level info", func(t *testing.T) {
		s := `{
			"mode": "dpdk"
		}`
		confPath := t.TempDir() + "/conf.jsonc"
		mustWriteStringToDisk(s, confPath)

		conf, err := LoadConfigFile(confPath)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if conf.LogLevel != zap.InfoLevel {
			t.Fatalf("expected log level %v, got %v", zap.InfoLevel, conf.LogLevel)
		}
	})

	t.Run("comments are removed, a URL in a string is kept", func(t *testing.T) {
		s := `{
			// line comment
			"mode": "dpdk", /* block comment */
			"nrf": {
				"enable": true, // the NRF
				"uri": "https://nrf:29510",
				"plmns": [{"mcc": "001", "mnc": "01"}],
				"slices": [{"sst": 1, "sd": "010203", "dnns": ["a//b", "c/*d*/"]}]
			}
		}`
		confPath := t.TempDir() + "/conf.jsonc"
		mustWriteStringToDisk(s, confPath)

		conf, err := LoadConfigFile(confPath)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if conf.NRF.URI != "https://nrf:29510" || conf.NRF.Slices[0].Dnns[0] != "a//b" || conf.NRF.Slices[0].Dnns[1] != "c/*d*/" {
			t.Fatalf("strings changed: uri %q, dnns %q", conf.NRF.URI, conf.NRF.Slices[0].Dnns)
		}
	})

	t.Run("an enabled nrf section is validated", func(t *testing.T) {
		s := `{
			"mode": "dpdk",
			"nrf": {"enable": true, "uri": "https://nrf:29510"}
		}`
		confPath := t.TempDir() + "/conf.jsonc"
		mustWriteStringToDisk(s, confPath)

		if _, err := LoadConfigFile(confPath); err == nil {
			t.Fatal("accepted an nrf section without plmns and slices")
		}
	})

	t.Run("all sample configs must be valid", func(t *testing.T) {
		paths := []string{
			"../conf/upf.jsonc",
			"../ptf/config/upf.jsonc",
		}

		for _, path := range paths {
			_, err := LoadConfigFile(path)
			if err != nil {
				t.Errorf("config %v is not valid: %v", path, err)
			}
		}
	})
}
