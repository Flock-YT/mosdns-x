/*
 * Copyright (C) 2020-2022, IrineSistiana
 *
 * This file is part of mosdns.
 *
 * mosdns is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * mosdns is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package mlog

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type LogConfig struct {
	// Level, See also zapcore.ParseLevel.
	Level string `yaml:"level"`

	// File that logger will be writen into.
	// Default is stderr.
	File string `yaml:"file"`

	// Production enables json output.
	Production bool `yaml:"production"`

	// OmitTime omits the time in log.
	OmitTime bool `yaml:"omit_time"`

	StorgeTime int64 `yaml:"storge_time"`
	Rotate     bool  `yaml:"rotate"`

	// parsed level
	lvl zapcore.Level
}

var (
	stderr = zapcore.Lock(os.Stderr)

	lvl = zap.NewAtomicLevelAt(zap.InfoLevel)
	l   = newLogger(zapcore.NewConsoleEncoder, defaultEncoderConfig(), lvl, stderr)
	s   = l.Sugar()
)

func NewLogger(lc *LogConfig) (*zap.Logger, error) {
	lg, _, err := NewLoggerWithClose(lc)
	return lg, err
}

func NewLoggerWithClose(lc *LogConfig) (*zap.Logger, func() error, error) {
	if lc == nil {
		return nil, nil, errors.New("missing log configuration")
	}
	if lc.StorgeTime < 0 || lc.StorgeTime > math.MaxInt64/int64(time.Second) {
		return nil, nil, errors.New("log.storge_time must be non-negative seconds and fit in a time.Duration")
	}
	if lc.Rotate && lc.StorgeTime == 0 {
		return nil, nil, errors.New("log.rotate requires positive log.storge_time")
	}
	if lc.StorgeTime > 0 && lc.OmitTime {
		return nil, nil, errors.New("log.omit_time must be false when log.storge_time is enabled")
	}
	level, err := zapcore.ParseLevel(lc.Level)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid log level: %w", err)
	}
	lc.lvl = level
	var out zapcore.WriteSyncer = stderr
	closeOutput := func() error { return nil }
	if lc.Rotate {
		w, err := newRotator(lc.File, time.Duration(lc.StorgeTime)*time.Second)
		if err != nil {
			return nil, nil, fmt.Errorf("open rotating log file: %w", err)
		}
		out = w
		closeOutput = w.Close
	} else if lc.StorgeTime > 0 {
		w, err := newRetentionWriter(lc.File, time.Duration(lc.StorgeTime)*time.Second)
		if err != nil {
			return nil, nil, fmt.Errorf("open retained log file: %w", err)
		}
		out = w
		closeOutput = w.Close
	} else if lc.File != "" {
		f, closeFile, err := zap.Open(lc.File)
		if err != nil {
			return nil, nil, fmt.Errorf("open log file: %w", err)
		}
		out = zapcore.Lock(f)
		closeOutput = func() error { closeFile(); return nil }
	}
	closeLogger := sync.OnceValue(closeOutput)
	ec := defaultEncoderConfig()
	if lc.OmitTime {
		ec.TimeKey = ""
	}

	if lc.Production {
		return newLogger(zapcore.NewJSONEncoder, ec, lc.lvl, out), closeLogger, nil
	}
	return newLogger(zapcore.NewConsoleEncoder, ec, lc.lvl, out), closeLogger, nil
}

func newLogger(
	encoderFactory func(config zapcore.EncoderConfig) zapcore.Encoder,
	encoderCfg zapcore.EncoderConfig,
	lvl zapcore.LevelEnabler,
	out zapcore.WriteSyncer,
) *zap.Logger {
	core := zapcore.NewCore(encoderFactory(encoderCfg), out, lvl)
	return zap.New(core)
}

func L() *zap.Logger {
	return l
}

func SetLevel(l zapcore.Level) {
	lvl.SetLevel(l)
}

func S() *zap.SugaredLogger {
	return s
}
func defaultEncoderConfig() zapcore.EncoderConfig {
	return zapcore.EncoderConfig{
		TimeKey:        "time",
		MessageKey:     "msg",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.StringDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
}
