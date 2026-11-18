// SPDX-License-Identifier: Apache-2.0
// Copyright 2020 Intel Corporation
// Copyright 2022-present Open Networking Foundation

package main

import (
	"flag"

	tossilog "github.com/TOSSI-Foundation/Tossi-libs/util/logger"
	"github.com/TOSSI-Foundation/tossi-upf/logger"
	"github.com/TOSSI-Foundation/tossi-upf/pfcpiface"
	"go.uber.org/zap/zapcore"
)

var configPath = flag.String("config", "upf.jsonc", "path to upf config")

func main() {
	tossilog.LogStart(logger.InitLog, "UPF")
	// cmdline args
	flag.Parse()

	// Read and parse json startup file.
	conf, err := pfcpiface.LoadConfigFile(*configPath)
	if err != nil {
		logger.InitLog.Fatalw("Configuration file could not be read", "error", err)
	}

	lvl, errLevel := zapcore.ParseLevel(conf.LogLevel.String())
	if errLevel != nil {
		logger.InitLog.Errorw("Log level not understood")
	}
	logger.InitLog.Infow("Log level set", "level", lvl)
	logger.SetLogLevel(lvl)

	logger.InitLog.Infow("Configuration loaded", append([]any{"file", *configPath}, tossilog.ObjectFields("config", conf)...)...)

	pfcpi := pfcpiface.NewPFCPIface(conf)
	tossilog.StartStatus(logger.InitLog, "UPF", nil)

	// blocking
	pfcpi.Run()
}
