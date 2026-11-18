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
	PfcpsimLog  *zap.SugaredLogger
	atomicLevel zap.AtomicLevel
)

func init() {
	atomicLevel = zap.NewAtomicLevelAt(zap.InfoLevel)
	log = tossilog.NewTossiLogger(atomicLevel)

	PfcpsimLog = log.Sugar().With("component", "LIB", "category", "Pfcpsim")
}

// SetLogLevel sets the runtime log level (panic|fatal|error|warn|info|debug)
func SetLogLevel(level zapcore.Level) {
	PfcpsimLog.Infow("Log level set", "level", level)
	atomicLevel.SetLevel(level)
}
