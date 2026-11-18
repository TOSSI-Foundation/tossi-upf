// SPDX-FileCopyrightText: 2024 Intel Corporation
//
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	tossilog "github.com/TOSSI-Foundation/Tossi-libs/util/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var (
	log         *zap.Logger
	BessLog     *zap.SugaredLogger
	DockerLog   *zap.SugaredLogger
	InitLog     *zap.SugaredLogger
	NrfLog      *zap.SugaredLogger
	PfcpLog     *zap.SugaredLogger
	atomicLevel zap.AtomicLevel
)

func init() {
	atomicLevel = zap.NewAtomicLevelAt(zap.InfoLevel)
	log = tossilog.NewTossiLogger(atomicLevel)

	BessLog = log.Sugar().With("component", "UPF", "category", "BESS")
	DockerLog = log.Sugar().With("component", "UPF", "category", "Docker")
	InitLog = log.Sugar().With("component", "UPF", "category", "Init")
	NrfLog = log.Sugar().With("component", "UPF", "category", "Nrf")
	PfcpLog = log.Sugar().With("component", "UPF", "category", "Pfcp")
}

// SetLogLevel: set the log level (panic|fatal|error|warn|info|debug)
func SetLogLevel(level zapcore.Level) {
	InitLog.Infow("Log level set", "level", level)
	atomicLevel.SetLevel(level)
}
